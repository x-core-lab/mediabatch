package main

import (
	"archive/zip"
	"bufio"
	"context"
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

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

type App struct {
	ctx    context.Context
	mu     sync.Mutex
	cmd    *exec.Cmd
	cancel context.CancelFunc
}

func NewApp() *App {
	return &App{}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
}

// SelectFolder opens a native folder picker dialog
func (a *App) SelectFolder() (string, error) {
	return runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Select Download Folder",
	})
}

func (a *App) emitLog(msg string) {
	runtime.EventsEmit(a.ctx, "download-log", msg)
}

func (a *App) emitProgress(percent, speed, eta string) {
	runtime.EventsEmit(a.ctx, "download-progress", map[string]string{
		"percent": percent,
		"speed":   speed,
		"eta":     eta,
	})
}

// getBinDir returns the local MediaBatch/bin directory inside UserConfigDir
func (a *App) getBinDir() (string, error) {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	binDir := filepath.Join(configDir, "MediaBatch", "bin")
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

func extractFFmpegFromZip(zipPath, destExe string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()

	for _, f := range r.File {
		if strings.HasSuffix(strings.ToLower(f.Name), "/bin/ffmpeg.exe") || strings.ToLower(filepath.Base(f.Name)) == "ffmpeg.exe" {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			defer rc.Close()

			out, err := os.Create(destExe)
			if err != nil {
				return err
			}
			defer out.Close()

			_, err = io.Copy(out, rc)
			return err
		}
	}
	return fmt.Errorf("ffmpeg.exe not found inside archive")
}

// ensureDependencies checks for yt-dlp and ffmpeg and downloads them if missing
func (a *App) ensureDependencies() (string, string, error) {
	binDir, err := a.getBinDir()
	if err != nil {
		return "", "", err
	}

	ytdlpName := "yt-dlp"
	ffmpegName := "ffmpeg"
	ytdlpURL := "https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp_linux"

	switch goruntime.GOOS {
	case "windows":
		ytdlpName = "yt-dlp.exe"
		ffmpegName = "ffmpeg.exe"
		ytdlpURL = "https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp.exe"
	case "darwin":
		ytdlpURL = "https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp_macos"
	}

	ytdlpPath := filepath.Join(binDir, ytdlpName)
	ffmpegPath := filepath.Join(binDir, ffmpegName)

	// 1. Check / Download yt-dlp
	if _, err := os.Stat(ytdlpPath); os.IsNotExist(err) {
		if sysPath, err := exec.LookPath(ytdlpName); err == nil {
			ytdlpPath = sysPath
		} else {
			a.emitLog("⏳ First run: downloading yt-dlp...")
			if err := downloadFile(ytdlpURL, ytdlpPath); err != nil {
				return "", "", fmt.Errorf("failed to download yt-dlp: %w", err)
			}
			_ = os.Chmod(ytdlpPath, 0755)
			a.emitLog("✅ yt-dlp ready.")
		}
	}

	// 2. Check / Download ffmpeg
	if _, err := os.Stat(ffmpegPath); os.IsNotExist(err) {
		if sysPath, err := exec.LookPath(ffmpegName); err == nil {
			ffmpegPath = sysPath
		} else if goruntime.GOOS == "windows" {
			a.emitLog("⏳ First run: downloading ffmpeg (this may take a moment)...")
			zipPath := filepath.Join(binDir, "ffmpeg.zip")
			ffmpegURL := "https://github.com/BtbN/FFmpeg-Builds/releases/latest/download/ffmpeg-master-latest-win64-gpl.zip"
			if err := downloadFile(ffmpegURL, zipPath); err != nil {
				return "", "", fmt.Errorf("failed to download ffmpeg: %w", err)
			}
			a.emitLog("📦 Extracting ffmpeg.exe...")
			if err := extractFFmpegFromZip(zipPath, ffmpegPath); err != nil {
				_ = os.Remove(zipPath)
				return "", "", fmt.Errorf("failed to extract ffmpeg: %w", err)
			}
			_ = os.Remove(zipPath)
			a.emitLog("✅ ffmpeg ready.")
		} else {
			a.emitLog("⚠️ ffmpeg not found in PATH — video/audio merging may require installing ffmpeg.")
			ffmpegPath = ""
		}
	}

	return ytdlpPath, ffmpegPath, nil
}

// StartDownload runs yt-dlp with multi-threaded downloading and live progress updates
func (a *App) StartDownload(rawURLs string, outputDir string, quality string, browser string) {
	go func() {
		a.emitLog("▶ Starting download...")

		ytdlpPath, ffmpegPath, err := a.ensureDependencies()
		if err != nil {
			a.emitLog("❌ " + err.Error())
			runtime.EventsEmit(a.ctx, "download-finished", false)
			return
		}

		lines := strings.Split(rawURLs, "\n")
		var urls []string
		for _, l := range lines {
			trimmed := strings.TrimSpace(l)
			if trimmed != "" {
				urls = append(urls, trimmed)
			}
		}

		if len(urls) == 0 {
			a.emitLog("❌ Please paste at least one URL.")
			runtime.EventsEmit(a.ctx, "download-finished", false)
			return
		}

		if outputDir == "" {
			a.emitLog("❌ Please select an output folder.")
			runtime.EventsEmit(a.ctx, "download-finished", false)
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

		if browser != "" && strings.ToLower(browser) != "none" {
			args = append(args, "--cookies-from-browser", strings.ToLower(browser))
		}

		args = append(args, urls...)

		ctx, cancel := context.WithCancel(context.Background())
		a.mu.Lock()
		a.cancel = cancel
		cmd := exec.CommandContext(ctx, ytdlpPath, args...)
		a.cmd = cmd
		a.mu.Unlock()

		stdout, err := cmd.StdoutPipe()
		if err != nil {
			a.emitLog("❌ Pipe error: " + err.Error())
			runtime.EventsEmit(a.ctx, "download-finished", false)
			return
		}
		cmd.Stderr = cmd.Stdout

		if err := cmd.Start(); err != nil {
			a.emitLog("❌ Failed to start yt-dlp: " + err.Error())
			runtime.EventsEmit(a.ctx, "download-finished", false)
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
			runtime.EventsEmit(a.ctx, "download-finished", false)
			return
		}

		a.emitProgress("100.0", "0 B/s", "00:00")
		a.emitLog("✅ All downloads completed!")
		runtime.EventsEmit(a.ctx, "download-finished", true)
	}()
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