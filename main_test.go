package main

import (
	"context"
	"testing"

	kitsetup "github.com/11ximi/lite-kit/setup"
	"github.com/11ximi/lite-ui/appkit"
	"github.com/11ximi/lite-ui/setupui"
	"github.com/egoist/mygo"
	"lite-wsl/internal/app"
)

// lite-kit 卸载交接启动的静默清理进程参数必须能被 appkit.HandleSetupCLI 正确分发。
func TestSetupFlagsAcceptLiteKitWorkerArgs(t *testing.T) {
	// 普通启动参数（含 --demo / --minimized）不应被安装入口拦截。
	handled, code, err := appkit.HandleSetupCLI(context.Background(), "LiteWsl.exe", []string{"--demo", "--minimized"}, setupCLIConfig(nil))
	if handled || code != 0 || err != nil {
		t.Fatalf("normal args should pass through: handled=%v code=%d err=%v", handled, code, err)
	}

	// 验证 lite-kit/setup.Parse 接收卸载清理进程交接参数与 --remove-data 别名。
	opts, ok, err := kitsetup.Parse([]string{"--uninstall-worker", "--dir", `D:\LiteWsl`, "--wait-pid", "4321", "--silent", "--remove-user-data"})
	if err != nil || !ok {
		t.Fatalf("worker parse failed: ok=%v err=%v", ok, err)
	}
	if opts.Mode != kitsetup.ModeUninstallWorker || !opts.Silent || !opts.RemoveUserData || opts.WaitPID != 4321 || opts.Dir != `D:\LiteWsl` {
		t.Fatalf("unexpected parsed worker opts: %+v", opts)
	}
	opts2, ok2, err := kitsetup.Parse([]string{"--uninstall", "--silent", "--remove-data", "--dir", `D:\LiteWsl`})
	if err != nil || !ok2 {
		t.Fatalf("uninstall parse failed: ok=%v err=%v", ok2, err)
	}
	if opts2.Mode != kitsetup.ModeUninstall || !opts2.Silent || !opts2.RemoveUserData || opts2.Dir != `D:\LiteWsl` {
		t.Fatalf("unexpected parsed uninstall opts: %+v", opts2)
	}

	// 图形模式交由 RunWindow，并自动启用 UseHandOffUninstall。
	var gotCfg setupui.Config
	cfg := setupCLIConfig(nil)
	cfg.RunWindow = func(c setupui.Config) error {
		gotCfg = c
		return nil
	}
	handled, code, err = appkit.HandleSetupCLI(context.Background(), "Uninstall.exe", []string{"--remove-data"}, cfg)
	if !handled || code != 0 || err != nil {
		t.Fatalf("Uninstall.exe dispatch failed: handled=%v code=%d err=%v", handled, code, err)
	}
	if gotCfg.Options.Mode != kitsetup.ModeUninstall || !gotCfg.Options.RemoveUserData || !gotCfg.UseHandOffUninstall {
		t.Fatalf("unexpected GUI uninstall config: mode=%v removeData=%v handoff=%v", gotCfg.Options.Mode, gotCfg.Options.RemoveUserData, gotCfg.UseHandOffUninstall)
	}
}

func TestShouldHideOnClose(t *testing.T) {
	tests := []struct {
		name                        string
		closeToTray, tray, quitting bool
		want                        bool
	}{
		{"普通关窗隐藏到托盘", true, true, false, true},
		{"退出时必须放行窗口关闭", true, true, true, false},
		{"关闭到托盘未启用", false, true, false, false},
		{"托盘不可用", true, false, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldHideOnClose(tt.closeToTray, tt.tray, tt.quitting); got != tt.want {
				t.Fatalf("shouldHideOnClose(%v, %v, %v) = %v, want %v", tt.closeToTray, tt.tray, tt.quitting, got, tt.want)
			}
		})
	}
}

func TestShouldPromptBusyOnClose(t *testing.T) {
	if !shouldPromptBusyOnClose(true, false) {
		t.Fatal("长任务进行中关窗应拦截")
	}
	if shouldPromptBusyOnClose(true, true) {
		t.Fatal("主动退出时不应拦截")
	}
	if shouldPromptBusyOnClose(false, false) {
		t.Fatal("无长任务时不应拦截")
	}
}

func TestThemeSourceIsPureBeforeAppReady(t *testing.T) {
	if got := themeSource("system"); got != mygo.ThemeSystem {
		t.Fatalf("system = %v", got)
	}
	if got := themeSource("one-dark-pro"); got != mygo.ThemeDark {
		t.Fatalf("one-dark-pro = %v", got)
	}
	if got := themeSource("light"); got != mygo.ThemeLight {
		t.Fatalf("light = %v", got)
	}
	if got := themeSource("nonsense"); got != mygo.ThemeDark {
		t.Fatalf("非法主题应回退 One Dark Pro: %v", got)
	}
}

func TestMainWindowKeepsNativeFrameWithHiddenTitleBar(t *testing.T) {
	opts := mainWindowOptions(&app.App{})
	if opts.Title != "Lite WSL" || opts.TitleBarStyle != mygo.TitleBarHidden || opts.TitleBarHeight != 36 {
		t.Fatalf("主窗口选项错误: %+v", opts)
	}
	if opts.MinWidth != 960 || opts.MinHeight != 640 {
		t.Fatalf("窄窗下限不应允许双栏布局被挤压到不可用: %dx%d", opts.MinWidth, opts.MinHeight)
	}
	if opts.Frameless || opts.HideWindowButtons || opts.DisableShadow {
		t.Fatal("不应移除原生边缘、阴影或窗口按钮")
	}
	if got := windowVibrancyFor("glass", true); got != mygo.VibrancyGlass {
		t.Fatalf("支持系统材质时 glass 模式应启用 VibrancyGlass: %q", got)
	}
	if got := windowVibrancyFor("opaque", true); got != mygo.VibrancyNone {
		t.Fatalf("opaque 模式不应启用系统材质: %q", got)
	}
	if got := windowVibrancyFor("glass", false); got != mygo.VibrancyNone {
		t.Fatalf("Win10/无系统材质时不应请求 DWM Vibrancy: %q", got)
	}
	if got := windowBackgroundFor("transparent", true, false); got != "#00000000" {
		t.Fatalf("Windows 透明模式应设透明背景: %q", got)
	}
}
