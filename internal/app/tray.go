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

// BuildTrayPanel 生成共享 Arc 托盘面板快照，使用 Lite 家族统一骨架：
// 显示窗口、专属区（默认终端、刷新）、设置… 与退出。发行版快捷操作保留在主窗口。
func (a *App) BuildTrayPanel(show, openSettings, refresh, quit func()) trayui.Panel {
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

	return trayui.FamilyPanel(trayui.FamilyOptions{
		Labels: trayui.FamilyLabels{
			Show:     a.t("Show window"),
			Settings: a.t("Settings…"),
			Quit:     a.t("Quit"),
		},
		Show:     show,
		Settings: openSettings,
		Quit:     quit,
		Extra: []trayui.Section{{Rows: []trayui.Row{
			terminalRow,
			{Key: "refresh", Icon: "refresh", Label: a.t("Refresh"), OnClick: refresh},
		}}},
	})
}

// SetupTray 失败时返回错误，调用方保留窗口内操作路径，不把托盘设为唯一入口。
// 左键单击托盘图标立即显示并聚焦主窗口；Windows/macOS 右键打开共享 Arc 托盘面板，Linux 使用同一快照生成的原生菜单。
func (a *App) SetupTray(show, openSettings, refresh, quit func()) (*mygo.Tray, error) {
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
		return a.BuildTrayPanel(show, openSettings, refresh, quit)
	}, trayui.Options{
		Tokens: func(dark bool) tokens.Tokens { return tokensFor(a.currentTheme(), dark) },
		Font:   a.currentUIFont(),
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
