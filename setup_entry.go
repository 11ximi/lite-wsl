package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	kitsetup "github.com/11ximi/lite-kit/setup"
	"github.com/11ximi/lite-ui/appkit"
	"github.com/11ximi/lite-ui/setupui"

	"lite-wsl/internal/app"
	"lite-wsl/internal/setup"
)

func setupCLIConfig(sys kitsetup.System) appkit.SetupCLIConfig {
	return appkit.SetupCLIConfig{
		KitConfig: setup.Config(app.Version),
		System:    sys,
		BuildUI: func(opts kitsetup.Options, eng *kitsetup.Engine) setupui.Config {
			userDataDir := ""
			if base, err := os.UserConfigDir(); err == nil && base != "" {
				userDataDir = filepath.Join(base, setup.AppName)
			}
			return app.BuildSetupUIConfig(opts, eng, userDataDir)
		},
	}
}

// handleSetupCLI dispatches Uninstall.exe and --setup/--uninstall/--uninstall-worker
// invocations through lite-ui/appkit.HandleSetupCLI. Returns true when setup
// mode handled the process.
func handleSetupCLI(argv0 string, args []string) bool {
	handled, exitCode, err := appkit.HandleSetupCLI(context.Background(), argv0, args, setupCLIConfig(nil))
	if !handled {
		return false
	}
	if err != nil {
		var running *kitsetup.ErrProcessesRunning
		if errors.As(err, &running) && len(running.Processes) > 0 {
			fmt.Fprintf(os.Stderr, "%s 正在运行，请先退出后再试。\n", filepath.Base(running.Processes[0].Path))
		} else {
			fmt.Fprintf(os.Stderr, "操作失败: %v\n", err)
		}
		os.Exit(exitCode)
	}
	return true
}
