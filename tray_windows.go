//go:build windows

package main

import (
_ "embed"

"fyne.io/systray"
"github.com/wailsapp/wails/v2/pkg/runtime"
)

//go:embed build/windows/icon.ico
var trayIcon []byte

func (a *App) initTray() {
go systray.Run(func() {
systray.SetIcon(trayIcon)
systray.SetTitle("MediaBatch")
systray.SetTooltip("MediaBatch — Background Downloader")

mShow := systray.AddMenuItem("Show MediaBatch", "Open MediaBatch window")
systray.AddSeparator()
mQuit := systray.AddMenuItem("Quit", "Exit MediaBatch completely")

go func() {
for {
select {
case <-mShow.ClickedCh:
runtime.WindowShow(a.ctx)
runtime.WindowUnminimise(a.ctx)
case <-mQuit.ClickedCh:
a.mu.Lock()
a.forceQuit = true
a.mu.Unlock()
systray.Quit()
runtime.Quit(a.ctx)
return
}
}
}()
}, func() {})
}

func (a *App) quitTray() {
systray.Quit()
}
