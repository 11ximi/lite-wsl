package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"lite-wsl/internal/backups"
	"lite-wsl/internal/tasks"
	"lite-wsl/internal/wsl"
)

func TestEmptyStateOffersInstallAndImport(t *testing.T) {
	a, _ := newTestApp(t, &fakeBackend{})
	tt := ui.NewTester(a.View, 1200, 840)
	tt.SetTitleBar(ui.TitleBar{Height: 36, Right: 138, Bottom: 36})
	tt.Frame()
	if !tt.HasText(a.t("Import archive")) {
		t.Fatalf("空态缺少导入归档入口: %s", texts(tt))
	}
	click(t, tt, a.t("Import archive"))
	tt.Frame()
	if a.Page != "backup" || a.BackupTab != 0 {
		t.Fatalf("空态导入入口未打开备份页导入页签: page=%q tab=%d", a.Page, a.BackupTab)
	}
}

func TestOnlineInstallLoadingRetainsListAndMarksInstalled(t *testing.T) {
	fb := &fakeBackend{
		distros: []wsl.Distro{{Name: "Ubuntu-24.04", State: wsl.Running, Version: 2}},
		online: []wsl.Online{
			{Name: "Ubuntu-24.04", Description: "Ubuntu 24.04 LTS"},
			{Name: "Debian", Description: "Debian GNU/Linux"},
		},
	}
	a, _ := newTestApp(t, fb)
	calls := 0
	fb.onlineFn = func(context.Context) ([]wsl.Online, error) {
		calls++
		if !a.OnlineLoading {
			t.Error("请求在线列表时未标记加载状态")
		}
		return fb.online, nil
	}
	a.Page = "install"
	a.invalidate()
	tt := ui.NewTester(a.View, 1280, 900)
	tt.SetTitleBar(ui.TitleBar{Height: 36, Right: 138, Bottom: 36})
	tt.Frame()
	if !tt.HasText(a.t("Fetch the catalog, then choose a Linux distribution to install.")) {
		t.Fatal("初始空态缺少获取目录提示")
	}

	a.OnlineLoading = true
	a.invalidate()
	tt.Frame()
	if tt.HasText(a.t("Fetch the catalog, then choose a Linux distribution to install.")) {
		t.Fatal("加载中仍显示初始空态文案")
	}
	if !tt.HasText(a.t("Fetching the WSL catalog…")) {
		t.Fatalf("加载中缺少目录加载文案: %s", texts(tt))
	}
	btn, ok := tt.AccessByRole(ui.RoleButton, a.t("Fetching…"))
	if !ok || !btn.Disabled {
		t.Fatalf("加载中按钮未禁用或文案未切换: %+v ok=%v", btn, ok)
	}
	a.OnlineLoading = false
	a.invalidate()
	tt.Frame()

	click(t, tt, a.t("Fetch online list"))
	tt.Frame()
	if calls != 1 || a.OnlineLoading || len(a.Online) != 2 {
		t.Fatalf("在线列表请求异常: calls=%d loading=%v online=%+v", calls, a.OnlineLoading, a.Online)
	}
	installed, ok := tt.AccessByRole(ui.RoleButton, a.t("Installed")+" Ubuntu-24.04")
	if !ok || !installed.Disabled {
		t.Fatalf("已安装发行版未标记禁用: %+v ok=%v", installed, ok)
	}
	install, ok := tt.AccessByRole(ui.RoleButton, a.t("Install")+" Debian")
	if !ok || install.Disabled {
		t.Fatalf("未安装发行版按钮不应禁用: %+v ok=%v", install, ok)
	}

	// 刷新失败保留已有列表，错误只作为提示展示。
	fb.onlineFn = nil
	fb.onlineErr = errors.New("catalog unavailable")
	a.RefreshOnline()
	tt.Frame()
	if len(a.Online) != 2 || !strings.Contains(a.OnlineErr, "catalog unavailable") || a.OnlineLoading {
		t.Fatalf("刷新失败状态错误: online=%d err=%q loading=%v", len(a.Online), a.OnlineErr, a.OnlineLoading)
	}
	if !tt.HasText("Ubuntu-24.04") {
		t.Fatal("刷新失败清空了已有目录")
	}

	// 加载中重复触发应被忽略，避免并发请求互相覆盖。
	calls = 0
	fb.onlineErr = nil
	fb.onlineFn = func(context.Context) ([]wsl.Online, error) { calls++; return fb.online, nil }
	a.OnlineLoading = true
	a.RefreshOnline()
	if calls != 0 {
		t.Fatal("加载中仍重复发起在线列表请求")
	}
	a.OnlineLoading = false
}

func TestImportButtonRequiresFieldsAndBackupHistoryShowAll(t *testing.T) {
	a, _ := newTestApp(t, &fakeBackend{})
	a.Page = "backup"
	a.BackupTab = 0
	a.invalidate()
	tt := ui.NewTester(a.View, 1280, 1000)
	tt.SetTitleBar(ui.TitleBar{Height: 36, Right: 138, Bottom: 36})
	tt.Frame()
	btn, ok := tt.AccessByRole(ui.RoleButton, a.t("Import archive"))
	if !ok || !btn.Disabled {
		t.Fatalf("空表单导入按钮未禁用: %+v ok=%v", btn, ok)
	}
	a.ImportName, a.ImportDir, a.ImportArchive = "New", `D:\WSL\New`, `D:\Backups\ubuntu.tar.gz`
	a.invalidate()
	tt.Frame()
	btn, ok = tt.AccessByRole(ui.RoleButton, a.t("Import archive"))
	if !ok || btn.Disabled {
		t.Fatalf("填完字段后导入按钮仍禁用: %+v ok=%v", btn, ok)
	}

	entries := make([]backups.Entry, 0, 12)
	for i := 0; i < 12; i++ {
		entries = append(entries, backups.Entry{
			ID: fmt.Sprintf("id-%02d", i), Distro: "Ubuntu", Path: fmt.Sprintf(`D:\Backups\backup-%02d.tar.gz`, i),
			Size: 1024, SHA256: strings.Repeat("a", 64), CreatedAt: "2026-12-28T00:00:00Z",
		})
	}
	a.BackupHistory = entries
	a.BackupTab = 1
	a.invalidate()
	tt.Frame()
	if !tt.HasText(a.t("%d backups", 12)) {
		t.Fatalf("缺少备份总数: %s", texts(tt))
	}
	if tt.HasText("backup-00.tar.gz") {
		t.Fatal("默认视图不应显示最早记录")
	}
	click(t, tt, a.t("Show all"))
	tt.Frame()
	if !tt.HasText("backup-00.tar.gz") || !tt.HasText(a.t("Show recent")) {
		t.Fatalf("显示全部未展开旧记录: %s", texts(tt))
	}
}

func TestActivityHidesClearFinishedAndShowsNoProgressHint(t *testing.T) {
	a, _ := newTestApp(t, &fakeBackend{})
	release := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := a.Tasks.Submit(ctx, "busy", "import", "长任务", func(context.Context, func(string)) error {
		<-release
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	waitTask(t, a, tasks.Running)
	a.Page = "activity"
	a.invalidate()
	tt := ui.NewTester(a.View, 1280, 900)
	tt.SetTitleBar(ui.TitleBar{Height: 36, Right: 138, Bottom: 36})
	tt.Frame()
	if tt.HasText(a.t("Clear finished")) {
		t.Fatal("没有已完成任务时不应显示清除按钮")
	}
	if !strings.Contains(texts(tt), "WSL 不上报字节进度") {
		t.Fatalf("运行中任务缺少无进度提示: %s", texts(tt))
	}
	cancel()
	close(release)
	waitTask(t, a, tasks.Succeeded)
	tt.Frame()
	if !tt.HasText(a.t("Clear finished")) {
		t.Fatal("存在已完成任务后应显示清除按钮")
	}
}

func TestResourceCardFormattingAndThresholdColors(t *testing.T) {
	a := resourceInsightsApp(t)
	h := a.ResourceHistory["Ubuntu"]
	if h == nil || len(h.NetRx) == 0 || len(h.NetTx) == 0 {
		t.Fatalf("网络分向序列未记录: %+v", h)
	}
	if h.NetRx[len(h.NetRx)-1] <= 0 || h.NetTx[len(h.NetTx)-1] <= 0 {
		t.Fatalf("网络分向速率异常: rx=%v tx=%v", h.NetRx, h.NetTx)
	}
	snap := a.computeMonitorSnapshot(a.Distros[0], true, "采样中…", "未运行")
	if !strings.Contains(snap.diskSub, "18 GiB / 256 GiB") {
		t.Fatalf("磁盘容量未统一为 GiB: %q", snap.diskSub)
	}
	if !strings.Contains(snap.memLine, "(25%)") {
		t.Fatalf("内存缺少虚拟机占用百分比: %q", snap.memLine)
	}
	if got := formatDiskSize("16G"); got != "16 GiB" {
		t.Fatalf("formatDiskSize = %q", got)
	}
	tokens := designTokens{Accent: s.RGBA(1, 0, 0, 1), Warning: s.RGBA(0, 1, 0, 1), Danger: s.RGBA(0, 0, 1, 1)}
	if diskUsageColor(tokens, 0.5) != tokens.Accent || diskUsageColor(tokens, 0.75) != tokens.Warning || diskUsageColor(tokens, 0.9) != tokens.Danger {
		t.Fatal("磁盘阈值颜色映射错误")
	}
}
