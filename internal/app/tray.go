package app

import (
	_ "embed"
	"log"
	"runtime"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/11ximi/lite-ui/tokens"
	"github.com/11ximi/lite-ui/trayui"
	"lite-wsl/internal/wsl"
)

//go:embed tray.png
var trayIcon []byte

//go:embed icon.png
var windowIcon []byte

// WindowIcon 返回窗口与任务栏使用的高分辨率图标。
func WindowIcon() []byte { return windowIcon }

var (
	brandIconOnce sync.Once
	brandIconImg  ui.ImageSource
)

// brandIcon 解码并缓存内嵌的 64×64 tray.png（标题栏仅 18×18 DIP，在 1×–3.5× DPI 下均清晰），
// 相比解码 256×256 icon.png 可减少 16× 位图与 mipmap 内存占用；WindowIcon() 仍保留 256×256。
func brandIcon() ui.ImageSource {
	brandIconOnce.Do(func() {
		if src, err := ui.DecodeImage(trayIcon); err == nil {
			brandIconImg = src
		}
	})
	return brandIconImg
}

func (a *App) trayToolTip() string {
	running := 0
	for _, d := range a.Distros {
		if d.State == wsl.Running {
			running++
		}
	}
	return a.t("Lite WSL · %d running", running)
}

func (a *App) trayTerminalDistro() (wsl.Distro, bool) {
	if d, ok := a.SelectedDistro(); ok {
		return d, true
	}
	for _, d := range a.Distros {
		if d.Default {
			return d, true
		}
	}
	if len(a.Distros) > 0 {
		return a.Distros[0], true
	}
	return wsl.Distro{}, false
}

// BuildTrayPanel 生成共享 Arc 托盘面板快照：窗口、默认终端、刷新、按发行版列出的快捷动作与退出。
func (a *App) BuildTrayPanel(show, refresh, quit func()) trayui.Panel {
	defaultDistro, hasDefault := a.trayTerminalDistro()
	terminalRow := trayui.Row{
		Key:   "terminal",
		Icon:  "terminal",
		Label: a.t("Open default terminal"),
		OnClick: func() {
			if d, ok := a.trayTerminalDistro(); ok {
				a.Launch("terminal", d, "")
			} else {
				a.Toast = a.t("Select or set a default distribution first")
				a.invalidate()
			}
		},
	}
	if !hasDefault {
		terminalRow.Disabled = true
		terminalRow.Subtitle = a.t("Select or set a default distribution first")
	} else {
		terminalRow.Hint = defaultDistro.Name
	}
	rows := []trayui.Row{
		{Key: "show", Label: a.t("Show window"), OnClick: show},
		terminalRow,
		{Key: "refresh", Icon: "refresh", Label: a.t("Refresh"), OnClick: refresh},
	}

	distros := make([]trayui.Row, 0, len(a.Distros))
	if len(a.Distros) == 0 {
		distros = append(distros, trayui.Row{Key: "no-distros", Label: a.t("No distributions"), Disabled: true})
	} else {
		for _, distro := range a.Distros {
			d := distro
			state := a.t("Stopped")
			if d.State == wsl.Running {
				state = a.t("Running")
			}
			if d.Default {
				state += " · " + a.t("Default")
			}
			buttons := []trayui.RowButton{
				{Key: "terminal", Icon: "terminal", Label: a.t("Open terminal"), OnClick: func() { a.Launch("terminal", d, "") }},
				{Key: "explorer", Icon: "folder", Label: a.t("Open File Explorer"), OnClick: func() { a.Launch("explorer", d, "") }},
			}
			if d.State == wsl.Running {
				buttons = append(buttons, trayui.RowButton{Key: "stop", Icon: "stop", Label: a.t("Stop distribution…"), Danger: true, OnClick: func() {
					show()
					a.AskLifecycle("stop", d)
					a.invalidate()
				}})
			} else if d.State == wsl.Stopped {
				buttons = append(buttons, trayui.RowButton{Key: "start", Icon: "play", Label: a.t("Start distribution"), OnClick: func() {
					a.runLifecycle("start", d)
					a.invalidate()
				}})
			}
			distros = append(distros, trayui.Row{
				Key:      "distro-" + d.Name,
				Label:    d.Name,
				Subtitle: state,
				Buttons:  buttons,
			})
		}
	}

	return trayui.Panel{
		AppName: "Lite WSL",
		AppIcon: trayIcon,
		Status:  a.trayToolTip(),
		Sections: []trayui.Section{
			{Rows: rows},
			{Title: a.t("Distributions"), Rows: distros},
			{Rows: []trayui.Row{{Key: "quit", Icon: "power", Label: a.t("Quit"), OnClick: quit}}},
		},
	}
}

// SetupTray 失败时返回错误，调用方保留窗口内操作路径，不把托盘设为唯一入口。
// 左键单击托盘图标立即显示并聚焦主窗口；Windows/macOS 右键打开共享 Arc 托盘面板，Linux 使用同一快照生成的原生菜单。
func (a *App) SetupTray(show func(), refresh func(), quit func()) (*mygo.Tray, error) {
	tray, e := mygo.NewTray(mygo.TrayOptions{
		ID:      "lite-wsl",
		Icon:    trayIcon,
		ToolTip: "Lite WSL",
	})
	if e != nil {
		log.Println("托盘不可用:", e)
		return nil, e
	}
	panel := trayui.New(tray, func() trayui.Panel {
		return a.BuildTrayPanel(show, refresh, quit)
	}, trayui.Options{
		Tokens: func(dark bool) tokens.Tokens { return tokensFor(a.currentTheme(), dark) },
		Font:   a.currentUIFont(),
		Width:  300,
	})
	a.trayPanel = panel
	tray.SetToolTip(a.trayToolTip())
	tray.OnClick(func() { show() })
	if runtime.GOOS == "linux" {
		tray.SetMenu(panel.Menu())
	} else {
		tray.OnRightClick(panel.Toggle)
	}
	return tray, nil
}

// SyncTray 在列表变化后刷新托盘提示与 Linux 原生菜单，使运行中/停止状态保持最新。
func (a *App) SyncTray(tray *mygo.Tray, show func(), refresh func(), quit func()) {
	if tray == nil {
		return
	}
	tray.SetToolTip(a.trayToolTip())
	if a.trayPanel != nil && runtime.GOOS == "linux" {
		tray.SetMenu(a.trayPanel.Menu())
	}
}

// CloseTrayPanel 在退出前关闭仍然打开的托盘面板。
func (a *App) CloseTrayPanel() {
	if a.trayPanel != nil {
		a.trayPanel.Close()
	}
}
