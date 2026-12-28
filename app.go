package main

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

type App struct {
	ctx       context.Context
	mu        sync.Mutex
	cmd       *exec.Cmd
	cancel    context.CancelFunc
	forceQuit bool
}

func NewApp() *App {
	return &App{}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	a.initTray()
}

func (a *App) beforeClose(ctx context.Context) (prevent bool) {
	if goruntime.GOOS != "windows" {
		return false
	}
	a.mu.Lock()
	quit := a.forceQuit
	a.mu.Unlock()
	if quit {
		return false
	}
	runtime.WindowHide(ctx)
	return true
}

func (a *App) shutdown(ctx context.Context) {
	a.StopDownload()
	a.quitTray()
}

// HideToTray manually hides the window to the system tray
func (a *App) HideToTray() {
	runtime.WindowHide(a.ctx)
}

// SelectFolder opens a native folder picker dialog
func (a *App) SelectFolder() (string, error) {
	return runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Select Download Folder",
	})
}

func (a *App) emitLog(msg string) {
	runtime.EventsEmit(a.ctx, "log", msg)
}

func (a *App) emitProgress(percent, speed, eta string) {
	runtime.EventsEmit(a.ctx, "progress", map[string]string{
		"percent": percent,
		"speed":   speed,
		"eta":     eta,
	})
}

func (a *App) getAppDir() (string, error) {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	appDir := filepath.Join(configDir, "MediaBatch")
	if err := os.MkdirAll(appDir, 0755); err != nil {
		return "", err
	}
	return appDir, nil
}

func (a *App) getCookiesPath() (string, error) {
	appDir, err := a.getAppDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(appDir, "cookies.txt"), nil
}

// IsYouTubeSignedIn checks whether a saved YouTube session exists
func (a *App) IsYouTubeSignedIn() bool {
	p, err := a.getCookiesPath()
	if err != nil {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && info.Size() > 0
}

// SignOutYouTube removes the saved YouTube session
func (a *App) SignOutYouTube() string {
	p, err := a.getCookiesPath()
	if err == nil {
		_ = os.Remove(p)
	}
	appDir, err := a.getAppDir()
	if err == nil {
		_ = os.RemoveAll(filepath.Join(appDir, "yt-profile"))
	}
	runtime.EventsEmit(a.ctx, "auth", false)
	a.emitLog("🔓 Signed out of YouTube.")
	return "OK"
}

func findChromiumBrowser() string {
	var candidates []string
	switch goruntime.GOOS {
	case "windows":
		localAppData := os.Getenv("LOCALAPPDATA")
		programFiles := os.Getenv("PROGRAMFILES")
		programFilesX86 := os.Getenv("PROGRAMFILES(X86)")
		candidates = []string{
			filepath.Join(programFiles, "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(programFilesX86, "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(localAppData, "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(programFilesX86, "Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join(programFiles, "Microsoft", "Edge", "Application", "msedge.exe"),
		}
	case "darwin":
		candidates = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		}
	default:
		for _, bin := range []string{"google-chrome", "chromium", "chromium-browser", "microsoft-edge"} {
			if p, err := exec.LookPath(bin); err == nil {
				return p
			}
		}
	}

	for _, c := range candidates {
		if c != "" {
			if _, err := os.Stat(c); err == nil {
				return c
			}
		}
	}
	return ""
}

type cdpTarget struct {
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	Type                 string `json:"type"`
}

type cdpCookie struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	Domain   string  `json:"domain"`
	Path     string  `json:"path"`
	Expires  float64 `json:"expires"`
	Secure   bool    `json:"secure"`
	HTTPOnly bool    `json:"httpOnly"`
}

type cdpResponse struct {
	ID     int `json:"id"`
	Result struct {
		Cookies []cdpCookie `json:"cookies"`
	} `json:"result"`
}

func fetchCDPCookies(port int) ([]cdpCookie, error) {
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/json", port))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var targets []cdpTarget
	if err := json.NewDecoder(resp.Body).Decode(&targets); err != nil {
		return nil, err
	}

	var wsURL string
	for _, t := range targets {
		if t.Type == "page" && t.WebSocketDebuggerURL != "" {
			wsURL = t.WebSocketDebuggerURL
			break
		}
	}
	if wsURL == "" {
		return nil, fmt.Errorf("no debuggable page found")
	}

	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	if err := conn.WriteJSON(map[string]interface{}{
		"id":     1,
		"method": "Network.getAllCookies",
	}); err != nil {
		return nil, err
	}

	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		var msg cdpResponse
		if err := conn.ReadJSON(&msg); err != nil {
			return nil, err
		}
		if msg.ID == 1 {
			return msg.Result.Cookies, nil
		}
	}
}

func writeNetscapeCookies(path string, cookies []cdpCookie) error {
	var sb strings.Builder
	sb.WriteString("# Netscape HTTP Cookie File\n")
	for _, c := range cookies {
		if !strings.Contains(c.Domain, "youtube.com") && !strings.Contains(c.Domain, "google.com") {
			continue
		}
		includeSub := "FALSE"
		if strings.HasPrefix(c.Domain, ".") {
			includeSub = "TRUE"
		}
		secure := "FALSE"
		if c.Secure {
			secure = "TRUE"
		}
		exp := int64(c.Expires)
		if exp < 0 {
			exp = 0
		}
		sb.WriteString(fmt.Sprintf("%s\t%s\t%s\t%s\t%d\t%s\t%s\n",
			c.Domain, includeSub, c.Path, secure, exp, c.Name, c.Value))
	}
	return os.WriteFile(path, []byte(sb.String()), 0600)
}

// SignInYouTube opens a clean app-mode login window and automatically captures the full YouTube session
func (a *App) SignInYouTube() string {
	browserPath := findChromiumBrowser()
	if browserPath == "" {
		return "Chrome or Edge is required to sign in to YouTube."
	}

	appDir, err := a.getAppDir()
	if err != nil {
		return err.Error()
	}
	profileDir := filepath.Join(appDir, "yt-profile")
	cookiesPath, err := a.getCookiesPath()
	if err != nil {
		return err.Error()
	}

	const debugPort = 9229
	loginURL := "https://accounts.google.com/ServiceLogin?service=youtube&continue=https://www.youtube.com"

	cmd := exec.Command(browserPath,
		fmt.Sprintf("--user-data-dir=%s", profileDir),
		fmt.Sprintf("--remote-debugging-port=%d", debugPort),
		fmt.Sprintf("--app=%s", loginURL),
		"--disable-sync",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-default-apps",
		"--disable-extensions",
		"--disable-features=ChromeWhatsNewUI,SyncPromoAfterSigninIntercept",
		"--window-size=520,680",
	)

	if err := cmd.Start(); err != nil {
		return "Failed to open login window: " + err.Error()
	}

	a.emitLog("🔑 Sign in to YouTube in the opened window. MediaBatch will detect your login automatically...")

	go func() {
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()

		ticker := time.NewTicker(1500 * time.Millisecond)
		defer ticker.Stop()
		timeout := time.After(5 * time.Minute)

		for {
			select {
			case <-done:
				if !a.IsYouTubeSignedIn() {
					a.emitLog("⏹ Login window closed before completing sign-in.")
				}
				return
			case <-timeout:
				_ = cmd.Process.Kill()
				a.emitLog("⏹ Login timed out.")
				return
			case <-ticker.C:
				cookies, err := fetchCDPCookies(debugPort)
				if err != nil {
					continue
				}
				hasLoginInfo := false
				hasSAPISID := false
				for _, c := range cookies {
					if strings.Contains(c.Domain, "youtube.com") {
						if c.Name == "LOGIN_INFO" && len(c.Value) > 10 {
							hasLoginInfo = true
						}
						if c.Name == "SAPISID" || c.Name == "__Secure-3PAPISID" {
							hasSAPISID = true
						}
					}
				}
				if hasLoginInfo && hasSAPISID {
					// Wait 2 seconds so YouTube finishes setting all session cookies
					time.Sleep(2 * time.Second)
					if fresh, err := fetchCDPCookies(debugPort); err == nil && len(fresh) > 0 {
						cookies = fresh
					}
					if err := writeNetscapeCookies(cookiesPath, cookies); err == nil {
						_ = cmd.Process.Kill()
						runtime.EventsEmit(a.ctx, "auth", true)
						a.emitLog("✅ YouTube signed in! Private playlists and Liked Videos are now unlocked.")
						return
					}
				}
			}
		}
	}()

	return "OK"
}

func (a *App) getBinDir() (string, error) {
	appDir, err := a.getAppDir()
	if err != nil {
		return "", err
	}
	binDir := filepath.Join(appDir, "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		return "", err
	}
	return binDir, nil
}

func downloadFile(url, dest string) error {
	resp, err := http.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d while downloading %s", resp.StatusCode, url)
	}

	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer out.Close()

	_, err = io.Copy(out, resp.Body)
	return err
}

func extractBinaryFromZip(zipPath, targetFileName, destPath string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()

	targetLower := strings.ToLower(targetFileName)
	for _, f := range r.File {
		if strings.ToLower(filepath.Base(f.Name)) == targetLower && !f.FileInfo().IsDir() {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			defer rc.Close()

			out, err := os.Create(destPath)
			if err != nil {
				return err
			}
			defer out.Close()

			if _, err := io.Copy(out, rc); err != nil {
				return err
			}
			_ = os.Chmod(destPath, 0755)
			return nil
		}
	}
	return fmt.Errorf("%s not found inside archive", targetFileName)
}

func (a *App) ensureDependencies() (string, string, string, error) {
	binDir, err := a.getBinDir()
	if err != nil {
		return "", "", "", err
	}

	ytdlpName := "yt-dlp"
	ffmpegName := "ffmpeg"
	denoName := "deno"
	ytdlpURL := "https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp_linux"
	denoURL := "https://github.com/denoland/deno/releases/latest/download/deno-x86_64-unknown-linux-gnu.zip"

	switch goruntime.GOOS {
	case "windows":
		ytdlpName = "yt-dlp.exe"
		ffmpegName = "ffmpeg.exe"
		denoName = "deno.exe"
		ytdlpURL = "https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp.exe"
		denoURL = "https://github.com/denoland/deno/releases/latest/download/deno-x86_64-pc-windows-msvc.zip"
	case "darwin":
		ytdlpURL = "https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp_macos"
		if goruntime.GOARCH == "arm64" {
			denoURL = "https://github.com/denoland/deno/releases/latest/download/deno-aarch64-apple-darwin.zip"
		} else {
			denoURL = "https://github.com/denoland/deno/releases/latest/download/deno-x86_64-apple-darwin.zip"
		}
	}

	ytdlpPath := filepath.Join(binDir, ytdlpName)
	ffmpegPath := filepath.Join(binDir, ffmpegName)
	denoPath := filepath.Join(binDir, denoName)

	// 1. yt-dlp
	if _, err := os.Stat(ytdlpPath); os.IsNotExist(err) {
		if sysPath, err := exec.LookPath(ytdlpName); err == nil {
			ytdlpPath = sysPath
		} else {
			a.emitLog("⏳ First run: downloading yt-dlp...")
			if err := downloadFile(ytdlpURL, ytdlpPath); err != nil {
				return "", "", "", fmt.Errorf("failed to download yt-dlp: %w", err)
			}
			_ = os.Chmod(ytdlpPath, 0755)
			a.emitLog("✅ yt-dlp ready.")
		}
	}

	// 2. ffmpeg
	if _, err := os.Stat(ffmpegPath); os.IsNotExist(err) {
		if sysPath, err := exec.LookPath(ffmpegName); err == nil {
			ffmpegPath = sysPath
		} else if goruntime.GOOS == "windows" {
			a.emitLog("⏳ First run: downloading ffmpeg (this may take a moment)...")
			zipPath := filepath.Join(binDir, "ffmpeg.zip")
			ffmpegURL := "https://github.com/BtbN/FFmpeg-Builds/releases/latest/download/ffmpeg-master-latest-win64-gpl.zip"
			if err := downloadFile(ffmpegURL, zipPath); err != nil {
				return "", "", "", fmt.Errorf("failed to download ffmpeg: %w", err)
			}
			a.emitLog("📦 Extracting ffmpeg.exe...")
			if err := extractBinaryFromZip(zipPath, "ffmpeg.exe", ffmpegPath); err != nil {
				_ = os.Remove(zipPath)
				return "", "", "", fmt.Errorf("failed to extract ffmpeg: %w", err)
			}
			_ = os.Remove(zipPath)
			a.emitLog("✅ ffmpeg ready.")
		} else {
			a.emitLog("⚠️ ffmpeg not found in PATH — video/audio merging may require installing ffmpeg.")
			ffmpegPath = ""
		}
	}

	// 3. deno (JS runtime required by yt-dlp for YouTube challenges)
	if _, err := os.Stat(denoPath); os.IsNotExist(err) {
		if sysPath, err := exec.LookPath(denoName); err == nil {
			denoPath = sysPath
		} else {
			a.emitLog("⏳ First run: downloading Deno JS runtime (required for YouTube)...")
			zipPath := filepath.Join(binDir, "deno.zip")
			if err := downloadFile(denoURL, zipPath); err != nil {
				a.emitLog("⚠️ Could not download Deno: " + err.Error())
				denoPath = ""
			} else {
				a.emitLog("📦 Extracting Deno...")
				if err := extractBinaryFromZip(zipPath, denoName, denoPath); err != nil {
					_ = os.Remove(zipPath)
					a.emitLog("⚠️ Could not extract Deno: " + err.Error())
					denoPath = ""
				} else {
					_ = os.Remove(zipPath)
					a.emitLog("✅ Deno ready.")
				}
			}
		}
	}

	return ytdlpPath, ffmpegPath, denoPath, nil
}

// StartDownload runs yt-dlp silently in the background with live progress updates
func (a *App) StartDownload(rawURLs string, outputDir string, quality string) string {
	lines := strings.Split(rawURLs, "\n")
	var urls []string
	for _, l := range lines {
		trimmed := strings.TrimSpace(l)
		if trimmed != "" {
			urls = append(urls, trimmed)
		}
	}

	if len(urls) == 0 {
		return "Please paste at least one URL."
	}

	if strings.TrimSpace(outputDir) == "" {
		return "Please select a download folder."
	}

	go func() {
		a.emitLog("▶ Starting download...")
		a.emitProgress("0", "Preparing...", "--:--")

		ytdlpPath, ffmpegPath, denoPath, err := a.ensureDependencies()
		if err != nil {
			a.emitLog("❌ " + err.Error())
			a.emitProgress("0", "Error", "--:--")
			return
		}

		args := []string{
			"-N", "8",
			"--newline",
			"--ignore-errors",
			"-o", filepath.Join(outputDir, "%(title)s.%(ext)s"),
		}

		if ffmpegPath != "" {
			args = append(args, "--ffmpeg-location", filepath.Dir(ffmpegPath))
		}

		if denoPath != "" {
			args = append(args, "--js-runtimes", "deno:"+denoPath, "--remote-components", "ejs:github")
		}

		if a.IsYouTubeSignedIn() {
			if cookiesPath, err := a.getCookiesPath(); err == nil {
				args = append(args, "--cookies", cookiesPath)
			}
		}

		switch strings.ToLower(quality) {
		case "1080p":
			args = append(args, "-f", "bestvideo[height<=1080]+bestaudio/best[height<=1080]")
		case "720p":
			args = append(args, "-f", "bestvideo[height<=720]+bestaudio/best[height<=720]")
		case "audio", "mp3":
			args = append(args, "-x", "--audio-format", "mp3")
		default:
			args = append(args, "-f", "bestvideo+bestaudio/best")
		}

		args = append(args, urls...)

		ctx, cancel := context.WithCancel(context.Background())
		a.mu.Lock()
		a.cancel = cancel
		cmd := exec.CommandContext(ctx, ytdlpPath, args...)
		hideWindow(cmd)
		a.cmd = cmd
		a.mu.Unlock()

		stdout, err := cmd.StdoutPipe()
		if err != nil {
			a.emitLog("❌ Pipe error: " + err.Error())
			return
		}
		cmd.Stderr = cmd.Stdout

		if err := cmd.Start(); err != nil {
			a.emitLog("❌ Failed to start yt-dlp: " + err.Error())
			return
		}

		progressRe := regexp.MustCompile(`(\d+\.\d+)%.*?at\s+([^\s]+).*?ETA\s+([^\s]+)`)
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			line := scanner.Text()
			if matches := progressRe.FindStringSubmatch(line); len(matches) == 4 {
				a.emitProgress(matches[1], matches[2], matches[3])
			} else if strings.TrimSpace(line) != "" {
				a.emitLog(line)
			}
		}

		if err := cmd.Wait(); err != nil {
			a.emitLog("⏹ Download stopped or finished with errors: " + err.Error())
			a.emitProgress("0", "Stopped", "--:--")
			return
		}

		a.emitProgress("100", "Done", "00:00")
		a.emitLog("✅ All downloads completed!")
	}()

	return "OK"
}

// StopDownload cancels the active download process
func (a *App) StopDownload() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel != nil {
		a.cancel()
		a.emitLog("⏹ Stopping download...")
	}
}