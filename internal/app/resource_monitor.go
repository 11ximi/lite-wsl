package app

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"lite-wsl/internal/wsl"
)

const resourceHistoryLimit = 40

type resourceProcessSample struct {
	PID      int
	Name     string
	CPUPct   float32
	MemPct   float32
	RSSBytes uint64
}

type resourceSample struct {
	At             int64
	DistroCPUTicks uint64
	VMCPUTicks     uint64
	CPUCores       int
	CPUPct         float32
	HasCPU         bool

	MemUsedBytes  uint64
	MemTotalBytes uint64
	MemIsolated   bool
	MemRatio      float32
	HasMem        bool

	DiskRatio float32
	HasDisk   bool

	NetRxBytes uint64
	NetTxBytes uint64
	HasNet     bool
	NetRxBps   float64
	NetTxBps   float64
	HasNetRate bool

	UptimeSeconds uint64
	CorePct       []float32
	Processes     []resourceProcessSample
}

type distroResourceHistory struct {
	Prev          *resourceSample
	Last          resourceSample
	CPU           []float32 // 0..100
	Mem           []float32 // 0..100
	Net           []float32 // total bytes/s (rx+tx)
	NetRx         []float32 // downlink bytes/s
	NetTx         []float32 // uplink bytes/s
	PrevCoreTicks []uint64
	PrevProcTicks map[int]uint64
}

func appendSample(series []float32, v float32) []float32 {
	if len(series) < resourceHistoryLimit {
		if cap(series) == 0 {
			series = make([]float32, 0, resourceHistoryLimit)
		}
		return append(series, v)
	}
	copy(series, series[1:])
	series[len(series)-1] = v
	return series
}

// recordResourceHistory 将当前 App.Resources 中的最新采样并入按发行版隔离的滑动窗口历史，
// 并在相邻两次采样之间计算真实的 CPU 百分比与网络吞吐率。
func (a *App) recordResourceHistory() {
	if a.ResourceHistory == nil {
		a.ResourceHistory = map[string]*distroResourceHistory{}
	}
	running := map[string]bool{}
	known := map[string]bool{}
	for _, d := range a.Distros {
		known[d.Name] = true
		if d.State == wsl.Running {
			running[d.Name] = true
		} else if h, ok := a.ResourceHistory[d.Name]; ok {
			// 已停止发行版清空计数器与当前快照，避免重启差分尖峰和残留旧进程。
			h.Prev = nil
			h.PrevCoreTicks = nil
			h.PrevProcTicks = nil
			h.Last = resourceSample{}
			h.CPU, h.Mem, h.Net, h.NetRx, h.NetTx = nil, nil, nil, nil, nil
		}
	}
	// 已删除/注销的发行版不再保留历史窗口，避免长时间运行积累已不存在的条目。
	if len(a.Distros) > 0 {
		for name := range a.ResourceHistory {
			if !known[name] {
				delete(a.ResourceHistory, name)
			}
		}
	}
	for name, r := range a.Resources {
		if len(a.Distros) > 0 && !running[name] {
			continue
		}
		h := a.ResourceHistory[name]
		if h == nil {
			h = &distroResourceHistory{}
			a.ResourceHistory[name] = h
		}
		sample := resourceSample{
			At:             r.SampledAt,
			DistroCPUTicks: r.DistroCPUTicks,
			VMCPUTicks:     r.VMCPUTicks,
			CPUCores:       r.CPUCores,
			NetRxBytes:     r.NetRxBytes,
			NetTxBytes:     r.NetTxBytes,
			HasNet:         r.HasNet,
		}
		// CPU：利用各发行版独立的 PID 命名空间进程累计 jiffies 与共享 VM 总 jiffies 的差值。
		if h.Prev != nil && r.VMCPUTicks > h.Prev.VMCPUTicks && r.DistroCPUTicks >= h.Prev.DistroCPUTicks {
			pct := float32(r.DistroCPUTicks-h.Prev.DistroCPUTicks) / float32(r.VMCPUTicks-h.Prev.VMCPUTicks) * 100
			if pct < 0 {
				pct = 0
			}
			if pct > 100 {
				pct = 100
			}
			sample.CPUPct = pct
			sample.HasCPU = true
			h.CPU = appendSample(h.CPU, pct)
		}

		// 内存：优先使用本发行版进程 VmRSS 总和（按 PID 命名空间隔离），否则回退共享 VM 内存。
		vmTotalKB, vmAvailKB := parseMeminfoKB(r.Memory)
		vmTotalBytes := vmTotalKB * 1024
		vmUsedBytes := (vmTotalKB - min(vmAvailKB, vmTotalKB)) * 1024
		sample.MemTotalBytes = vmTotalBytes
		if r.DistroRSSBytes > 0 {
			sample.MemUsedBytes = r.DistroRSSBytes
			sample.MemIsolated = true
			sample.HasMem = true
		} else if vmTotalBytes > 0 {
			sample.MemUsedBytes = vmUsedBytes
			sample.HasMem = true
		}
		if sample.HasMem && vmTotalBytes > 0 {
			ratio := float32(sample.MemUsedBytes) / float32(vmTotalBytes)
			if ratio > 1 {
				ratio = 1
			}
			sample.MemRatio = ratio
			h.Mem = appendSample(h.Mem, ratio*100)
		}

		// 网络：/proc/net/dev 累计字节差分。
		if h.Prev != nil && r.HasNet && h.Prev.HasNet && r.SampledAt > h.Prev.At &&
			r.NetRxBytes >= h.Prev.NetRxBytes && r.NetTxBytes >= h.Prev.NetTxBytes {
			dt := float64(r.SampledAt-h.Prev.At) / 1e9
			if dt > 0 {
				sample.NetRxBps = float64(r.NetRxBytes-h.Prev.NetRxBytes) / dt
				sample.NetTxBps = float64(r.NetTxBytes-h.Prev.NetTxBytes) / dt
				sample.HasNetRate = true
				h.Net = appendSample(h.Net, float32(sample.NetRxBps+sample.NetTxBps))
				h.NetRx = appendSample(h.NetRx, float32(sample.NetRxBps))
				h.NetTx = appendSample(h.NetTx, float32(sample.NetTxBps))
			}
		}

		sample.UptimeSeconds = r.UptimeSeconds
		perCoreDenom := float64(0)
		if h.Prev != nil && r.VMCPUTicks > h.Prev.VMCPUTicks && r.CPUCores > 0 {
			perCoreDenom = float64(r.VMCPUTicks-h.Prev.VMCPUTicks) / float64(r.CPUCores)
		}
		if perCoreDenom > 0 && len(h.PrevCoreTicks) == len(r.CPUCoreTicks) && len(r.CPUCoreTicks) > 0 {
			sample.CorePct = make([]float32, len(r.CPUCoreTicks))
			for i, ticks := range r.CPUCoreTicks {
				if ticks < h.PrevCoreTicks[i] {
					continue
				}
				pct := float32(float64(ticks-h.PrevCoreTicks[i]) / perCoreDenom * 100)
				if pct < 0 {
					pct = 0
				}
				if pct > 100 {
					pct = 100
				}
				sample.CorePct[i] = pct
			}
		}
		memDenom := vmTotalBytes
		if r.DistroRSSBytes > 0 {
			memDenom = r.DistroRSSBytes
		}
		nextProcTicks := make(map[int]uint64, len(r.Processes))
		sample.Processes = make([]resourceProcessSample, 0, len(r.Processes))
		for _, p := range r.Processes {
			ps := resourceProcessSample{PID: p.PID, Name: p.Name, RSSBytes: p.RSSBytes}
			if memDenom > 0 {
				pct := float32(float64(p.RSSBytes) / float64(memDenom) * 100)
				if pct < 0 {
					pct = 0
				}
				if pct > 100 {
					pct = 100
				}
				ps.MemPct = pct
			}
			if perCoreDenom > 0 && h.PrevProcTicks != nil {
				if old, ok := h.PrevProcTicks[p.PID]; ok && p.CPUTicks >= old {
					ps.CPUPct = float32(float64(p.CPUTicks-old) / perCoreDenom * 100)
				}
			}
			sample.Processes = append(sample.Processes, ps)
			nextProcTicks[p.PID] = p.CPUTicks
		}

		// Prev 只参与下一轮差分；清空进程切片，当前快照只由 Last 持有。
		prevCopy := sample
		prevCopy.Processes = nil
		prevCopy.CorePct = nil
		h.Prev = &prevCopy
		h.Last = sample
		h.PrevCoreTicks = append(h.PrevCoreTicks[:0], r.CPUCoreTicks...)
		h.PrevProcTicks = nextProcTicks
	}
}

func parseMeminfoKB(raw string) (total, available uint64) {
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		n, _ := strconv.ParseUint(f[1], 10, 64)
		switch f[0] {
		case "MemTotal:":
			total = n
		case "MemAvailable:":
			available = n
		}
	}
	return total, available
}

func formatBytesIEC(b uint64) string {
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
		tib = 1024 * gib
	)
	switch {
	case b >= tib:
		return fmt.Sprintf("%.2f TiB", float64(b)/tib)
	case b >= gib:
		return fmt.Sprintf("%.2f GiB", float64(b)/gib)
	case b >= mib:
		return fmt.Sprintf("%.0f MiB", float64(b)/mib)
	case b >= kib:
		return fmt.Sprintf("%.0f KiB", float64(b)/kib)
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func formatDiskSize(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return s
	}
	unit := map[byte]string{'K': "KiB", 'M': "MiB", 'G': "GiB", 'T': "TiB", 'P': "PiB"}
	last := s[len(s)-1]
	if name := unit[last]; name != "" && len(s) > 1 {
		if _, err := strconv.ParseFloat(s[:len(s)-1], 64); err == nil {
			return s[:len(s)-1] + " " + name
		}
	}
	return s
}

func formatRate(bps float64) string {
	if bps < 0 || math.IsNaN(bps) || math.IsInf(bps, 0) {
		return "0 B/s"
	}
	switch {
	case bps >= 1<<30:
		return fmt.Sprintf("%.1f GB/s", bps/(1<<30))
	case bps >= 1<<20:
		return fmt.Sprintf("%.1f MB/s", bps/(1<<20))
	case bps >= 1<<10:
		return fmt.Sprintf("%.0f KB/s", bps/(1<<10))
	default:
		return fmt.Sprintf("%.0f B/s", bps)
	}
}

func colorWithAlpha(c s.Color, alpha float32) s.Color {
	return s.RGBA(c.R, c.G, c.B, alpha)
}

// sparklineChart 使用 MyGo 矢量 Painter 绘制带水平网格线与渐变面积填充的折线图。
// maxVal <= 0 时自动按序列峰值缩放（适合网络吞吐率）。
func sparklineChart(key string, points []float32, maxVal float32, stroke s.Color, emptyLabel string, height ...float32) {
	pts := points
	sparklineChartOf(key, nil, func() []float32 { return pts }, maxVal, stroke, emptyLabel, height...)
}

type sparklineSeries struct {
	points func() []float32
	stroke s.Color
	fill   bool
}

// sparklineChartOf 在保持画布元素常驻挂载的前提下响应 rev 重绘曲线，避免每次轮询销毁重建节点。
// 曲线直接画在卡片表面，用平滑贝塞尔折线、渐变面积与末端光晕表达趋势。
func sparklineChartOf(key string, rev *ui.Signal[uint64], points func() []float32, maxVal float32, stroke s.Color, emptyLabel string, height ...float32) {
	sparklineSeriesChartOf(key, rev, []sparklineSeries{{points: points, stroke: stroke, fill: true}}, maxVal, emptyLabel, height...)
}

func sparklineSeriesChartOf(key string, rev *ui.Signal[uint64], series []sparklineSeries, maxVal float32, emptyLabel string, height ...float32) {
	d := design()
	chartH := float32(54)
	if len(height) > 0 && height[0] > 0 {
		chartH = height[0]
	}
	box := ui.Box().Key(key).Style(s.Width(s.Fill), s.Height(chartH), s.Overflow(s.Clip))
	if rev != nil {
		ui.Effect(func() {
			rev.Get()
			box.Repaint()
		})
	}
	readSeries := func() [][]float32 {
		data := make([][]float32, len(series))
		for i := range series {
			if series[i].points != nil {
				data[i] = series[i].points()
			}
		}
		return data
	}
	hasData := func() bool {
		for _, pts := range readSeries() {
			if len(pts) > 0 {
				return true
			}
		}
		return false
	}
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 12 || r.H <= 8 {
			return
		}
		padX := float32(6)
		padY := float32(6)
		w := r.W - padX*2
		h := r.H - padY*2
		x0 := r.X + padX
		y0 := r.Y + padY
		baseY := y0 + h

		data := readSeries()
		anyData := false
		for _, pts := range data {
			if len(pts) > 0 {
				anyData = true
				break
			}
		}
		if !anyData {
			return
		}
		// 只保留一条极淡的底基线作读数参考，不在卡片中间画网格。
		p.Line(r.X, baseY, r.X+r.W, baseY, 1, glassLine(d, d.Line1))
		ceiling := maxVal
		if ceiling <= 0 {
			for _, pts := range data {
				for _, v := range pts {
					if v > ceiling {
						ceiling = v
					}
				}
			}
			if ceiling < 1024 {
				ceiling = 1024
			}
			ceiling *= 1.15
		}
		yFor := func(v float32) float32 {
			ratio := v / ceiling
			if ratio < 0 {
				ratio = 0
			}
			if ratio > 1 {
				ratio = 1
			}
			return baseY - h*ratio
		}

		for si, pts := range data {
			if len(pts) == 0 {
				continue
			}
			stroke := series[si].stroke
			n := len(pts)
			var linePath, areaPath ui.Path
			linePath.Cap(ui.RoundCap).Join(ui.RoundJoin)
			areaPath.Cap(ui.RoundCap).Join(ui.RoundJoin)
			if n == 1 {
				cy := yFor(pts[0])
				linePath.MoveTo(x0, cy).LineTo(x0+w, cy)
				areaPath.MoveTo(x0, baseY).LineTo(x0, cy).LineTo(x0+w, cy).LineTo(x0+w, baseY).Close()
			} else {
				step := w / float32(max(resourceHistoryLimit-1, n-1))
				startX := x0 + w - step*float32(n-1)
				prevX, prevY := float32(0), float32(0)
				for i, v := range pts {
					px := startX + step*float32(i)
					py := yFor(v)
					if i == 0 {
						prevX, prevY = px, py
						linePath.MoveTo(px, py)
						areaPath.MoveTo(px, baseY).LineTo(px, py)
						continue
					}
					// 水平切线的三次贝塞尔平滑连接相邻采样点，不产生越界过冲。
					dx := (px - prevX) / 2
					linePath.CubeTo(prevX+dx, prevY, px-dx, py, px, py)
					areaPath.CubeTo(prevX+dx, prevY, px-dx, py, px, py)
					prevX, prevY = px, py
				}
				areaPath.LineTo(prevX, baseY).Close()
			}
			if series[si].fill {
				topAlpha := float32(0.18)
				if !d.Dark {
					topAlpha = 0.12
				}
				p.FillPathGradient(&areaPath, ui.LinearGradient{
					Angle: 180,
					From:  colorWithAlpha(stroke, topAlpha),
					To:    colorWithAlpha(stroke, 0.01),
				})
			}
			p.StrokePath(&linePath, 2, stroke)
			// 末端光晕 + 实心圆点，明确“当前值”位置。
			lastY := yFor(pts[n-1])
			lastX := x0 + w
			var halo, dot ui.Path
			halo.Circle(lastX, lastY, 5.5)
			p.FillPath(&halo, colorWithAlpha(stroke, 0.18))
			dot.Circle(lastX, lastY, 2.6)
			p.FillPath(&dot, stroke)
		}
	})
	if emptyLabel != "" {
		box.Style(s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Show(func() bool {
				if rev != nil {
					rev.Get()
				}
				return !hasData()
			}, func() {
				ui.Text(emptyLabel).Style(s.FontSize(captionSize), s.TextColor(d.Text4), s.SingleLine(true))
			}, nil)
		})
	}
}

func topCPUProcesses(procs []resourceProcessSample, limit int) []resourceProcessSample {
	out := append([]resourceProcessSample(nil), procs...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CPUPct != out[j].CPUPct {
			return out[i].CPUPct > out[j].CPUPct
		}
		if out[i].RSSBytes != out[j].RSSBytes {
			return out[i].RSSBytes > out[j].RSSBytes
		}
		return out[i].PID < out[j].PID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func topMemoryProcesses(procs []resourceProcessSample, limit int) []resourceProcessSample {
	out := append([]resourceProcessSample(nil), procs...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].RSSBytes != out[j].RSSBytes {
			return out[i].RSSBytes > out[j].RSSBytes
		}
		return out[i].PID < out[j].PID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func seriesAveragePeak(series []float32) (avg, peak float32) {
	if len(series) == 0 {
		return 0, 0
	}
	var sum float32
	for _, v := range series {
		sum += v
		if v > peak {
			peak = v
		}
	}
	return sum / float32(len(series)), peak
}

// monitorCard 统一四张资源卡片的结构：图标标题、主数值（按文案长度选择字号）、
// 说明行与底部可视化区；主数值用等宽数字字体保持轮询时宽度稳定。
func monitorCard(key, iconName, title, tooltip string, valueSize float32, primaryVal, subVal func() string, badgeText string, accent func() s.Color, muted bool, onClick func(), chart func()) {
	d := design()
	var card ui.Element
	titleColor, valueColor, subColor := d.Text, d.Text, d.Text3
	if muted {
		titleColor, valueColor, subColor = d.Text2, d.Text3, d.Text4
	}
	iconColor := func() s.Color {
		if muted {
			return d.Text4
		}
		return accent()
	}
	iconBg := func() s.Color {
		if muted {
			return d.Line1
		}
		return mix(d.Surface, accent(), 0.14)
	}
	bg := cardGlassBg(d)
	if muted {
		bg = tintedSurface(d, d.SubtleFill, 0.26, 0.42)
	}
	base := []s.Attr{s.Direction(s.Vertical), s.Width(s.Fill), s.Padding(14), s.Gap(8)}
	if onClick != nil {
		base = append(base, s.Align(s.Stretch))
		card = ui.ButtonBase().Key(key).Label(title).Tooltip(tooltip).Style(base...)
		applyPressScale(card)
		card.OnClick(onClick)
	} else {
		card = ui.Column().Key(key).Style(base...)
	}
	card = applyCardChrome(card, d)
	card.Style(s.Background(bg))
	if onClick != nil {
		card.Style(s.Hover(s.Background(cardGlassHoverBg(d))), s.Pressed(s.Background(cardGlassPressedBg(d))))
	}
	card.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Box().Style(s.Width(26), s.Height(26), s.Radius(controlRadius), s.Background(iconBg), s.BorderWidth(1), s.BorderColor(func() s.Color { return colorWithAlpha(iconColor(), 0.16) }), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
				ui.Icon(iconSVG(iconName)).Style(s.FontSize(iconSm), s.TextColor(iconColor))
			})
			ui.Text(title).Style(s.FontSize(bodySize), s.FontWeight(600), s.TextColor(titleColor), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
			if badgeText != "" {
				badge(badgeText, d.Warning, d.WarningSoft)
			} else if onClick != nil {
				ui.Icon(iconSVG("chevron")).Style(s.FontSize(iconXs), s.TextColor(d.Text4), s.NoShrink(true))
			}
		})
		ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
			ui.Text(primaryVal).Style(s.Font(monoFont), s.FontSize(valueSize), s.FontWeight(600), s.FontFeatures("tnum"), s.TextColor(valueColor), s.SingleLine(true), s.LineHeight(1.15))
			ui.Text(subVal).Style(s.FontSize(captionSize), s.TextColor(subColor), s.SingleLine(true)).Tooltip(subVal())
		})
		// 可视化区吸底，四张卡片高度对齐时基线与图表位置保持一致。
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Justify(s.End)).Children(chart)
	})
}

// diskMeterOf 是磁盘卡片底部的 8 DIP 容量条：比例由弹簧平滑追到真实值，
// 轨道保留极淡的玻璃底与发丝线，与另三张卡片的曲线区域保持同一视觉分量。
func diskMeterOf(key string, ratio func() float32, barColor func() s.Color) {
	d := design()
	normalized := func() float32 {
		r := ratio()
		if r < 0 {
			r = 0
		}
		if r > 1 {
			r = 1
		}
		pct := r * 100
		if pct > 0 && pct < 2 {
			pct = 2
		}
		return pct
	}
	track := ui.Box().Key(key).Style(s.Width(s.Fill), s.Height(8), s.Radius(pillRadius), s.Background(glassWellBg(d)), s.BorderWidth(1), s.BorderColor(glassLine(d, d.Line1)), s.Overflow(s.Clip))
	fillPct := ui.AnimateTo(normalized, springSmooth)
	track.Children(func() {
		ui.Box().Style(
			s.Height(s.Fill), s.Width(func() s.Length { return s.Percent(fillPct.Get()) }),
			s.Radius(pillRadius), s.Background(barColor),
		)
	})
}

// resourceStoppedBanner 在资源监视工作区顶部明确提示发行版未运行，避免把空图表误认为采样故障。
func (a *App) resourceStoppedBanner(x wsl.Distro) {
	d := design()
	title := a.t("Distribution is not running")
	body := a.t("%s is stopped. CPU, memory, disk and process data are unavailable; stopped distributions are never started automatically.", x.Name)
	if x.State != wsl.Stopped {
		title = a.t("Distribution is transitioning")
		body = a.t("%s is transitioning or in an unknown state; resource data is unavailable.", x.Name)
	}
	warnBg := tintedSurface(d, mix(d.Surface, d.Warning, 0.10), 0.34, 0.56)
	border := mix(d.Line2, d.Warning, 0.32)
	ui.Row().Key("resource-stopped-banner").Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(12), s.Radius(cardRadius), s.Background(warnBg), s.BorderWidth(1), s.BorderColor(border), s.Align(s.Center)).Children(func() {
		ui.Box().Style(s.Width(32), s.Height(32), s.Radius(controlRadius), s.Background(d.WarningSoft), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			ui.Icon(iconSVG("power")).Style(s.FontSize(iconMd), s.TextColor(d.Warning))
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(160), s.Gap(2)).Children(func() {
			ui.Text(title).Style(s.FontSize(bodySize), s.FontWeight(600), s.TextColor(d.Text), s.SingleLine(true))
			ui.Text(body).Style(s.FontSize(metaSize), s.TextColor(d.Text3), s.LineHeight(1.4))
		})
		if x.State == wsl.Stopped {
			actionButton(a.t("Start distribution"), "play", secondary).Label(a.t("Start distribution") + " " + x.Name).OnClick(func() {
				a.runLifecycle("start", x)
				a.invalidate()
			})
		}
	})
}

type monitorSnapshotView struct {
	cpuVal, cpuSub  string
	cpuPts          []float32
	memVal, memLine string
	memPts          []float32
	diskVal         string
	diskSub         string
	diskRatio       float32
	diskHasBar      bool
	netVal, netSub  string
	netPts          []float32
}

func (a *App) computeMonitorSnapshot(x wsl.Distro, running bool, samplingText, stoppedText string) monitorSnapshotView {
	raw, hasRaw := a.Resources[x.Name]
	var hist *distroResourceHistory
	if a.ResourceHistory != nil {
		hist = a.ResourceHistory[x.Name]
	}
	memMetric, diskMetric, loadMetric := a.resourceMetrics(x)
	loadShort := "—"
	if fields := strings.Fields(loadMetric.Value); len(fields) > 0 {
		loadShort = fields[0]
	}

	out := monitorSnapshotView{
		cpuVal:  "—",
		cpuSub:  stoppedText,
		memVal:  "—",
		memLine: stoppedText,
		diskVal: "—",
		diskSub: stoppedText,
		netVal:  "—",
		netSub:  stoppedText,
	}
	if !running {
		return out
	}

	// 1. CPU
	out.cpuSub = ""
	if hist != nil && hist.Last.HasCPU {
		out.cpuVal = fmt.Sprintf("%.1f%%", hist.Last.CPUPct)
		out.cpuPts = hist.CPU
		if cores := hist.Last.CPUCores; cores > 0 {
			out.cpuSub = fmt.Sprintf(a.t("%d logical cores · load %s"), cores, loadShort)
		} else {
			out.cpuSub = a.t("Load average (not CPU utilization)") + " · " + loadShort
		}
	} else if hasRaw && raw.CPUCores > 0 {
		out.cpuSub = fmt.Sprintf(a.t("%d logical cores · load %s"), raw.CPUCores, loadShort)
	}

	// 2. 内存
	memSub := ""
	vmMemSub := func() string {
		if memMetric.Value == "" || memMetric.Value == "—" {
			return ""
		}
		text := fmt.Sprintf(a.t("VM total used %s"), memMetric.Value)
		if memMetric.Percent != "" {
			text += " (" + memMetric.Percent + ")"
		}
		return text
	}
	memIsolated := true
	if hist != nil && hist.Last.HasMem {
		out.memPts = hist.Mem
		if hist.Last.MemIsolated {
			out.memVal = formatBytesIEC(hist.Last.MemUsedBytes)
			memSub = vmMemSub()
			if memSub == "" && hist.Last.MemTotalBytes > 0 {
				memSub = "/ " + formatBytesIEC(hist.Last.MemTotalBytes)
			}
		} else {
			memIsolated = false
			out.memVal = compactCardMetric(memMetric.Value)
			memSub = a.t("WSL VM memory (shared)")
		}
	} else if hasRaw && memMetric.Value != "" && memMetric.Value != "—" {
		if raw.DistroRSSBytes > 0 {
			out.memVal = formatBytesIEC(raw.DistroRSSBytes)
			memSub = vmMemSub()
		} else {
			memIsolated = false
			out.memVal = compactCardMetric(memMetric.Value)
			memSub = a.t("WSL VM memory (shared)")
		}
	}
	out.memLine = memSub
	if memIsolated && memSub != "" {
		out.memLine = a.t("Process RSS") + " · " + memSub
	}

	// 3. 磁盘：主数值取使用百分比，已用/总量与挂载点放说明行。
	rootLine := a.t("Root filesystem /")
	out.diskSub = rootLine
	if diskMetric.Value != "" && diskMetric.Value != "—" {
		if diskMetric.Percent != "" {
			out.diskVal = diskMetric.Percent
			if parts := strings.SplitN(diskMetric.Value, " / ", 2); len(parts) == 2 {
				out.diskSub = formatDiskSize(parts[0]) + " / " + formatDiskSize(parts[1]) + " · " + rootLine
			} else {
				out.diskSub = diskMetric.Value + " · " + rootLine
			}
		} else {
			out.diskVal = diskMetric.Value
		}
	}
	out.diskRatio = diskMetric.Ratio
	out.diskHasBar = diskMetric.HasBar

	// 4. 网络
	out.netSub = ""
	if hist != nil && hist.Last.HasNetRate {
		out.netVal = fmt.Sprintf(a.t("Down %s · Up %s"), formatRate(hist.Last.NetRxBps), formatRate(hist.Last.NetTxBps))
		out.netSub = fmt.Sprintf(a.t("Total down %s · up %s"), formatBytesIEC(hist.Last.NetRxBytes), formatBytesIEC(hist.Last.NetTxBytes))
		out.netPts = hist.Net
	} else if hasRaw && raw.HasNet {
		out.netSub = fmt.Sprintf(a.t("Total down %s · up %s"), formatBytesIEC(raw.NetRxBytes), formatBytesIEC(raw.NetTxBytes))
	}
	return out
}

func diskUsageColor(d designTokens, ratio float32) s.Color {
	if ratio > 0.85 {
		return d.Danger
	}
	if ratio > 0.70 {
		return d.Warning
	}
	return d.Accent
}

// viewResourceMonitor 以 4 张独立图表卡片呈现 CPU、内存、磁盘与网络；CPU/内存可点击打开进程详情。
// 运行中轮询通过响应式 Text / Draw / Show 就地刷新数值与曲线，不重建卡片元素树。
func (a *App) viewResourceMonitor(x wsl.Distro) {
	c := ui.Current()
	d := design()
	size := c.Size()
	rev := a.revisionSignal()
	running := x.State == wsl.Running

	samplingText := a.t("Sampling…")
	stoppedText := a.t("Distribution not running")
	emptyText := ""
	if running {
		emptyText = samplingText
	}

	snap := func() monitorSnapshotView {
		rev.Get()
		return a.computeMonitorSnapshot(x, running, samplingText, stoppedText)
	}
	diskColor := func() s.Color {
		return diskUsageColor(d, snap().diskRatio)
	}

	headerBadge := ""
	if !running {
		headerBadge = a.t("Off")
		a.resourceStoppedBanner(x)
	}

	ui.Box().Key("resource-monitor-grid").Style(s.Columns(func() s.TrackList {
		cols := 2
		if size.Get().Width < 820 {
			cols = 1
		}
		return s.Repeat(cols, s.Fr(1))
	}), s.Gap(12)).Children(func() {
		cpuTip := a.t("CPU usage in this distro; click for cores and processes.")
		memTip := a.t("Process memory usage in this distro; click for process details.")
		if !running {
			cpuTip, memTip = a.t("The distribution is stopped. Start it to inspect processes and resource details."), a.t("The distribution is stopped. Start it to inspect processes and resource details.")
		}
		monitorCard("mon-card-cpu", "load", a.t("CPU usage"), cpuTip, 26,
			func() string { return snap().cpuVal },
			func() string { return snap().cpuSub },
			headerBadge, func() s.Color { return d.Accent }, !running, func() {
				a.ResourceModal = "cpu"
				a.invalidate()
			}, func() {
				sparklineChartOf("chart-cpu", rev, func() []float32 {
					if !running || a.ResourceHistory == nil {
						return nil
					}
					if h := a.ResourceHistory[x.Name]; h != nil {
						return h.CPU
					}
					return nil
				}, 100, d.Accent, emptyText)
			})
		monitorCard("mon-card-mem", "memory", a.t("Memory"), memTip, 26,
			func() string { return snap().memVal },
			func() string { return snap().memLine },
			headerBadge, func() s.Color { return d.Success }, !running, func() {
				a.ResourceModal = "memory"
				a.invalidate()
			}, func() {
				sparklineChartOf("chart-mem", rev, func() []float32 {
					if !running || a.ResourceHistory == nil {
						return nil
					}
					if h := a.ResourceHistory[x.Name]; h != nil {
						return h.Mem
					}
					return nil
				}, 100, d.Success, emptyText)
			})
		monitorCard("mon-card-disk", "disk", a.t("Disk"), a.t("Root filesystem (df, not VHDX file size)"), 26,
			func() string { return snap().diskVal },
			func() string { return snap().diskSub },
			headerBadge, diskColor, !running, nil, func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(54), s.Justify(s.Center)).Children(func() {
					ui.Show(func() bool { return running && snap().diskHasBar }, func() {
						diskMeterOf("chart-disk-bar", func() float32 { return snap().diskRatio }, diskColor)
					}, func() {
						if emptyText == "" {
							return
						}
						ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center)).Children(func() {
							ui.Text(emptyText).Style(s.FontSize(captionSize), s.TextColor(d.Text4), s.SingleLine(true))
						})
					})
				})
			})
		monitorCard("mon-card-net", "network", a.t("Network"), a.t("Current downlink and uplink rates and totals."), 22,
			func() string { return snap().netVal },
			func() string { return snap().netSub },
			headerBadge, func() s.Color { return d.Warning }, !running, nil, func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(10), s.Align(s.Center)).Children(func() {
						legend := func(color s.Color, label string) {
							ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
								ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(color))
								ui.Text(label).Style(s.FontSize(10), s.TextColor(d.Text4), s.SingleLine(true))
							})
						}
						legend(d.Accent, a.t("Down"))
						legend(d.Warning, a.t("Up"))
					})
					sparklineSeriesChartOf("chart-net", rev, []sparklineSeries{
						{points: func() []float32 {
							if !running || a.ResourceHistory == nil {
								return nil
							}
							if h := a.ResourceHistory[x.Name]; h != nil {
								if len(h.NetRx) > 0 {
									return h.NetRx
								}
								return h.Net
							}
							return nil
						}, stroke: d.Accent, fill: true},
						{points: func() []float32 {
							if !running || a.ResourceHistory == nil {
								return nil
							}
							if h := a.ResourceHistory[x.Name]; h != nil {
								return h.NetTx
							}
							return nil
						}, stroke: d.Warning, fill: false},
					}, 0, emptyText, 36)
				})
			})
	})
}
