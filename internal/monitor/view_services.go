package monitor

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/Lifeni/with-linux/internal/chart"
	"github.com/Lifeni/with-linux/internal/cmdusage"
	"github.com/Lifeni/with-linux/internal/provider"
	"github.com/Lifeni/with-linux/internal/usage"
)

// —— Docker / Caddy 状态卡 ——

func (m Model) dockerPanel(w, h int) []string {
	innerW, innerH := innerSize(w, h)
	if !m.dockerLoaded {
		return centeredPanel("Docker", "[--]", w, h, chart.Dim.Render("正在加载…"))
	}
	s := m.dockerSnap
	if s.Err != nil {
		return centeredPanel("Docker", "不可达", w, h,
			chart.Red.Render(dockerUnavailableText(s.Err)),
			chart.Dim.Render("检查 Docker 服务"),
		)
	}
	nameW := max(innerW-25, 6)
	header := dockerHeader(nameW)
	footer := metricFooter([]metricCell{
		{label: "CPU", value: chart.Pct(s.CPUPercent), style: chart.Dim},
		{label: "内存", value: chart.Bytes(float64(s.MemUsage)), style: chart.Dim},
	}, innerW)
	body := make([]string, 0, len(s.Containers))
	for _, c := range s.Containers {
		cpu := "[--]"
		cpuStyle := chart.Dim
		if c.HasCPU {
			cpu = chart.Pct(c.CPUPercent)
			cpuStyle = chart.PctStyle(c.CPUPercent)
		}
		mem := "[--]"
		if c.HasStats {
			mem = chart.Bytes(float64(c.MemUsage))
		}
		stateStyle := chart.Dim
		switch strings.ToLower(c.State) {
		case "running":
			stateStyle = chart.Green
		case "restarting", "paused":
			stateStyle = chart.Amber
		case "dead":
			stateStyle = chart.Red
		}
		name := chart.PadTo(chart.FadeText(c.Name, nameW), nameW)
		body = append(body, stateStyle.Render("●")+" "+name+" "+
			cpuStyle.Render(fmt.Sprintf("%5s", cpu))+" "+chart.Dim.Render(fmt.Sprintf("%8s", mem))+" "+
			stateStyle.Render(fmt.Sprintf("%7s", c.ShortState())))
	}
	if len(s.Containers) == 0 {
		body = append(body, centerPanelMessages(innerW, 1, chart.Dim.Render("暂无容器"))...)
	}
	lines := composeServiceCard(header, body, footer, innerH, m.dockerScroll)
	lines = finishPanel(lines, innerW, innerH, "")
	return framed("Docker", fmt.Sprintf("%d/%d", s.Running, s.Total), lines, w, h)
}

func dockerHeader(nameW int) string {
	right := func(s string, n int) string {
		return strings.Repeat(" ", max(n-lipgloss.Width(s), 0)) + s
	}
	return chart.Dim.Render("  " + chart.PadTo("容器", nameW) + " " +
		right("CPU", 5) + " " + right("内存", 8) + " " + right("状态", 7))
}

// dockerUnavailableText 把底层连接错误收成一句面板内可读的短文案。
// 完整错误保留在点击卡片打开的管理弹窗里。
func dockerUnavailableText(err error) string {
	if err == nil {
		return "无法连接 Docker"
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "no such file"), strings.Contains(msg, "not exist"):
		return "未找到 Docker 连接"
	case strings.Contains(msg, "permission denied"), strings.Contains(msg, "operation not permitted"):
		return "无权限连接 Docker"
	case strings.Contains(msg, "connection refused"):
		return "Docker 服务未运行"
	default:
		return "无法连接 Docker"
	}
}

func (m Model) caddyPanel(w, h int) []string {
	innerW, innerH := innerSize(w, h)
	if !m.caddyLoaded {
		return centeredPanel("Caddy", "[--]", w, h, chart.Dim.Render("正在加载…"))
	}
	s := m.caddySnap
	if !s.Reachable {
		return centeredPanel("Caddy", "不可达", w, h,
			chart.Red.Render("无法连接 Caddy"),
			chart.Dim.Render("检查 systemctl status caddy"),
		)
	}
	leftW := max((innerW-3)/2, 8)
	rightW := max(innerW-3-leftW, 8)
	healthValue := "[--]"
	healthStyle := chart.Dim
	if s.UpstreamsErr == nil {
		healthValue = fmt.Sprintf("%d/%d", s.Healthy, len(s.Upstreams))
		switch {
		case s.Healthy == len(s.Upstreams):
			healthStyle = chart.Green
		case s.Healthy > 0:
			healthStyle = chart.Amber
		default:
			healthStyle = chart.Red
		}
	}
	header := caddyHeader(leftW, rightW)
	footer := metricFooter([]metricCell{
		{label: "域名", value: strconv.Itoa(len(s.Domains)), style: chart.SeriesCyan},
		{label: "路由", value: strconv.Itoa(s.Routes), style: chart.SeriesCyan},
		{label: "上游", value: healthValue, style: healthStyle},
		{label: "请求", value: strconv.Itoa(s.Requests), style: chart.Dim},
	}, innerW)
	body := make([]string, 0, max(len(s.Domains), len(s.Upstreams))+1)
	rows := max(len(s.Domains), len(s.Upstreams))
	for i := 0; i < rows; i++ {
		left, right := chart.Dim.Render("—"), chart.Dim.Render("—")
		if i < len(s.Domains) {
			left = chart.Dim.Render("· ") + chart.FadeText(s.Domains[i], max(leftW-2, 1))
		}
		if i < len(s.Upstreams) {
			u := s.Upstreams[i]
			st := chart.Green
			if u.Fails > 0 {
				st = chart.Red
			}
			right = st.Render("●") + " " + chart.Text.Render(chart.ClampTo(upstreamPort(u.Address), max(rightW-2, 1)))
		}
		body = append(body, twoColumnLine(left, right, leftW, rightW))
	}
	if len(s.Domains) == 0 {
		body = append(body, centerPanelMessages(innerW, 1, chart.Dim.Render("暂无域名"))...)
	}
	lines := composeServiceCard(header, body, footer, innerH, m.caddyScroll)
	lines = finishPanel(lines, innerW, innerH, "")
	return framed("Caddy", "运行中", lines, w, h)
}

func caddyHeader(leftW, rightW int) string {
	// 数据行分别在域名/上游前放状态点与空格；列头用等宽占位，保证列名从同一起点开始。
	return twoColumnLine(chart.Dim.Render("  域名"), chart.Dim.Render("  上游"), leftW, rightW)
}

func twoColumnLine(left, right string, leftW, rightW int) string {
	return chart.PadTo(chart.ClampTo(left, leftW), leftW) + " " +
		chart.Dim.Render("│") + " " +
		chart.PadTo(chart.ClampTo(right, rightW), rightW)
}

// upstreamPort 只取反向代理目的地址的端口，避免在窄面板里放大段主机名。
func upstreamPort(addr string) string {
	if i := strings.LastIndex(addr, ":"); i >= 0 && i < len(addr)-1 {
		return addr[i:]
	}
	return addr
}

// —— 用量 ——

func (m Model) usagePanel(p providerSnapshot, w, h int) []string {
	innerW, innerH := innerSize(w, h)
	title := p.title
	if w < 24 {
		if p.id == PanelOpenCode {
			title = "OpenCode"
		} else {
			title = "Cmd Code"
		}
	}
	if p.notice != "" {
		st := chart.Amber
		if p.severity >= 2 {
			st = chart.Red
		}
		messages := []string{st.Render(chart.ClampTo(p.notice, innerW))}
		if p.retryIn > 0 {
			messages = append(messages, chart.Dim.Render(fmt.Sprintf("%ds 后重试", p.retryIn)))
		}
		if p.severity > 0 && !p.retrying {
			messages = append(messages, chart.Dim.Render("点击面板重试"))
		}
		return framed(title, "", centerPanelMessages(innerW, innerH, messages...), w, h)
	}
	if len(p.windows) == 0 {
		return framed(title, "[--]", []string{chart.Dim.Render("[--]")}, w, h)
	}
	best := p.windows[0]
	for _, win := range p.windows {
		if win.hasData && win.percent > best.percent {
			best = win
		}
	}
	value := "[--]"
	if best.hasData {
		value = chart.Pct(best.percent)
	}

	if innerH < len(p.windows) {
		// 高度不够三行：退成单行摘要，取百分比最高的那一窗（A9）
		summary := "[--]"
		if best.hasData {
			summary = best.label + " " + chart.Pct(best.percent) + " · " + best.countdown
		}
		return framed(title, value, []string{chart.Text.Render(summary)}, w, h)
	}

	// 标签列、百分比列、倒计时列都按最宽的算，三条计量条因此等宽（用户 2026-10-12 要求）
	labelW, pctW, cdW := 0, 0, 0
	pcts := make([]string, len(p.windows))
	cds := make([]string, len(p.windows))
	for i, win := range p.windows {
		labelW = max(labelW, lipgloss.Width(win.label))
		if !win.hasData {
			continue
		}
		pcts[i] = chart.Pct(win.percent)
		cds[i] = win.countdown
		if win.status != "" && win.status != "ok" {
			cds[i] = win.status // 状态比倒计时更要紧
		}
		pctW = max(pctW, lipgloss.Width(pcts[i]))
		cdW = max(cdW, lipgloss.Width(cds[i]))
	}

	showCountdown := true
	numsW := pctW + 1 + cdW
	meterW := innerW - labelW - numsW - 2
	if meterW < 1 { // 宽度不够才丢倒计时，宁可压缩计量条也优先保留右对齐时间
		showCountdown = false
		numsW = pctW
		meterW = innerW - labelW - numsW - 2
	}
	meterW = max(meterW, 1)

	lines := make([]string, 0, len(p.windows))
	for i, win := range p.windows {
		if !win.hasData {
			lines = append(lines, chart.Text.Render(chart.PadTo(win.label, labelW))+" "+
				strings.Repeat(" ", meterW)+" "+chart.Dim.Render(fmt.Sprintf("%*s", max(pctW, cdW), "[--]")))
			continue
		}
		nums := chart.PctStyle(win.percent).Render(fmt.Sprintf("%*s", pctW, pcts[i]))
		if showCountdown {
			nums += " " + chart.Dim.Render(fmt.Sprintf("%*s", cdW, cds[i]))
		}
		lines = append(lines, chart.Text.Render(chart.PadTo(win.label, labelW))+" "+
			chart.MeterH(win.percent, meterW, chart.PctStyle(win.percent))+" "+nums)
	}
	return framed(title, value, lines[:min(len(lines), innerH)], w, h)
}

// centerPanelMessages 把短状态按可见宽度水平居中，并作为一个整体在面板内容区垂直居中。
// ANSI 样式在计算宽度时不占字符，边框绘制前由 FrameColored 统一补满。
func centerPanelMessages(width, height int, messages ...string) []string {
	lines := make([]string, max(height, 0))
	if width <= 0 || height <= 0 || len(messages) == 0 {
		return lines
	}
	if len(messages) > height {
		messages = messages[:height]
	}
	start := (height - len(messages) + 1) / 2
	for i, msg := range messages {
		msg = chart.ClampTo(msg, width)
		gap := max(width-lipgloss.Width(msg), 0)
		lines[start+i] = strings.Repeat(" ", gap/2) + msg + strings.Repeat(" ", gap-gap/2)
	}
	return lines
}

// messageLines 在整页内容区居中显示一条短提示，并保证每行恰好 width 格。
func messageLines(width, height int, message string) []string {
	if width <= 0 || height <= 0 {
		return nil
	}
	out := make([]string, height)
	for i := range out {
		out[i] = strings.Repeat(" ", width)
	}
	text := chart.ClampTo(chart.Text.Render(message), width)
	gap := max(width-lipgloss.Width(text), 0)
	out[height/2] = strings.Repeat(" ", gap/2) + text + strings.Repeat(" ", gap-gap/2)
	return out
}

// compactLines 是紧凑模式：每面板 1 行数值、无线框，按 CPU/内存/网络/磁盘/用量 的顺序。
// 返回自然高度（可能超过一屏），由框架滚动。
func (m Model) compactLines(width int) []string {
	s := m.sample
	cpuFields := []string{chart.Title.Render("CPU"), chart.Text.Render(m.cpuText())}
	if len(s.CPU.PerCore) > 0 {
		cpuFields = append(cpuFields, chart.Dim.Render("最高 "+chart.Pct(peakOf(s.CPU.PerCore))))
	}
	memFields := []string{chart.Title.Render("内存"), chart.Text.Render(m.memText())}
	if s.Mem.HasData {
		memFields = append(memFields,
			chart.Dim.Render(chart.Bytes(float64(s.Mem.Used))+"/"+chart.Bytes(float64(s.Mem.Total))),
			chart.Dim.Render("缓存 "+chart.Bytes(float64(s.Mem.Cache))),
			chart.Dim.Render("可用 "+chart.Bytes(float64(s.Mem.Avail))))
	}
	netFields := []string{chart.Title.Render("网络"), chart.Dim.Render("[--]")}
	if n := primaryNet(s); n != nil {
		netFields = []string{chart.Title.Render("网络 " + n.Name)}
		if n.HasRate {
			netFields = append(netFields, chart.Text.Render("↓"+chart.Rate(n.RxRate)+" ↑"+chart.Rate(n.TxRate)))
		}
	}
	diskFields := []string{chart.Title.Render("磁盘"), chart.Dim.Render("[--]")}
	if len(s.Mount) > 0 && s.Mount[0].HasData {
		mt := s.Mount[0]
		diskFields = []string{
			chart.Title.Render("磁盘 " + mt.Path),
			chart.Text.Render(chart.Bytes(float64(mt.Used)) + "/" + chart.Bytes(float64(mt.Total)) + " " + chart.PctCeil(mt.UsePct)),
			chart.Dim.Render("可用 " + chart.Bytes(float64(mt.Avail))),
		}
		if d := firstDisk(s); d != nil && d.HasRate {
			diskFields = append(diskFields, chart.Dim.Render("读"+chart.Rate(d.ReadRate)+" 写"+chart.Rate(d.WriteRate)))
		}
	}

	var lines []string
	if m.PanelVisible(PanelCPU) {
		lines = append(lines, chart.FitFields(cpuFields, " ", width))
	}
	if m.PanelVisible(PanelMem) {
		lines = append(lines, chart.FitFields(memFields, " ", width))
	}
	if m.PanelVisible(PanelNet) {
		lines = append(lines, chart.FitFields(netFields, " ", width))
	}
	if m.PanelVisible(PanelDisk) {
		lines = append(lines, chart.FitFields(diskFields, " ", width))
	}
	if m.PanelVisible(PanelDocker) {
		lines = append(lines, m.dockerSummary(width))
	}
	if m.PanelVisible(PanelCaddy) {
		lines = append(lines, m.caddySummary(width))
	}
	for _, p := range m.providers() {
		fields := []string{chart.Title.Render(p.title)}
		if p.notice != "" {
			fields = append(fields, chart.Amber.Render(p.notice))
		} else {
			shown := 0
			for _, win := range p.windows {
				if !win.hasData {
					continue
				}
				fields = append(fields, chart.Text.Render(win.label+" "+chart.Pct(win.percent)))
				shown++
			}
			if shown == 0 {
				fields = append(fields, chart.Dim.Render("[--]"))
			}
		}
		lines = append(lines, chart.FitFields(fields, " ", width))
	}
	if len(lines) == 0 {
		lines = []string{chart.ClampTo("所有面板已隐藏 · 点 [ 设置 ] 显示", width)}
	}
	return lines
}

// winView 是一个用量窗口的渲染输入。
type winView struct {
	label     string
	hasData   bool
	percent   float64
	countdown string
	status    string
}

func openCodeWindows(s usage.Snapshot, now time.Time) []winView {
	return snapshotWindows(s, usage.Labels, now)
}

func cmdCodeWindows(s cmdusage.Snapshot, now time.Time) []winView {
	return snapshotWindows(s, cmdusage.Labels, now)
}

func snapshotWindows(s provider.Snapshot, labels [3]string, now time.Time) []winView {
	out := make([]winView, 0, len(s.Windows))
	for i, win := range s.Windows {
		v := winView{label: labels[i], countdown: "--"}
		if win != nil {
			v.hasData, v.percent, v.status = true, win.Percent, win.Status
			v.countdown = chart.Countdown(win.ResetsAt, now)
		}
		out = append(out, v)
	}
	return out
}

func peakOf(vals []float64) float64 {
	peak := 0.0
	for _, v := range vals {
		if v > peak {
			peak = v
		}
	}
	return peak
}
