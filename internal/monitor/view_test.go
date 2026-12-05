package monitor

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"

	"github.com/Lifeni/with-linux/internal/caddy"
	"github.com/Lifeni/with-linux/internal/docker"
	"github.com/Lifeni/with-linux/internal/grid"
	"github.com/Lifeni/with-linux/internal/sysstat"
)

func panelTextMargins(lines []string, text string) (row, left, right int, ok bool) {
	target := []rune(text)
	for y, line := range lines {
		runes := []rune(plain(line))
		for i := 0; i+len(target) <= len(runes); i++ {
			if string(runes[i:i+len(target)]) != text {
				continue
			}
			left = lipgloss.Width(string(runes[:i])) - 2
			right = lipgloss.Width(string(runes)) - lipgloss.Width(string(runes[:i])) - lipgloss.Width(text) - 2
			return y, left, right, true
		}
	}
	return 0, 0, 0, false
}

func assertPanelTextHorizontallyCentered(t *testing.T, lines []string, text string) {
	t.Helper()
	_, left, right, ok := panelTextMargins(lines, text)
	if !ok {
		t.Fatalf("面板中找不到 %q：\n%s", text, plainPage(lines))
	}
	delta := left - right
	if delta < 0 {
		delta = -delta
	}
	if left < 0 || right < 0 || delta > 1 {
		t.Errorf("%q 没有水平居中：left=%d right=%d\n%s", text, left, right, plainPage(lines))
	}
}

func assertCenteredPanelMessages(t *testing.T, lines []string, messages ...string) {
	t.Helper()
	if len(lines) < 2 || len(messages) == 0 {
		t.Fatalf("面板高度或消息数不合法：lines=%d messages=%d", len(lines), len(messages))
	}
	bodyH := len(lines) - 2
	start := 1 + (bodyH-len(messages)+1)/2
	for i, msg := range messages {
		row, _, _, ok := panelTextMargins(lines, msg)
		if !ok {
			t.Fatalf("面板中找不到 %q：\n%s", msg, plainPage(lines))
		}
		if row != start+i {
			t.Errorf("%q 行号 = %d, want %d（消息组应垂直居中）", msg, row, start+i)
		}
		assertPanelTextHorizontallyCentered(t, lines, msg)
	}
}

// TestLinesNeverWrap 是最重要的不变量：任何宽高、任何可见性组合下，
// 每行可见宽度都不超过终端宽度（超了终端就会折行、三段式布局就散了）。
func TestLinesNeverWrap(t *testing.T) {
	widths := []int{20, 30, 40, 59, 60, 79, 80, 100, 120, 200}
	heights := []int{1, 4, 9, 12, 14, 20, 24, 28, 40}
	combos := [][2]bool{{true, true}, {true, false}, {false, true}, {false, false}}

	checked := 0
	for _, w := range widths {
		for _, h := range heights {
			for _, c := range combos {
				m := testModel(t, c[0], c[1])
				lines := m.Lines(w, h)
				if len(lines) == 0 {
					t.Fatalf("%dx%d 出了 0 行", w, h)
				}
				// 宽屏图表模式恰好 height 行；窄屏会按完整面板下限拉高并交给页面滚动；
				// 紧凑模式是自然高度（CPU/内存/网络/磁盘/Docker/Caddy ＋ 至多 2 个提供商 = 最多 8 行）。
				// 注意不能用「行数 == h」判断模式：紧凑模式也可能恰好出 h 行。
				layoutH := m.LayoutHeight(w, h)
				chartMode := grid.Solve(w, layoutH, m.tree(w)) != nil
				if chartMode && len(lines) != layoutH {
					t.Fatalf("%dx%d 图表模式出了 %d 行, want %d", w, h, len(lines), layoutH)
				}
				if !chartMode && len(lines) > 8 {
					t.Fatalf("%dx%d 紧凑模式出了 %d 行, want <=8", w, h, len(lines))
				}
				for i, l := range lines {
					got := lipgloss.Width(l)
					if got > w {
						t.Fatalf("%dx%d 第 %d 行可见宽 %d 超过终端宽度（会折行）：%q",
							w, h, i, got, plain(l))
					}
					if chartMode && got != w {
						t.Fatalf("%dx%d 第 %d 行可见宽 %d, 图表模式下 want 恰好 %d（短了右侧留空洞）：%q",
							w, h, i, got, w, plain(l))
					}
				}
				checked++
			}
		}
	}
	t.Logf("不折行检查通过 %d 组（宽 × 高 × 可见性）", checked)
}

func TestChartModeFillsHeight(t *testing.T) {
	for _, size := range [][2]int{{100, 28}, {80, 24}, {120, 40}, {60, 20}} {
		m := testModel(t, true, true)
		lines := m.Lines(size[0], size[1])
		layoutH := m.LayoutHeight(size[0], size[1])
		if len(lines) != layoutH {
			t.Fatalf("%dx%d：出了 %d 行, want %d（完整布局高度）",
				size[0], size[1], len(lines), layoutH)
		}
		if size[0] < WideLayoutWidth && layoutH <= size[1] {
			t.Fatalf("%dx%d：窄屏完整布局高度 = %d，应当高于视口以显示完整面板",
				size[0], size[1], layoutH)
		}
		// 每行可见宽度必须**恰好**等于终端宽度：短了右侧会有空洞，长了终端会折行。
		// 这条比「不超过宽度」强，能抓住面板拼接时的差一格。
		for i, l := range lines {
			if got := lipgloss.Width(l); got != size[0] {
				t.Fatalf("%dx%d 第 %d 行可见宽 = %d, want 恰好 %d（%q）",
					size[0], size[1], i, got, size[0], plain(l))
			}
		}
	}
}

func TestCompactModeWhenNothingFits(t *testing.T) {
	// 宽屏高度连各面板 FloorH 都放不下 → grid 返回 nil → 紧凑模式。
	m := testModel(t, true, true)
	lines := m.Lines(160, 10)
	if len(lines) != 8 {
		t.Fatalf("紧凑模式出了 %d 行, want 8（CPU/内存/网络/磁盘/Docker/Caddy ＋ 两个用量）：%q", len(lines), lines)
	}
	page := plainPage(lines)
	for _, want := range []string{"CPU", "内存", "网络", "磁盘", "Docker", "Caddy", "OpenCode", "Command Code"} {
		if !strings.Contains(page, want) {
			t.Errorf("紧凑模式少了 %q：\n%s", want, page)
		}
	}
	// 紧凑模式没有线框
	if strings.Contains(page, "╭") {
		t.Errorf("紧凑模式不该有线框：\n%s", page)
	}
}

func TestNarrowPageKeepsFullPanelsInsteadOfCompact(t *testing.T) {
	// 窄屏不再因为视口矮而把整页压成每个面板一行；内容按完整下限展开后滚动。
	m := testModel(t, true, true)
	lines := m.Lines(59, 12)
	layoutH := m.LayoutHeight(59, 12)
	if layoutH <= 12 {
		t.Fatalf("窄屏完整布局高度 = %d, want > 12", layoutH)
	}
	if len(lines) != layoutH {
		t.Fatalf("窄屏出了 %d 行, want %d", len(lines), layoutH)
	}
	page := plainPage(lines)
	if !strings.Contains(page, "╭") {
		t.Fatalf("窄屏应保留面板线框，而不是紧凑模式：\n%s", page)
	}
	for _, want := range []string{"CPU", "内存", "网络", "磁盘", "Docker", "Caddy", "OpenCode", "Command Code"} {
		if !strings.Contains(page, want) {
			t.Errorf("窄屏完整页面少了 %q：\n%s", want, page)
		}
	}
}

func TestHiddenProviderIsAbsent(t *testing.T) {
	both := plainPage(testModel(t, true, true).Lines(100, 28))
	if !strings.Contains(both, "OpenCode Go 用量") || !strings.Contains(both, "Command Code") {
		t.Fatalf("两个都开时应当都在：\n%s", both)
	}
	onlyOC := plainPage(testModel(t, true, false).Lines(100, 28))
	if !strings.Contains(onlyOC, "OpenCode Go 用量") {
		t.Error("只开 OpenCode 时它不见了")
	}
	if strings.Contains(onlyOC, "Command Code") {
		t.Error("关掉的面板不该渲染出来")
	}
	none := plainPage(testModel(t, false, false).Lines(100, 28))
	if strings.Contains(none, "OpenCode") || strings.Contains(none, "Command Code") {
		t.Errorf("两个都关时不该有提供商面板：\n%s", none)
	}
	// 关掉整行后，上面两行变高（CPU 面板的线框行数变多）→ 页面仍然铺满，没有空行堆在底部
	m := testModel(t, false, false)
	lines := m.Lines(100, 28)
	wantH := m.LayoutHeight(100, 28)
	if got := len(lines); got != wantH {
		t.Errorf("关掉整行后出了 %d 行, want %d", got, wantH)
	}
	if strings.Contains(lines[wantH-1], "╭") {
		t.Error("最后一行不该是新面板的开头（说明高度没被上面吃掉）")
	}
}

func TestPageShowsSampledValues(t *testing.T) {
	page := plainPage(testModel(t, false, false).Lines(100, 28))
	for _, want := range []string{
		"CPU", "42%", "2.2GHz", // CPU 总占用与频率
		"内存", "4.0G/8.0G", // used/total
		"缓存", "3.0G",
		"网络 enp1s0", "↓ 下载", "50K/s", "35G", "↑ 上传", "51K/s", "23G",
		"用量", "温度", "41°C", "负载", "0.37 0.29 0.33",
		"读14K/s", "写4.0K/s", "IO 1%", "/", "21G/231G", "10%", // df 口径向上取整：9.2% → 10%
		"/boot",
		"C0 ", "C7 ", "100%", // 每核是 btop 式横条，带核心编号与百分比
	} {
		if !strings.Contains(page, want) {
			t.Errorf("页面里没有 %q：\n%s", want, page)
		}
	}
	if !strings.Contains(page, "已用 ─") {
		t.Errorf("分类标题应当用细线连接标签和数值（btop 样式）：\n%s", page)
	}
	wide := plainPage(testModel(t, false, false).Lines(160, 40))
	if got := strings.Count(wide, "Swap"); got != 1 {
		t.Errorf("宽屏 Swap 出现了 %d 次，want 1（不能把进度条和明细重复）:\n%s", got, wide)
	}
	if !strings.Contains(wide, "用户") || !strings.Contains(wide, "30%") ||
		!strings.Contains(wide, "系统") || !strings.Contains(wide, "8%") ||
		!strings.Contains(wide, "IO") || !strings.Contains(wide, "2%") {
		t.Errorf("高 CPU 面板缺少 usr/sys/io 分解：\n%s", wide)
	}
}

func TestWideLayoutKeepsNetworkWideAndAIInRail(t *testing.T) {
	m := testModel(t, true, true)
	pl := grid.Solve(WideLayoutWidth, 30, m.tree(WideLayoutWidth))
	if pl == nil {
		t.Fatal("宽屏布局没有解")
	}
	var memRect, diskRect, netRect, aiRect, dockerRect, caddyRect grid.Rect
	var haveMem, haveDisk, haveNet, haveAI, haveDocker, haveCaddy bool
	for _, p := range pl {
		switch p.Panel.ID {
		case PanelMem:
			memRect, haveMem = p.Rect, true
		case PanelDisk:
			diskRect, haveDisk = p.Rect, true
		case PanelNet:
			netRect, haveNet = p.Rect, true
		case PanelOpenCode:
			aiRect, haveAI = p.Rect, true
		case PanelDocker:
			dockerRect, haveDocker = p.Rect, true
		case PanelCaddy:
			caddyRect, haveCaddy = p.Rect, true
		}
	}
	if !haveMem || !haveDisk || !haveNet || !haveAI || !haveDocker || !haveCaddy {
		t.Fatal("宽屏布局缺少内存、磁盘、网络、AI、Docker 或 Caddy")
	}
	if netRect.W < WideLayoutWidth*3/5-2 {
		t.Errorf("网络宽度 = %d，应当吃满左侧下排", netRect.W)
	}
	if memRect.W != diskRect.W {
		t.Errorf("内存宽度 = %d，磁盘宽度 = %d，两者应一致", memRect.W, diskRect.W)
	}
	if aiRect.X < netRect.X+netRect.W {
		t.Errorf("AI 面板 X = %d，应当落在右侧服务栏（网络右边界 %d 之后）", aiRect.X, netRect.X+netRect.W)
	}
	if aiRect.Y != memRect.Y {
		t.Errorf("AI 顶部 Y = %d，应与左侧内存/磁盘上排 Y = %d 对齐", aiRect.Y, memRect.Y)
	}
	if !(aiRect.Y < dockerRect.Y && dockerRect.Y < caddyRect.Y) {
		t.Errorf("右侧栏顺序应为 AI→Docker→Caddy，实际 Y: AI=%d Docker=%d Caddy=%d",
			aiRect.Y, dockerRect.Y, caddyRect.Y)
	}
}

func TestNoDataPage(t *testing.T) {
	// 什么都没采到：不该 panic、不该显示假数据，各项都是 [--]
	m := Model{collector: sysstat.New(), now: testNow()}
	lines := m.Lines(100, 28)
	wantH := m.LayoutHeight(100, 28)
	if len(lines) != wantH {
		t.Fatalf("出了 %d 行, want %d", len(lines), wantH)
	}
	page := plainPage(lines)
	if !strings.Contains(page, "[--]") {
		t.Errorf("无数据时应当显示 [--]：\n%s", page)
	}
	for _, want := range []string{"正在采样…", "暂无数据"} {
		if !strings.Contains(page, want) {
			t.Errorf("无数据时缺少简洁状态 %q：\n%s", want, page)
		}
	}
	if strings.Contains(page, "42%") {
		t.Error("无数据时不该出现假数值")
	}
}

func TestStatusOnlyPanelsUseCenteredSimpleMessages(t *testing.T) {
	tests := []struct {
		name   string
		text   string
		render func(Model) []string
		setup  func(*Model)
	}{
		{
			name: "CPU 首次采样", text: "正在采样…",
			render: func(m Model) []string { return m.cpuPanel(40, 9) },
			setup:  func(m *Model) { m.sample.CPU = sysstat.CPU{} },
		},
		{
			name: "内存无数据", text: "暂无数据",
			render: func(m Model) []string { return m.memPanel(40, 9) },
			setup:  func(m *Model) { m.sample.Mem = sysstat.Memory{} },
		},
		{
			name: "网络无数据", text: "暂无数据",
			render: func(m Model) []string { return m.netPanel(40, 9) },
			setup:  func(m *Model) { m.sample.Net = nil },
		},
		{
			name: "磁盘无数据", text: "暂无数据",
			render: func(m Model) []string { return m.diskPanel(40, 9) },
			setup: func(m *Model) {
				m.sample.Disk = nil
				m.sample.Mount = nil
			},
		},
		{
			name: "Docker 加载中", text: "正在加载…",
			render: func(m Model) []string { return m.dockerPanel(40, 9) },
			setup:  func(m *Model) { m.dockerLoaded = false },
		},
		{
			name: "Caddy 加载中", text: "正在加载…",
			render: func(m Model) []string { return m.caddyPanel(40, 9) },
			setup:  func(m *Model) { m.caddyLoaded = false },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := testModel(t, false, false)
			tt.setup(&m)
			assertCenteredPanelMessages(t, tt.render(m), tt.text)
		})
	}
}

func TestProviderNoticeInPanel(t *testing.T) {
	m := testModel(t, true, true) // 临时 XDG 配置 → 两个提供商都没 key
	page := plainPage(m.Lines(100, 28))
	if !strings.Contains(page, "未配置 Key") {
		t.Errorf("缺 key 时面板应当提示未配置与设置入口：\n%s", page)
	}
	if !strings.Contains(page, "点击面板重试") {
		t.Errorf("配置问题面板应当保留点击重试入口：\n%s", page)
	}
}

func TestUsagePanelsStayFiveRows(t *testing.T) {
	for _, size := range [][2]int{{120, 30}, {160, 40}} {
		m := testModel(t, true, true)
		pl := grid.Solve(size[0], size[1], m.tree(size[0]))
		if pl == nil {
			t.Fatalf("%dx%d 布局没有解", size[0], size[1])
		}
		for _, p := range pl {
			if p.Panel.ID == PanelOpenCode || p.Panel.ID == PanelCmdCode {
				if p.Rect.H != 5 {
					t.Errorf("%dx%d %s 高 = %d, want 5", size[0], size[1], p.Panel.ID, p.Rect.H)
				}
			}
		}
	}
}

func TestUsagePanelWindowsAndDegradation(t *testing.T) {
	m := testModel(t, false, false)
	p := providerSnapshot{
		id: PanelOpenCode, title: "OpenCode Go 用量",
		windows: []winView{
			{label: "5h", hasData: true, percent: 62, countdown: "3h11m"},
			{label: "Week", hasData: true, percent: 31, countdown: "2d7h"},
			{label: "Month", hasData: true, percent: 18, countdown: "11d3h"},
		},
	}

	full := plainPage(m.usagePanel(p, 48, 5))
	for _, want := range []string{"5h", "Week", "Month", "62%", "31%", "18%", "3h11m", "2d7h", "11d3h"} {
		if !strings.Contains(full, want) {
			t.Errorf("完整形态少了 %q：\n%s", want, full)
		}
	}
	for _, l := range strings.Split(full, "\n") {
		if got := lipgloss.Width(l); got != 48 {
			t.Errorf("面板行宽 %d, want 48（%q）", got, l)
		}
	}
	countdownEnds := make(map[string]int)
	for _, line := range m.usagePanel(p, 48, 5) {
		text := plain(line)
		for _, cd := range []string{"3h11m", "2d7h", "11d3h"} {
			if idx := strings.Index(text, cd); idx >= 0 {
				countdownEnds[cd] = lipgloss.Width(text[:idx+len(cd)])
			}
		}
	}
	if len(countdownEnds) != 3 {
		t.Fatalf("没有找到全部倒计时列：%v", countdownEnds)
	}
	wantEnd := countdownEnds["3h11m"]
	for cd, end := range countdownEnds {
		if end != wantEnd {
			t.Errorf("倒计时 %s 的右边界 = %d, want %d（%v）", cd, end, wantEnd, countdownEnds)
		}
	}

	// 高度不够三行 → 单行摘要，只留百分比最高的那一窗（A9）
	short := plainPage(m.usagePanel(p, 48, 4))
	if strings.Contains(short, "Week") || strings.Contains(short, "Month") {
		t.Errorf("高度不够时应当只留最高的一窗：\n%s", short)
	}
	if !strings.Contains(short, "62%") || !strings.Contains(short, "3h11m") {
		t.Errorf("单行摘要应当是「5h 62%% · 3h11m」：\n%s", short)
	}

	// 窄到放不下计量条时也要保住百分比，不能把数字截一半（PLAN M8.3-11）
	narrow := plainPage(m.usagePanel(p, 22, 5))
	for _, want := range []string{"62%", "31%", "18%"} {
		if !strings.Contains(narrow, want) {
			t.Errorf("宽 22 时少了 %q：\n%s", want, narrow)
		}
	}

	// 某个窗没有数据 → [--]，其余照常
	partial := p
	partial.windows = []winView{
		{label: "5h", countdown: "--"},
		{label: "Week", hasData: true, percent: 31, countdown: "2d7h"},
		{label: "Month", hasData: true, percent: 18, countdown: "11d3h"},
	}
	page := plainPage(m.usagePanel(partial, 48, 5))
	if !strings.Contains(page, "[--]") {
		t.Errorf("无数据的窗应当显示 [--]：\n%s", page)
	}
	if !strings.Contains(page, "31%") {
		t.Errorf("其余窗应当照常显示：\n%s", page)
	}

	// 出错时面板内是短提示，标题栏不放值；提示只该出现一次（其余行留白）
	errPanel := providerSnapshot{
		id: PanelOpenCode, title: "OpenCode Go 用量", notice: "连接失败",
		severity: 2, retryIn: 7,
	}
	errLines := m.usagePanel(errPanel, 48, 5)
	page = plainPage(errLines)
	if !strings.Contains(page, "连接失败") {
		t.Errorf("出错时面板应当显示错误文案：\n%s", page)
	}
	if got := strings.Count(page, "连接失败"); got != 1 {
		t.Errorf("错误文案出现了 %d 次, want 1：\n%s", got, page)
	}
	if !strings.Contains(page, "7s 后重试") || !strings.Contains(page, "点击面板重试") {
		t.Errorf("失败等待态缺少倒计时或点击重试提示：\n%s", page)
	}
	for _, text := range []string{"连接失败", "7s 后重试", "点击面板重试"} {
		for _, line := range errLines {
			visible := plain(line)
			runes := []rune(visible)
			idx := -1
			for i := 0; i+len([]rune(text)) <= len(runes); i++ {
				if string(runes[i:i+len([]rune(text))]) == text {
					idx = i
					break
				}
			}
			if idx < 0 {
				continue
			}
			left := lipgloss.Width(string(runes[:idx])) - 2
			right := lipgloss.Width(visible) - lipgloss.Width(string(runes[:idx])) - lipgloss.Width(text) - 2
			delta := left - right
			if delta < 0 {
				delta = -delta
			}
			if left < 0 || right < 0 || delta > 1 {
				t.Errorf("%q 没有水平居中：left=%d right=%d line=%q", text, left, right, visible)
			}
		}
	}

	retryingPanel := errPanel
	retryingPanel.notice = "正在重试…"
	retryingPanel.retrying = true
	retryingPanel.retryIn = 0
	page = plainPage(m.usagePanel(retryingPanel, 48, 5))
	if !strings.Contains(page, "正在重试…") {
		t.Errorf("点击重试后应当立即显示正在重试：\n%s", page)
	}
}

func TestCPUPanelDegradation(t *testing.T) {
	m := testModel(t, false, false)
	// 高 10：innerH=8 → 图 3 行 ＋ 两列多核 4 行（C0–C3 / C4–C7）＋ 温度/负载 1 行
	tall := plainPage(m.cpuPanel(48, 10))
	for _, want := range []string{"C0 ", "C7 ", "温度", "负载"} {
		if !strings.Contains(tall, want) {
			t.Errorf("高 10 时应当有 %q：\n%s", want, tall)
		}
	}
	// 高 3：innerH=1，只放得下温度/负载那一行
	short := plainPage(m.cpuPanel(48, 3))
	if strings.Contains(short, "C0 ") {
		t.Errorf("高 3 时应当砍掉每核：\n%s", short)
	}
	if !strings.Contains(short, "温度") {
		t.Errorf("高 3 时温度/负载应当保留：\n%s", short)
	}
	// 画不出线框时退成一行「标题 值」，仍凑够高度
	tiny := m.cpuPanel(5, 3)
	if len(tiny) != 3 {
		t.Fatalf("极小面板出了 %d 行, want 3", len(tiny))
	}
	if !strings.Contains(plain(tiny[0]), "CPU") {
		t.Errorf("极小面板第一行应当有标题：%q", plain(tiny[0]))
	}
}

func TestWideCPUHistoryFillsWholeGraphWidth(t *testing.T) {
	m := testModel(t, false, false)
	m.hist.cpu = ring{vals: make([]float64, HistoryLen)}
	m.hist.coreMax = ring{vals: make([]float64, HistoryLen)}
	for i := 0; i < HistoryLen; i++ {
		m.hist.cpu.vals[i] = 100
		m.hist.coreMax.vals[i] = 100
	}

	const width = 180
	innerW, _ := innerSize(width, 16)
	graphW, _, ok := splitColumns(innerW, 46, 20)
	if !ok {
		t.Fatal("测试宽度没有进入 CPU 左图右核布局")
	}
	rows := m.cpuPanel(width, 16)
	if len(rows) < 3 {
		t.Fatalf("CPU 面板只出了 %d 行", len(rows))
	}
	top := plain(rows[1])
	graph := strings.TrimPrefix(top, "│ ")
	leftBlank := 0
	for _, r := range graph {
		if r != ' ' {
			break
		}
		leftBlank++
	}
	if leftBlank > 2 || !strings.Contains(graph, strings.Repeat("⣿", graphW-4)) {
		t.Fatalf("120 点满历史没有铺满 CPU 图宽 %d（左侧空白 %d）：\n%s",
			graphW, leftBlank, plainPage(rows))
	}
}

func TestNarrowCPUKeepsFullWidthGraphAndTwoCoreColumns(t *testing.T) {
	m := testModel(t, false, false)
	page := plainPage(m.cpuPanel(100, 20))
	if strings.Contains(page, "核心") {
		t.Fatalf("窄屏 CPU 不应再进入左图右核心分栏：\n%s", page)
	}
	body := strings.Split(page, "\n")[1:19]
	graphRows := 0
	for graphRows < len(body) && !strings.Contains(body[graphRows], "C0 ") {
		graphRows++
	}
	if graphRows != 13 {
		t.Fatalf("窄屏 CPU 主图应占 13 行，实际 %d 行：\n%s", graphRows, page)
	}
	if !strings.Contains(body[graphRows], "C0 ") || !strings.Contains(body[graphRows], "C4 ") {
		t.Fatalf("每核应一行两列（C0/C4）：\n%s", page)
	}
}

func TestCoreColumnsUseTwoColumnsAtNarrowWidth(t *testing.T) {
	m := testModel(t, false, false)
	lines, _ := m.coreColumnsSized(30, 4, 1)
	if len(lines) != 4 {
		t.Fatalf("8 核按两列应输出 4 行，实际 %d", len(lines))
	}
	if !strings.Contains(plain(lines[0]), "C0 ") || !strings.Contains(plain(lines[0]), "C4 ") {
		t.Fatalf("30 格宽也应一行两核：%q", plain(lines[0]))
	}
}

func TestDiskPanelShowsInodeUsage(t *testing.T) {
	m := testModel(t, false, false)
	page := plainPage(m.diskPanel(46, 14))
	if !strings.Contains(page, "inode") || !strings.Contains(page, "5%") {
		t.Errorf("磁盘面板缺少 inode 占用：\n%s", page)
	}
}

func TestMemoryPanelUsesOneMeterAndHistory(t *testing.T) {
	m := testModel(t, false, false)
	m.sample.Mem.Free = 512 << 20
	lines := m.memPanel(50, 10)
	page := plainPage(lines)
	meters := 0
	for _, line := range strings.Split(page, "\n") {
		if strings.Contains(line, "■") {
			meters++
		}
	}
	if meters != 1 {
		t.Fatalf("内存主面板应只有一个主进度条，实际 %d 行：\n%s", meters, page)
	}
	if !strings.Contains(page, "可用") || !strings.Contains(page, "缓存") || !strings.Contains(page, "空闲") {
		t.Errorf("内存主面板缺少精简分类：\n%s", page)
	}
	for _, line := range strings.Split(page, "\n") {
		if strings.Contains(line, "Swap") {
			if !strings.Contains(line, "1.0G/4.0G") {
				t.Errorf("Swap 应显示已用/总量：%q", line)
			}
			if idx := strings.Index(line, "Swap"); strings.Contains(line[idx:], "%") {
				t.Errorf("Swap 不应再显示百分比：%q", line)
			}
		}
	}
	hasBraille := false
	for _, r := range page {
		if r >= 0x2800 && r <= 0x28FF {
			hasBraille = true
			break
		}
	}
	if !hasBraille {
		t.Errorf("内存主面板没有历史图：\n%s", page)
	}
}

func TestMetricRowsAlignValuesToColumnEdges(t *testing.T) {
	rows := metricRows([]metricCell{
		{label: "可用", value: "1G 10%", style: lipgloss.NewStyle()},
		{label: "缓存", value: "2G 3%", style: lipgloss.NewStyle()},
	}, 40, 2)
	if len(rows) != 1 {
		t.Fatalf("两格明细应排成一行，实际 %d 行", len(rows))
	}
	line := plain(rows[0])
	if got := lipgloss.Width(line); got != 40 {
		t.Fatalf("对齐行宽 = %d, want 40：%q", got, line)
	}
	if got := lipgloss.Width(line[:strings.Index(line, "%")+1]); got != 19 {
		t.Errorf("第一列百分比没有贴到列右边界：%q", line)
	}
	if got := lipgloss.Width(line[:strings.LastIndex(line, "%")+1]); got != 40 {
		t.Errorf("第二列百分比没有贴到行右边界：%q", line)
	}
}

func TestCPUStatsUseTwoEndedColumns(t *testing.T) {
	m := testModel(t, false, false)
	rows := m.cpuStatsRows(48)
	if len(rows) != 1 {
		t.Fatalf("宽 CPU 温度/负载应排成一行，实际 %d 行", len(rows))
	}
	line := plain(rows[0])
	for _, want := range []string{"温度", "41°C", "负载", "0.37 0.29 0.33"} {
		if !strings.Contains(line, want) {
			t.Errorf("CPU 两端对齐行缺少 %q：%q", want, line)
		}
	}
	if !strings.Contains(line, "温度 ─") || !strings.Contains(line, "负载 ─") {
		t.Errorf("温度/负载没有使用两端对齐分隔线：%q", line)
	}
}

func TestCPUCoreAndStatsColumnsAlign(t *testing.T) {
	m := testModel(t, false, false)
	cores, _ := m.coreColumnsSized(48, 4, 1)
	if len(cores) == 0 {
		t.Fatal("没有多核行")
	}
	coreLine := plain(cores[0])
	if got := lipgloss.Width(coreLine); got != 48 {
		t.Fatalf("多核行宽 = %d, want 48：%q", got, coreLine)
	}
	firstPct := strings.Index(coreLine, "%")
	lastPct := strings.LastIndex(coreLine, "%")
	if firstPct < 0 || lastPct < 0 {
		t.Fatalf("多核行缺少百分比：%q", coreLine)
	}
	leftEnd := lipgloss.Width(coreLine[:firstPct+1])
	rightEnd := lipgloss.Width(coreLine[:lastPct+1])

	stats := plain(m.cpuStatsRows(48)[0])
	tempEnd := strings.Index(stats, "41°C") + len("41°C")
	loadEnd := strings.LastIndex(stats, "0.33") + len("0.33")
	if got := lipgloss.Width(stats[:tempEnd]); got != leftEnd {
		t.Errorf("温度值右边界 = %d，多核左列百分比右边界 = %d：%q", got, leftEnd, stats)
	}
	if got := lipgloss.Width(stats[:loadEnd]); got != rightEnd {
		t.Errorf("负载值右边界 = %d，多核右列百分比右边界 = %d：%q", got, rightEnd, stats)
	}
}

func TestDiskPanelUsesOneMeterAndTallerHistory(t *testing.T) {
	m := testModel(t, false, false)
	lines := m.diskPanel(50, 10)
	page := plainPage(lines)
	meters := 0
	for _, line := range strings.Split(page, "\n") {
		if strings.Contains(line, "■") {
			meters++
		}
	}
	if meters != 1 {
		t.Fatalf("磁盘主面板应只保留一个目录进度条，实际 %d 行：\n%s", meters, page)
	}
	if !strings.Contains(page, "/ ") || !strings.Contains(page, "/boot") {
		t.Errorf("磁盘主面板应保留根目录进度条，并把 /boot 收成摘要：\n%s", page)
	}
	graphRows := 0
	rootIndex := -1
	for i, line := range strings.Split(page, "\n") {
		if strings.Contains(line, " / ") && strings.Contains(line, "21G/231G") {
			rootIndex = i
			break
		}
	}
	if rootIndex > 0 {
		graphRows = rootIndex - 1
	}
	if graphRows < 4 {
		t.Fatalf("磁盘面板内高 8 时历史图应至少 4 行，实际 %d：\n%s", graphRows, page)
	}
}

func TestDiskPanelAlwaysKeepsRoot(t *testing.T) {
	m := testModel(t, false, false)
	m.sample.Mount = []sysstat.Mount{
		{Path: "/", HasData: true, Total: 231 << 30, Used: 21 << 30, Avail: 208 << 30, UsePct: 9.2},
		{Path: "/boot", HasData: true, Total: 1 << 30, Used: 181 << 20, Avail: 842 << 20, UsePct: 17.7},
		{Path: "/var/log", HasData: true, Total: 187 << 20, Used: 61 << 20, Avail: 115 << 20, UsePct: 34},
	}
	// 高度只够 3 行（innerH=3）：曲线全砍，挂载点也只能留 3 行里的前几个
	page := plainPage(m.diskPanel(48, 5))
	if !strings.Contains(page, "/") {
		t.Errorf("根分区必须保留：\n%s", page)
	}
	// 高度只剩 3 行（innerH=1）时只留 / 一行
	tight := plainPage(m.diskPanel(48, 3))
	if !strings.Contains(tight, "21G/231G") {
		t.Errorf("最紧时应当只留根分区那行：\n%s", tight)
	}
	if strings.Contains(tight, "/boot") {
		t.Errorf("高度不够时 /boot 应当被砍掉：\n%s", tight)
	}
}

func TestExpandedCPUUsesMultirowCoreGraphs(t *testing.T) {
	m := testModel(t, false, false)
	m.cpuModel = "RK3588"
	lines := m.PanelLines(PanelCPU, 120, 30)
	if len(lines) != 30 {
		t.Fatalf("CPU 放大面板出了 %d 行, want 30", len(lines))
	}
	page := plainPage(lines)
	for _, want := range []string{"CPU RK3588", "核心", "C0 ", "C7 ", "温度", "负载"} {
		if !strings.Contains(page, want) {
			t.Errorf("CPU 放大面板缺少 %q：\n%s", want, page)
		}
	}
	coreLines, _ := m.coreColumnsSized(48, 4, 5)
	if len(coreLines) != 20 {
		t.Fatalf("8 核、每核 5 行图应输出 20 行，实际 %d", len(coreLines))
	}
}

func TestExpandedNetworkShowsWideDetails(t *testing.T) {
	m := testModel(t, false, false)
	lines := m.PanelLines(PanelNet, 120, 30)
	if len(lines) != 30 {
		t.Fatalf("网络放大面板出了 %d 行, want 30", len(lines))
	}
	page := plainPage(lines)
	for _, want := range []string{"接口", "enp1s0", "IPv4", "192.0.2.10", "累计", "错误"} {
		if !strings.Contains(page, want) {
			t.Errorf("网络放大面板缺少 %q：\n%s", want, page)
		}
	}
}

func TestWideLayoutShowsServiceCards(t *testing.T) {
	m := testModel(t, false, false)
	m.dockerLoaded = true
	m.dockerSnap = docker.Snapshot{
		Running: 2, Total: 2, CPUPercent: 25, MemUsage: 1 << 30,
		Containers: []docker.Container{
			{Name: "web", Running: true, HasCPU: true, CPUPercent: 12},
			{Name: "api", Running: true, HasCPU: true, CPUPercent: 13},
		},
	}
	m.caddyLoaded = true
	m.caddySnap = caddy.Snapshot{Reachable: true, Routes: 12, Healthy: 5, Upstreams: make([]caddy.Upstream, 5)}

	lines := m.Lines(WideLayoutWidth, 24)
	if len(lines) != 24 {
		t.Fatalf("宽屏出了 %d 行, want 24", len(lines))
	}
	page := plainPage(lines)
	for _, want := range []string{"CPU", "内存", "磁盘", "Docker", "Caddy", "网络", "2/2", "路由", "12", "5/5"} {
		if !strings.Contains(page, want) {
			t.Errorf("宽屏少了 %q：\n%s", want, page)
		}
	}
	for i, l := range lines {
		if got := lipgloss.Width(l); got != WideLayoutWidth {
			t.Fatalf("宽屏第 %d 行宽 = %d, want %d", i, got, WideLayoutWidth)
		}
	}
}

func TestNarrowLayoutUsesFullServiceCards(t *testing.T) {
	m := testModel(t, false, false)
	m.dockerLoaded = true
	m.dockerSnap = docker.Snapshot{
		Running: 1, Total: 1,
		Containers: []docker.Container{{
			ID: "c1", Name: "web", State: "running", Running: true,
			HasStats: true, HasCPU: true, CPUPercent: 5, MemUsage: 64 << 20,
		}},
	}
	m.caddyLoaded = true
	m.caddySnap = caddy.Snapshot{
		Reachable: true, Domains: []string{"example.com"},
		Upstreams: []caddy.Upstream{{Address: "127.0.0.1:8080"}},
		Healthy:   1, Routes: 1,
	}

	const w, h = WideLayoutWidth - 1, 28
	layoutH := m.LayoutHeight(w, h)
	if layoutH <= h {
		t.Fatalf("窄屏完整布局高度 = %d, want > %d", layoutH, h)
	}
	pl := grid.Solve(w, layoutH, m.tree(w))
	if pl == nil {
		t.Fatalf("%dx%d 窄屏布局没有解", w, layoutH)
	}
	var dockerRect, caddyRect grid.Rect
	var haveDocker, haveCaddy bool
	for _, p := range pl {
		switch p.Panel.ID {
		case PanelDocker:
			dockerRect, haveDocker = p.Rect, true
		case PanelCaddy:
			caddyRect, haveCaddy = p.Rect, true
		}
	}
	if !haveDocker || !haveCaddy {
		t.Fatal("窄屏布局缺少 Docker 或 Caddy 完整卡片")
	}
	if dockerRect.Y != caddyRect.Y || dockerRect.H != caddyRect.H || dockerRect.H < 5 {
		t.Fatalf("服务卡应并排成为完整面板：Docker=%+v Caddy=%+v", dockerRect, caddyRect)
	}
	left, right := dockerRect, caddyRect
	if left.X > right.X {
		left, right = right, left
	}
	if left.X+left.W != right.X {
		t.Fatalf("服务卡应无缝并排：左=%+v 右=%+v", left, right)
	}

	lines := m.Lines(w, h)
	if len(lines) != layoutH {
		t.Fatalf("窄屏出了 %d 行, want %d", len(lines), layoutH)
	}
	if line := plain(lines[dockerRect.Y]); !strings.Contains(line, "╭─ Docker") {
		t.Errorf("Docker 应是完整线框卡片：%q\n%s", line, plainPage(lines))
	}
	if line := plain(lines[caddyRect.Y]); !strings.Contains(line, "╭─ Caddy") {
		t.Errorf("Caddy 应是完整线框卡片：%q\n%s", line, plainPage(lines))
	}
	page := plainPage(lines)
	for _, want := range []string{"容器", "域名", "example.com", "web"} {
		if !strings.Contains(page, want) {
			t.Errorf("窄屏服务卡少了 %q：\n%s", want, page)
		}
	}
}

func TestNarrowServiceCardsSupportHitAndScroll(t *testing.T) {
	m := testModel(t, false, false)
	m.dockerLoaded = true
	for i := 1; i <= 12; i++ {
		m.dockerSnap.Containers = append(m.dockerSnap.Containers, docker.Container{
			ID: fmt.Sprintf("c%d", i), Name: fmt.Sprintf("svc-%02d", i),
			State: "running", Running: true, HasStats: true, HasCPU: true,
			CPUPercent: float64(i), MemUsage: uint64(i) << 20,
		})
	}
	m.dockerSnap.Running = len(m.dockerSnap.Containers)
	m.dockerSnap.Total = len(m.dockerSnap.Containers)

	const w, h = 100, 28
	layoutH := m.LayoutHeight(w, h)
	pl := grid.Solve(w, layoutH, m.tree(w))
	var dockerRect grid.Rect
	var found bool
	for _, p := range pl {
		if p.Panel.ID == PanelDocker {
			dockerRect, found = p.Rect, true
			break
		}
	}
	if !found {
		t.Fatal("窄屏布局缺少 Docker 卡片")
	}
	if dockerRect.H < 5 {
		t.Fatalf("Docker 卡片高 = %d, want 至少 5 行（不能退化成一行）", dockerRect.H)
	}
	if got := m.HitPanel(dockerRect.X+2, dockerRect.Y+2, w, layoutH); got != PanelDocker {
		t.Fatalf("Docker 卡片命中 = %q, want %q", got, PanelDocker)
	}
	m = m.ScrollPanel(PanelDocker, 3, w, layoutH)
	if m.dockerScroll != 3 {
		t.Fatalf("窄屏 Docker 卡内滚动 = %d, want 3", m.dockerScroll)
	}
	if page := plainPage(m.Lines(w, h)); !strings.Contains(page, "svc-03") && !strings.Contains(page, "svc-04") {
		t.Fatalf("Docker 卡内滚动后应显示后续容器：\n%s", page)
	}
}

func TestNarrowPanelsGetFullChartHeight(t *testing.T) {
	m := testModel(t, false, false)
	const w, h = 100, 28
	layoutH := m.LayoutHeight(w, h)
	if layoutH != 52 {
		t.Fatalf("窄屏完整布局高度 = %d, want 52（CPU 20 ＋ 主区 24 ＋ 服务卡 8）", layoutH)
	}
	pl := grid.Solve(w, layoutH, m.tree(w))
	heights := map[string]int{}
	for _, p := range pl {
		heights[p.Panel.ID] = p.Rect.H
	}
	for _, id := range []string{PanelMem, PanelDisk} {
		if heights[id] != 12 {
			t.Errorf("%s 高度 = %d, want 12", id, heights[id])
		}
	}
	if heights[PanelCPU] != 20 {
		t.Errorf("CPU 高度 = %d, want 20", heights[PanelCPU])
	}
	// 内存/磁盘内高 10：主进度条与明细占 4 行，历史图保留 6 行。
	if heights[PanelNet] != 24 {
		t.Errorf("网络高度 = %d, want 24（与内存/磁盘整列等高）", heights[PanelNet])
	}
	for _, id := range []string{PanelDocker, PanelCaddy} {
		if heights[id] != 8 {
			t.Errorf("%s 高度 = %d, want 8", id, heights[id])
		}
	}
}

func TestServicePanelUnavailable(t *testing.T) {
	m := testModel(t, false, false)
	m.dockerLoaded = true
	m.dockerSnap = docker.Snapshot{Err: errors.New("连接 Docker 失败：dial unix /var/run/docker.sock: connect: no such file or directory")}
	m.caddyLoaded = true
	m.caddySnap = caddy.Snapshot{Reachable: false, Err: errors.New("管理 API 不可达")}

	assertCenteredPanelMessages(t, m.dockerPanel(40, 9), "未找到 Docker 连接", "检查 Docker 服务")
	assertCenteredPanelMessages(t, m.caddyPanel(40, 9), "无法连接 Caddy", "检查 systemctl status caddy")
}

func TestServiceEmptyStatesUseConciseCenteredNotice(t *testing.T) {
	m := testModel(t, false, false)
	m.dockerLoaded = true
	m.dockerSnap = docker.Snapshot{}
	assertPanelTextHorizontallyCentered(t, m.dockerPanel(46, 10), "暂无容器")

	m.caddyLoaded = true
	m.caddySnap = caddy.Snapshot{Reachable: true}
	assertPanelTextHorizontallyCentered(t, m.caddyPanel(46, 12), "暂无域名")
}

func TestDockerUnavailableText(t *testing.T) {
	tests := []struct {
		err  error
		want string
	}{
		{errors.New("dial unix /var/run/docker.sock: connect: no such file or directory"), "未找到 Docker 连接"},
		{errors.New("connect: permission denied"), "无权限连接 Docker"},
		{errors.New("connect: connection refused"), "Docker 服务未运行"},
		{errors.New("unexpected failure"), "无法连接 Docker"},
		{nil, "无法连接 Docker"},
	}
	for _, tt := range tests {
		if got := dockerUnavailableText(tt.err); got != tt.want {
			t.Errorf("dockerUnavailableText(%v) = %q, want %q", tt.err, got, tt.want)
		}
	}
}

func TestDockerCaddySummaryDegradation(t *testing.T) {
	m := testModel(t, false, false)
	for _, w := range []int{20, 40, 80, 119} {
		for _, line := range []string{m.dockerSummary(w), m.caddySummary(w)} {
			if got := lipgloss.Width(line); got > w {
				t.Errorf("宽 %d 摘要超宽 %d：%q", w, got, plain(line))
			}
		}
	}
}

func TestDockerSummaryDropsLegacyBusiestLine(t *testing.T) {
	m := testModel(t, false, false)
	m.dockerLoaded = true
	m.dockerSnap = docker.Snapshot{
		Running: 1, Total: 1, CPUPercent: 12, MemUsage: 100,
		Containers: []docker.Container{{Name: "web", Running: true, HasCPU: true, CPUPercent: 12}},
	}
	line := plain(m.dockerSummary(100))
	if strings.Contains(line, "最忙") {
		t.Fatalf("窄屏 Docker 摘要不应保留旧「最忙」信息：%q", line)
	}
	for _, want := range []string{"Docker", "1/1", "CPU", "12%", "内存"} {
		if !strings.Contains(line, want) {
			t.Errorf("窄屏 Docker 摘要缺少 %q：%q", want, line)
		}
	}
}

func TestWideNetworkSpansBottomWhenAINone(t *testing.T) {
	none := testModel(t, false, false)
	pl := grid.Solve(WideLayoutWidth, 28, none.tree(WideLayoutWidth))
	if pl == nil {
		t.Fatal("宽屏布局没有解")
	}
	var netW int
	for _, p := range pl {
		if p.Panel.ID == PanelNet {
			netW = p.Rect.W
		}
	}
	wantNetW := max((WideLayoutWidth-grid.ColGap)*3/5, 76)
	if netW != wantNetW {
		t.Errorf("AI 全关时网络宽 = %d, want %d（占满左侧栏；右侧是服务栏）", netW, wantNetW)
	}
	if netW >= WideLayoutWidth {
		t.Errorf("网络不该盖住右侧服务栏")
	}

	both := testModel(t, true, true)
	pl = grid.Solve(WideLayoutWidth, 28, both.tree(WideLayoutWidth))
	if pl == nil {
		t.Fatal("宽屏布局没有解")
	}
	netW = 0
	seenAI := false
	for _, p := range pl {
		switch p.Panel.ID {
		case PanelNet:
			netW = p.Rect.W
		case PanelOpenCode, PanelCmdCode:
			seenAI = true
		}
	}
	if !seenAI {
		t.Fatal("两个 AI 面板都开着却没有进布局")
	}
	if netW >= WideLayoutWidth {
		t.Errorf("AI 开着时网络仍占满宽 %d", netW)
	}
}

func TestTallDiskPanelShowsIOHistory(t *testing.T) {
	m := testModel(t, false, false)
	lines := m.diskPanel(46, 14)
	if len(lines) != 14 {
		t.Fatalf("高磁盘面板 = %d 行, want 14", len(lines))
	}
	page := plainPage(lines)
	if !strings.Contains(page, "读14K/s") || !strings.Contains(page, "/ ") {
		t.Errorf("磁盘面板缺少标题速率或挂载点：\n%s", page)
	}
	hasBraille := false
	for _, r := range page {
		if r >= 0x2800 && r <= 0x28FF {
			hasBraille = true
			break
		}
	}
	if !hasBraille {
		t.Errorf("高磁盘面板没有画读写历史曲线：\n%s", page)
	}

	small := m.diskPanel(36, 10)
	if len(small) != 10 {
		t.Fatalf("120×30 磁盘面板 = %d 行, want 10", len(small))
	}
	smallPage := plainPage(small)
	if !strings.Contains(smallPage, "/ ") {
		t.Errorf("矮磁盘面板丢了挂载点：\n%s", smallPage)
	}
	hasBraille = false
	for _, r := range smallPage {
		if r >= 0x2800 && r <= 0x28FF {
			hasBraille = true
			break
		}
	}
	if !hasBraille {
		t.Errorf("120×30 磁盘面板没有画读写历史曲线：\n%s", smallPage)
	}
}

func TestTailHistKeepsLatestWindow(t *testing.T) {
	got := tailHist([]float64{1, 2, 3, 4}, 3)
	if len(got) != 3 || got[0] != 2 || got[1] != 3 || got[2] != 4 {
		t.Fatalf("tailHist = %v, want [2 3 4]", got)
	}
	got = tailHist([]float64{1, 2}, 4)
	if len(got) != 4 || got[0] != 0 || got[1] != 0 || got[2] != 1 || got[3] != 2 {
		t.Fatalf("短历史 tailHist = %v, want [0 0 1 2]", got)
	}
}

func TestCPUTitlePutsFrequencyOnTheRight(t *testing.T) {
	m := testModel(t, false, false)
	title := m.cpuTitle("2.2GHz", 80)
	if strings.Contains(title, "2.2GHz") {
		t.Fatalf("标题左侧不该再带频率：%q", title)
	}
	page := plainPage(m.cpuPanel(80, 12))
	if !strings.Contains(strings.Split(page, "\n")[0], "2.2GHz") {
		t.Fatalf("CPU 标题右上角没有频率：\n%s", page)
	}
}

func TestNetIssueText(t *testing.T) {
	n := &sysstat.Net{RxErrors: 2, TxErrors: 1, RxDropped: 3}
	got := netIssueText(n)
	if !strings.Contains(got, "错误 ↓2 ↑1") || !strings.Contains(got, "丢包 ↓3 ↑0") {
		t.Fatalf("netIssueText = %q", got)
	}
	if got := netIssueText(&sysstat.Net{}); got != "" {
		t.Fatalf("没有错误时 = %q, want 空", got)
	}
}

func TestWideNetworkUsesFullWidthStatsRow(t *testing.T) {
	m := testModel(t, false, false)
	for _, size := range [][2]int{{72, 10}, {76, 8}} {
		wide := plainPage(m.netPanel(size[0], size[1]))
		for _, want := range []string{"192.0.2.10", "↑ 上传", "↓ 下载", "50K/s", "51K/s", "35G", "23G"} {
			if !strings.Contains(wide, want) {
				t.Errorf("%dx%d 宽网络面板缺少 %q：\n%s", size[0], size[1], want, wide)
			}
		}
		if strings.Contains(wide, "速率") {
			t.Errorf("%dx%d 宽网络面板不该再嵌套「速率」子框：\n%s", size[0], size[1], wide)
		}
		sameRow := false
		for _, line := range strings.Split(wide, "\n") {
			if strings.Contains(line, "↑ 上传") && strings.Contains(line, "↓ 下载") {
				sameRow = true
				break
			}
		}
		if !sameRow {
			t.Errorf("%dx%d 上传和下载应当排在同一行：\n%s", size[0], size[1], wide)
		}
	}
	narrow := plainPage(m.netPanel(40, 10))
	if !strings.Contains(narrow, "↓ 下载") || !strings.Contains(narrow, "↑ 上传") {
		t.Errorf("窄网络面板应保留上下布局：\n%s", narrow)
	}
	narrowLines := strings.Split(narrow, "\n")
	for _, line := range narrowLines {
		if strings.Contains(line, "↑ 上传") && strings.Contains(line, "↓ 下载") {
			t.Errorf("窄网络面板仍应上下分开，不能挤成一行：\n%s", narrow)
		}
	}
}

func TestDockerHeaderFirstAndTotalsLast(t *testing.T) {
	m := testModel(t, false, false)
	m.dockerLoaded = true
	m.dockerSnap = docker.Snapshot{
		Running: 1, Total: 1, CPUPercent: 5, MemUsage: 100,
		Containers: []docker.Container{{Name: "web", Running: true, HasStats: true, HasCPU: true, CPUPercent: 5, MemUsage: 100}},
	}
	tallLines := strings.Split(plainPage(m.dockerPanel(50, 12)), "\n")
	tall := strings.Join(tallLines, "\n")
	for _, want := range []string{"容器", "CPU", "内存", "状态"} {
		if !strings.Contains(tallLines[1], want) {
			t.Errorf("Docker 卡首行缺少列名 %q：\n%s", want, tall)
		}
	}
	last := tallLines[len(tallLines)-2]
	if !strings.Contains(last, "CPU") || !strings.Contains(last, "5%") ||
		!strings.Contains(last, "内存") || !strings.Contains(last, "100B") {
		t.Errorf("CPU/内存总量不在面板末行：%q", last)
	}
	if strings.Contains(tall, "最忙") || strings.Contains(tall, "点击管理") {
		t.Errorf("Docker 卡不应再显示最忙或管理提示：\n%s", tall)
	}
	shortLines := strings.Split(plainPage(m.dockerPanel(50, 10)), "\n")
	if !strings.Contains(shortLines[1], "状态") {
		t.Errorf("Docker 卡变矮后仍应保留首行列名：\n%s", strings.Join(shortLines, "\n"))
	}
	tinyLines := strings.Split(plainPage(m.dockerPanel(50, 3)), "\n")
	if !strings.Contains(tinyLines[1], "CPU") || strings.Contains(tinyLines[1], "容器") {
		t.Errorf("高度仅剩 1 行内高时应退化为汇总行：%q", tinyLines[1])
	}
}

func TestDockerPanelScrollsContainerList(t *testing.T) {
	m := testModel(t, false, false)
	m.dockerLoaded = true
	containers := make([]docker.Container, 12)
	for i := range containers {
		containers[i] = docker.Container{
			ID: fmt.Sprintf("c%d", i+1), Name: fmt.Sprintf("svc-%02d", i+1),
			State: "running", Running: true, HasStats: true, HasCPU: true,
			CPUPercent: float64(i), MemUsage: uint64(i+1) << 20,
		}
	}
	m.dockerSnap = docker.Snapshot{
		Containers: containers, Running: len(containers), Total: len(containers),
	}

	top := plainPage(m.dockerPanel(50, 10))
	if !strings.Contains(top, "svc-01") || strings.Contains(top, "svc-08") {
		t.Fatalf("Docker 列表顶部视口不对：\n%s", top)
	}
	m.dockerScroll = 5
	scrolled := plainPage(m.dockerPanel(50, 10))
	if strings.Contains(scrolled, "svc-01") || !strings.Contains(scrolled, "svc-06") || strings.Contains(scrolled, "svc-12") {
		t.Fatalf("Docker 列表向下滚动不对：\n%s", scrolled)
	}
	rawMid := strings.Join(m.dockerPanel(50, 10), "\n")
	if first := rawLineContaining(rawMid, "svc-06"); strings.Contains(first, "38;5;40") {
		t.Errorf("Docker 滚到中间后顶部有隐藏内容，首行应保留绿色色相但被压暗：%q", first)
	}
	m.dockerScroll = 100
	end := plainPage(m.dockerPanel(50, 10))
	if !strings.Contains(end, "svc-12") || strings.Contains(end, "最忙") {
		t.Fatalf("Docker 列表末端应显示最后容器且不再显示最忙：\n%s", end)
	}
	endLines := strings.Split(end, "\n")
	if last := endLines[len(endLines)-2]; !strings.Contains(last, "CPU") || !strings.Contains(last, "内存") {
		t.Fatalf("Docker 末行应固定为 CPU/内存汇总：%q", last)
	}
}

func TestDockerShortListKeepsOriginalColors(t *testing.T) {
	m := testModel(t, false, false)
	m.dockerLoaded = true
	for i := 1; i <= 4; i++ {
		m.dockerSnap.Containers = append(m.dockerSnap.Containers, docker.Container{
			ID: fmt.Sprintf("c%d", i), Name: fmt.Sprintf("svc-%02d", i),
			State: "running", Running: true, HasStats: true, HasCPU: true, CPUPercent: float64(i),
		})
	}
	m.dockerSnap.Running = len(m.dockerSnap.Containers)
	m.dockerSnap.Total = len(m.dockerSnap.Containers)

	raw := strings.Join(m.dockerPanel(50, 12), "\n")
	for i := 0; i < 4; i++ {
		line := rawLineContaining(raw, fmt.Sprintf("svc-%02d", i+1))
		if !strings.Contains(line, "38;5;40") {
			t.Errorf("Docker 短列表第 %d 行没有隐藏内容，应保留原始绿色：%q", i, line)
		}
	}
	if strings.Contains(plainPage(m.dockerPanel(50, 12)), "最忙") {
		t.Error("Docker 主卡不应再显示最忙行")
	}
	assertLastPanelRowFlush(t, m.dockerPanel(50, 12), "内存")
}

func TestCaddyPanelScrollsDomainRows(t *testing.T) {
	m := testModel(t, false, false)
	m.caddyLoaded = true
	m.caddySnap = caddy.Snapshot{
		Reachable: true, Routes: 20, Healthy: 10,
		AdminURL: "http://127.0.0.1:2019", ConfigPath: "/tmp/Caddyfile",
	}
	for i := 1; i <= 10; i++ {
		m.caddySnap.Domains = append(m.caddySnap.Domains, fmt.Sprintf("domain-%02d.example", i))
		m.caddySnap.Upstreams = append(m.caddySnap.Upstreams, caddy.Upstream{Address: fmt.Sprintf("app:%d", 3000+i)})
	}

	top := plainPage(m.caddyPanel(50, 8))
	if !strings.Contains(top, "domain-01.example") || strings.Contains(top, "domain-06.example") || strings.Contains(top, "API") {
		t.Fatalf("Caddy 列表顶部视口不对：\n%s", top)
	}
	topLines := strings.Split(top, "\n")
	if !strings.Contains(topLines[1], "域名") || !strings.Contains(topLines[1], "上游") {
		t.Fatalf("Caddy 首行应为域名/上游列名：%q", topLines[1])
	}
	m.caddyScroll = 5
	scrolled := plainPage(m.caddyPanel(50, 8))
	if strings.Contains(scrolled, "domain-01.example") || !strings.Contains(scrolled, "domain-06.example") {
		t.Fatalf("Caddy 列表向下滚动不对：\n%s", scrolled)
	}
	rawMid := strings.Join(m.caddyPanel(50, 8), "\n")
	if first := rawLineContaining(rawMid, "domain-06.example"); strings.Contains(first, "38;5;40") {
		t.Errorf("Caddy 滚到中间后顶部有隐藏内容，首行应保留绿色色相但被压暗：%q", first)
	}
	m.caddyScroll = 100
	end := plainPage(m.caddyPanel(50, 8))
	if !strings.Contains(end, "domain-10.example") || strings.Contains(end, "文件") || strings.Contains(end, "/tmp/Caddyfile") {
		t.Fatalf("Caddy 列表末端应显示最后域名且不再显示文件行：\n%s", end)
	}
	endLines := strings.Split(end, "\n")
	if last := endLines[len(endLines)-2]; !strings.Contains(last, "路由") || !strings.Contains(last, "请求") {
		t.Fatalf("Caddy 末行应固定为计数汇总：%q", last)
	}
	if strings.Contains(end, "API") || strings.Contains(end, "http://127.0.0.1:2019") {
		t.Fatalf("Caddy 主卡不应显示 API 行：\n%s", end)
	}
}

func TestCaddyHeadersAlignWithColumns(t *testing.T) {
	m := testModel(t, false, false)
	m.caddyLoaded = true
	m.caddySnap = caddy.Snapshot{
		Reachable: true,
		Domains:   []string{"a.example", "b.example"},
		Upstreams: []caddy.Upstream{{Address: "app:3000"}, {Address: "app:3001"}},
	}
	lines := strings.Split(plainPage(m.caddyPanel(50, 8)), "\n")
	if len(lines) < 4 {
		t.Fatalf("Caddy 面板高度不足：\n%s", strings.Join(lines, "\n"))
	}
	header := lines[1]
	row := ""
	for _, line := range lines[2:] {
		if strings.Contains(line, "a.example") {
			row = line
			break
		}
	}
	if row == "" {
		t.Fatalf("Caddy 面板找不到第一条域名：\n%s", strings.Join(lines, "\n"))
	}
	columnPos := func(line, needle string) int {
		i := strings.Index(line, needle)
		if i < 0 {
			return -1
		}
		return lipgloss.Width(line[:i])
	}
	for _, tt := range []struct {
		name, header, row string
	}{
		{"域名", "域名", "a.example"},
		{"上游", "上游", ":3000"},
	} {
		headerPos := columnPos(header, tt.header)
		rowPos := columnPos(row, tt.row)
		if headerPos < 0 || rowPos < 0 || headerPos != rowPos {
			t.Errorf("Caddy 列头 %q 起点 %d，内容 %q 起点 %d，应一致：\n%s",
				tt.header, headerPos, tt.row, rowPos, strings.Join(lines, "\n"))
		}
	}
}

func TestCaddyShortListKeepsOriginalColors(t *testing.T) {
	m := testModel(t, false, false)
	m.caddyLoaded = true
	m.caddySnap = caddy.Snapshot{
		Reachable: true, AdminURL: "http://127.0.0.1:2019", ConfigPath: "/tmp/Caddyfile",
	}
	for i := 1; i <= 4; i++ {
		m.caddySnap.Domains = append(m.caddySnap.Domains, fmt.Sprintf("domain-%02d.example", i))
		m.caddySnap.Upstreams = append(m.caddySnap.Upstreams, caddy.Upstream{Address: fmt.Sprintf("app:%d", 3000+i)})
	}

	raw := strings.Join(m.caddyPanel(50, 12), "\n")
	page := plainPage(m.caddyPanel(50, 12))
	if strings.Contains(page, "API") || strings.Contains(page, "http://127.0.0.1:2019") {
		t.Errorf("Caddy 主卡不应显示 API 行：\n%s", page)
	}
	if strings.Contains(page, "文件") || strings.Contains(page, "/tmp/Caddyfile") {
		t.Errorf("Caddy 主卡不再显示配置文件行：\n%s", page)
	}
	for _, want := range []string{"域名", "上游", "路由", "请求"} {
		if !strings.Contains(page, want) {
			t.Errorf("Caddy 主卡缺少列名或末行计数 %q：\n%s", want, page)
		}
	}
	for i := 0; i < 4; i++ {
		needle := fmt.Sprintf("domain-%02d.example", i+1)
		line := rawLineContaining(raw, needle)
		if !strings.Contains(line, "38;5;40") {
			t.Errorf("Caddy 短列表第 %d 行没有隐藏内容，应保留原始绿色：%q", i, line)
		}
	}
	assertLastPanelRowFlush(t, m.caddyPanel(50, 12), "请求")
}

func assertLastPanelRowFlush(t *testing.T, lines []string, needle string) {
	t.Helper()
	if len(lines) < 3 {
		t.Fatalf("面板高度不足：%d", len(lines))
	}
	if last := plain(lines[len(lines)-2]); !strings.Contains(last, needle) {
		t.Fatalf("面板最后一行正文应包含 %q：\n%s", needle, plainPage(lines))
	}
	if bottom := strings.TrimSpace(plain(lines[len(lines)-1])); !strings.HasPrefix(bottom, "╰") || !strings.HasSuffix(bottom, "╯") {
		t.Fatalf("面板正文最后一行没有贴着底边：%q", bottom)
	}
}

func rawLineContaining(page, needle string) string {
	for _, line := range strings.Split(page, "\n") {
		if strings.Contains(plain(line), needle) {
			return line
		}
	}
	return ""
}

func TestScrollPanelClampsAndMoves(t *testing.T) {
	m := testModel(t, false, false)
	m.dockerLoaded = true
	m.dockerSnap = docker.Snapshot{Running: 12, Total: 12}
	for i := 1; i <= 12; i++ {
		m.dockerSnap.Containers = append(m.dockerSnap.Containers, docker.Container{
			ID: fmt.Sprintf("c%d", i), Name: fmt.Sprintf("svc-%02d", i), Running: true,
			HasCPU: true, CPUPercent: float64(i), HasStats: true, MemUsage: uint64(i),
		})
	}
	m.caddyLoaded = true
	m.caddySnap = caddy.Snapshot{Reachable: true}
	for i := 1; i <= 12; i++ {
		m.caddySnap.Domains = append(m.caddySnap.Domains, fmt.Sprintf("d%d.example", i))
	}

	m = m.ScrollPanel(PanelDocker, 3, WideLayoutWidth, 30)
	if m.dockerScroll != 3 {
		t.Fatalf("Docker scroll = %d, want 3", m.dockerScroll)
	}
	m = m.ScrollPanel(PanelDocker, 1000, WideLayoutWidth, 30)
	if m.dockerScroll <= 3 {
		t.Fatalf("Docker scroll 没有向下 clamp：%d", m.dockerScroll)
	}
	m = m.ScrollPanel(PanelDocker, -1, WideLayoutWidth, 30)
	if m.dockerScroll <= 0 {
		t.Fatalf("Docker 上滚后仍为 0")
	}

	m = m.ScrollPanel(PanelCaddy, 2, WideLayoutWidth, 30)
	if m.caddyScroll != 2 {
		t.Fatalf("Caddy scroll = %d, want 2", m.caddyScroll)
	}
	m = m.ScrollPanel(PanelCaddy, 1000, WideLayoutWidth, 30)
	if m.caddyScroll <= 2 {
		t.Fatalf("Caddy scroll 没有向下 clamp：%d", m.caddyScroll)
	}
}

func TestCaddyPanelShowsDomainsAndDockerRuns(t *testing.T) {
	m := testModel(t, false, false)
	m.dockerLoaded = true
	m.dockerSnap = docker.Snapshot{
		Running: 1, Total: 1, CPUPercent: 5, MemUsage: 100,
		Containers: []docker.Container{{Name: "web", Running: true, HasStats: true, HasCPU: true, CPUPercent: 5, MemUsage: 100}},
	}
	m.caddyLoaded = true
	m.caddySnap = caddy.Snapshot{
		Reachable: true, Routes: 2, Healthy: 1, Upstreams: []caddy.Upstream{{Address: "app:3000", Fails: 0}, {Address: "app:3001", Fails: 1}},
		Domains: []string{"a.example", "b.example"}, ConfigPath: "/tmp/Caddyfile",
	}
	page := plainPage(m.Lines(WideLayoutWidth, 30))
	for _, want := range []string{"web", "a.example", "b.example", ":3000", ":3001"} {
		if !strings.Contains(page, want) {
			t.Errorf("缺少 %q：\n%s", want, page)
		}
	}
	if strings.Contains(page, "点击管理") {
		t.Errorf("Caddy 卡不该再显示管理提示：\n%s", page)
	}
	for _, line := range strings.Split(page, "\n") {
		if strings.Contains(line, "web") && strings.Contains(line, "UP") {
			if !strings.HasSuffix(strings.TrimRight(line, " "), "│") {
				continue
			}
			body := strings.TrimSuffix(strings.TrimRight(line, " "), "│")
			if !strings.HasSuffix(strings.TrimRight(body, " "), "UP") {
				t.Errorf("Docker 状态没有贴在最右侧：%q", line)
			}
		}
	}
}
