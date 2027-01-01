## What's New in v1.2.5

* **Universal Browser Login:** Added a built-in **Browser Login** button that opens an isolated browser session (with Windows Hello / Passkey prompts disabled) so you can sign in once to any supported site. Session cookies are automatically captured and saved to `cookies.txt` for seamless downloading of private playlists (e.g., YouTube `list=LL`) and age-restricted content.
* **Automatic Deno JS Runtime Setup:** MediaBatch now automatically downloads and configures `deno` alongside `yt-dlp` and `ffmpeg` on first run to reliably handle YouTube JS challenges.
* **Persistent UI Settings:** The app now remembers your last selected download folder and quality preset between sessions.
* **Clean, Streamlined Interface:** Removed redundant cookie/browser selectors in favor of a zero-friction workflow (**Paste URLs → Browse → Download → Hide to Tray**).

### Downloads
* **Windows:** `mediabatch.exe`
* **macOS:** `mediabatch-macos.zip`
* **Linux (amd64):** `mediabatch-linux-amd64`
