// Package app 是 with-linux 的 TUI 框架：标题栏（第 0 行）＋ 系统状态网格（其余行）。
// 主页面始终是系统状态页；设置、Docker、Caddy 以弹窗覆盖在灰化背景上。
// 布局、键位与鼠标行为见 AGENTS.md「界面布局」。
//
// 注意：框架与工具的组合方式只是内部实现，不是对外扩展约定
// （章程：扩展"机制不定、余地要留"——加工具时再定机制）。
package app

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/mattn/go-runewidth"

	"github.com/Lifeni/with-linux/internal/chart"
	"github.com/Lifeni/with-linux/internal/config"
	"github.com/Lifeni/with-linux/internal/docker"
	"github.com/Lifeni/with-linux/internal/meta"
	"github.com/Lifeni/with-linux/internal/monitor"
	"github.com/Lifeni/with-linux/internal/overlay"
	"github.com/Lifeni/with-linux/internal/settings"
	"github.com/Lifeni/with-linux/internal/theme"
)

const title = "With Linux"

// 弹窗。框架不约定接口/注册机制（章程），就按类型显式分发。
type modalKind int

const (
	modalNone modalKind = iota
	modalSettings
	modalDocker
	modalCaddy
	modalHelp
)

type dockerModalMode int

const (
	dockerList dockerModalMode = iota
	dockerLogs
)

type caddyModalMode int

const (
	caddyStatus caddyModalMode = iota
	caddyConfig
)

type dockerSortKey int

const (
	dockerSortState dockerSortKey = iota
	dockerSortName
	dockerSortCPU
	dockerSortMem
)

// Model 是 TUI 框架的状态。
type Model struct {
	modal       modalKind
	modalScroll int
	width       int
	height      int
	scroll      int
	hostname    string
	dark        bool

	monitor  monitor.Model
	settings settings.Model

	// Docker 弹窗内部状态。
	dockerMode        dockerModalMode
	dockerSel         int
	dockerFilter      string
	dockerFilterDraft string
	dockerFiltering   bool
	dockerSort        dockerSortKey
	dockerSortDesc    bool

	dockerLogScroll      int // -1 表示跟随末尾
	dockerLogFilter      string
	dockerLogFilterDraft string
	dockerLogFiltering   bool

	// Caddy 弹窗内部状态。
	caddyMode         caddyModalMode
	caddyConfigScroll int
	caddySearching    bool
	caddySearchDraft  string
	caddySearch       string
	caddySearchHit    int

	dividerDrag     monitor.DragHandle
	dragging        bool
	dividerDirty    bool
	focusPanel      string          // 非空时整屏放大该面板（bottom 式 expand）
	contentOverride func() []string // 仅供测试注入多行内容
}

var ansiTextRE = regexp.MustCompile("\x1b\\[[0-9;]*m")

func stripANSI(s string) string { return ansiTextRE.ReplaceAllString(s, "") }

var (
	styleTitle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("36"))
	styleBtn   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("230")).Background(lipgloss.Color("68"))
	styleHost  = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	styleTemp  = lipgloss.NewStyle().Foreground(lipgloss.Color("179"))
	styleClock = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("252"))
	styleInfo  = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
	styleWarn  = lipgloss.NewStyle().Foreground(lipgloss.Color("179"))
	styleErr   = lipgloss.NewStyle().Foreground(lipgloss.Color("174"))
	styleOK    = lipgloss.NewStyle().Foreground(lipgloss.Color("40"))
	styleSel   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("230")).Background(lipgloss.Color("68"))
)

// applyTheme 重建本包与各渲染包的样式。调用前先切换共享色板。
func applyTheme(dark bool) {
	theme.SetDark(dark)
	chart.SetDark(dark)
	monitor.SetDark(dark)
	settings.SetDark(dark)
	p := theme.Current()
	styleTitle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(p.Title))
	styleBtn = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(p.ButtonFg)).Background(lipgloss.Color(p.ButtonBg))
	styleHost = lipgloss.NewStyle().Foreground(lipgloss.Color(p.Host))
	styleTemp = lipgloss.NewStyle().Foreground(lipgloss.Color(p.Amber))
	styleClock = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(p.Value))
	styleInfo = lipgloss.NewStyle().Foreground(lipgloss.Color(p.Dim))
	styleWarn = lipgloss.NewStyle().Foreground(lipgloss.Color(p.Amber))
	styleErr = lipgloss.NewStyle().Foreground(lipgloss.Color(p.Red))
	styleOK = lipgloss.NewStyle().Foreground(lipgloss.Color(p.Green))
	styleSel = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(p.ButtonFg)).Background(lipgloss.Color(p.ButtonBg))
	styleAction = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(p.ButtonFg)).Background(lipgloss.Color(p.ButtonBg))
}

// New 返回框架模型。两个用量面板的可见性由设置弹窗的开关 ＋ key 决定（A7）。
func New(info meta.Info) Model { return NewWithServices(info, monitor.Services{}) }

// NewWithServices 允许测试注入 Docker/Caddy 数据源。
func NewWithServices(info meta.Info, svc monitor.Services) Model {
	s := settings.New(info)
	panels := s.Panels()
	hostname, err := os.Hostname()
	if err != nil || hostname == "" {
		hostname = "localhost" // 取不到主机名不该让标题栏缺一块
	}
	m := Model{
		modal: modalNone,
		dark:  true,
		// 尺寸未知时**不要**假装 80×24：先画一帧错误尺寸的界面，等真实 WindowSizeMsg
		// 到达后 Bubble Tea 只补差异格子，终端上会残留旧布局的边框（pty 冒烟时实测到过）。
		hostname: hostname,
		settings: s,
		monitor:  monitor.NewWithServices(panels.OpenCode, panels.CommandCode, svc),
	}
	m.monitor = m.monitor.SetPanelVisibility(monitorVisibility(panels))
	m.monitor = m.monitor.SetLayoutShares(s.LayoutShares())
	return m
}

func monitorVisibility(p settings.Panels) monitor.Visibility {
	return monitor.Visibility{
		CPU:         p.CPU,
		Memory:      p.Memory,
		Network:     p.Network,
		Disk:        p.Disk,
		Docker:      p.Docker,
		Caddy:       p.Caddy,
		OpenCode:    p.OpenCode,
		CommandCode: p.CommandCode,
	}
}

// Init 启动采样/轮询，并查询终端背景色以选择明暗主题。
func (m Model) Init() tea.Cmd {
	return tea.Batch(m.monitor.Init(), tea.RequestBackgroundColor)
}

// viewHeight 是中间内容区的行数（总高减去标题行；底部状态栏已移除）。
func (m Model) viewHeight() int {
	return max(m.height-1, 1)
}

// contentLines 是底层系统状态页的逐行内容；弹窗只覆盖，不替换底层。
func (m Model) contentLines() []string {
	if m.contentOverride != nil {
		return m.contentOverride()
	}
	if m.focusPanel != "" {
		return m.monitor.PanelLines(m.focusPanel, m.width, m.viewHeight())
	}
	return m.monitor.Lines(m.width, m.viewHeight())
}

// contentLayoutHeight 是底层系统状态页的完整排版高度；窄屏可能高于视口并由页面滚动。
func (m Model) contentLayoutHeight() int {
	if m.contentOverride != nil {
		return max(len(m.contentOverride()), m.viewHeight())
	}
	if m.focusPanel != "" {
		return m.viewHeight()
	}
	return m.monitor.LayoutHeight(m.width, m.viewHeight())
}

// contentOffset 是内容在一屏里的起始行：内容不足一屏时垂直居中，超出一屏时从 0 起滚动。
func (m Model) contentOffset() int {
	n := len(m.contentLines())
	vh := m.viewHeight()
	if n >= vh {
		return 0
	}
	return (vh - n) / 2
}

// contentStart 是内容区第 0 行对应的内容行号（可能为负：内容不足一屏时上方补空行）。
// 渲染与鼠标命中都用它，保证两边一致。
func (m Model) contentStart() int { return m.scroll - m.contentOffset() }

// maxScroll 是底层系统状态页内容的最大滚动偏移。
func (m Model) maxScroll() int {
	return max(len(m.contentLines())-m.viewHeight(), 0)
}

func (m Model) modalMaxWidth() int {
	w := m.width
	if w > 4 {
		w -= 4
	}
	return max(w, 1)
}

func (m Model) modalMaxHeight() int {
	h := m.height
	if h > 2 {
		h -= 2
	}
	return max(h, 1)
}

func (m Model) settingsModalWidth() int {
	return min(m.modalMaxWidth(), 72)
}

// modalContent 是完整弹窗内容（不含遮罩）。目前只有设置弹窗；
// Docker/Caddy 在后续步骤接入同一套居中覆盖。
func (m Model) modalContent() []string {
	switch m.modal {
	case modalSettings:
		width := m.settingsModalWidth()
		w := max(width-10, 1)
		var footer []string
		if text, sev := m.settings.StatusText(); text != "" {
			st := styleInfo
			switch sev {
			case 2:
				st = styleErr
			case 1:
				st = styleWarn
			}
			footer = append(footer, chart.ClampTo(st.Render(text), w))
		}
		footer = append(footer, chart.Dim.Render(strings.Repeat("─", w)))
		if m.settings.Editing() {
			footer = append(footer, buttonLine(w, []string{"[保存]"}, []string{"[取消]"}))
		} else {
			footer = append(footer, buttonLine(w, nil, []string{"[关闭]"}))
		}
		return m.settings.ModalLines(width, footer...)
	case modalDocker:
		return m.dockerModalLines()
	case modalCaddy:
		return m.caddyModalLines()
	case modalHelp:
		return m.helpModalLines()
	default:
		return nil
	}
}

func (m Model) helpModalLines() []string {
	width := min(m.modalMaxWidth(), 70)
	innerW := max(width-4, 1)
	line := func(s string) string { return chart.ClampTo(s, innerW) }
	body := []string{
		chart.Title.Render("主页面"),
		line("鼠标：点标题放大；拖共享边框调宽高；点 Docker/Caddy 卡打开弹窗"),
		line("键盘：q/Ctrl+C 退出 · Esc 关弹窗 · s/d/c 开弹窗 · r 刷新 · ? 帮助"),
		line("方向 / PgUp / PgDn / Home / End 滚动；放大态 Esc 返回布局"),
		"",
		chart.Title.Render("Docker"),
		line("[过滤] 名称子串；[名称]/[CPU]/[内存]/[状态] 排序，重复点切换升降序"),
		line("列表与日志显示可见范围；日志过滤后点 [应用]"),
		"",
		chart.Title.Render("Caddy"),
		line("只读；[搜索] 后 [应用]，[上一个]/[下一个] 循环跳转并高亮"),
		"",
		chart.Dim.Render(line("自动主题；隐藏面板暂停轮询，打开弹窗立即刷新")),
		"",
		chart.Dim.Render(strings.Repeat("─", innerW)),
		buttonLine(innerW, nil, []string{"[关闭]"}),
	}
	return m.modalFrame("帮助", "? 打开", body, width)
}

func (m Model) maxModalScroll() int {
	if m.modal == modalNone {
		return 0
	}
	return max(len(m.modalContent())-m.modalMaxHeight(), 0)
}

// modalWindow 是当前滚动位置下交给 overlay 的可见部分。
func (m Model) modalWindow() []string {
	content := m.modalContent()
	if len(content) == 0 {
		return nil
	}
	maxH := m.modalMaxHeight()
	if len(content) <= maxH {
		return content
	}
	start := clamp(m.modalScroll, 0, len(content)-maxH)
	return content[start : start+maxH]
}

// modalRect 与 overlay.Compose 使用同一份尺寸计算，保证鼠标命中和渲染一致。
func (m Model) modalRect() overlay.Rect {
	return overlay.Bounds(m.modalWindow(), m.width, m.height)
}

var styleAction = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("230")).Background(lipgloss.Color("68"))

// buttonLine 渲染“左侧操作组 + 右侧关闭/返回组”的按钮行。
func buttonLine(width int, left, right []string) string {
	render := func(labels []string) (string, int) {
		parts := make([]string, 0, len(labels))
		total := 0
		for _, label := range labels {
			part := styleAction.Render(label)
			parts = append(parts, part)
			total += lipgloss.Width(part)
		}
		if len(parts) == 0 {
			return "", 0
		}
		return strings.Join(parts, "  "), total + 2*len(parts) - 2
	}
	leftText, leftW := render(left)
	rightText, rightW := render(right)
	if leftText == "" && rightText == "" {
		return strings.Repeat(" ", max(width, 0))
	}
	if rightText == "" {
		return chart.PadTo(leftText, width)
	}
	if leftText == "" {
		return strings.Repeat(" ", max(width-rightW, 0)) + rightText
	}
	gap := width - leftW - rightW
	if gap < 2 {
		return chart.ClampTo(leftText+"  "+rightText, width)
	}
	return leftText + strings.Repeat(" ", gap) + rightText
}

// alignedField 把弹窗里的标签贴左、值贴右，长值优先截断值本身。
func alignedField(label, value string, width int, style lipgloss.Style) string {
	if width <= 0 {
		return ""
	}
	labelW := lipgloss.Width(label)
	if lipgloss.Width(value)+labelW+1 > width {
		value = runewidth.Truncate(value, max(width-labelW-1, 1), "…")
	}
	left := style.Render(label)
	right := style.Render(value)
	gap := width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		return chart.ClampTo(left+" "+right, width)
	}
	if gap < 4 {
		return left + strings.Repeat(" ", gap) + right
	}
	return left + " " + chart.Dim.Render(strings.Repeat("─", gap-2)) + " " + right
}

type alignedCell struct {
	label string
	value string
}

// alignedCells 把若干「标签左、值右」的小格排成一行，格宽均分、余数从左到右分配。
func alignedCells(cells []alignedCell, width int, style lipgloss.Style) string {
	if len(cells) == 0 || width <= 0 {
		return ""
	}
	gap := 2
	avail := max(width-gap*(len(cells)-1), len(cells))
	base, rem := avail/len(cells), avail%len(cells)
	parts := make([]string, 0, len(cells))
	for i, cell := range cells {
		cellW := base
		if i < rem {
			cellW++
		}
		parts = append(parts, alignedField(cell.label, cell.value, cellW, style))
	}
	return chart.ClampTo(strings.Join(parts, "  "), width)
}

// buttonHit 判断点击是否落在某行的 label 上（x 是相对弹窗左边缘的列）。
func buttonHit(line string, x int, label string) bool {
	plain := stripANSI(line)
	i := strings.Index(plain, label)
	if i < 0 {
		return false
	}
	start := runewidth.StringWidth(plain[:i])
	end := start + runewidth.StringWidth(label)
	return x >= start && x < end
}

// tailHit 判断点击是否落在 marker 之后的内容区（用于可点击的值/路径行）。
func tailHit(line string, x int, marker string) bool {
	plain := stripANSI(line)
	i := strings.Index(plain, marker)
	if i < 0 {
		return false
	}
	start := runewidth.StringWidth(plain[:i])
	return x >= start && x < runewidth.StringWidth(plain)
}

func padCell(s string, width int) string {
	if width <= 0 {
		return ""
	}
	s = runewidth.Truncate(s, width, "…")
	if gap := width - runewidth.StringWidth(s); gap > 0 {
		return s + strings.Repeat(" ", gap)
	}
	return s
}

// padRight 把单元格内容贴右，供 Docker 列表的数值列与列头共用。
func padRight(s string, width int) string {
	if width <= 0 {
		return ""
	}
	s = runewidth.Truncate(s, width, "…")
	if gap := width - runewidth.StringWidth(s); gap > 0 {
		return strings.Repeat(" ", gap) + s
	}
	return s
}

func (m Model) modalFrame(title, value string, body []string, preferredW int) []string {
	w := min(m.modalMaxWidth(), preferredW)
	limit := max(m.modalMaxHeight()-2, 1)
	if len(body) > limit {
		body = body[:limit]
	}
	h := min(len(body)+2, m.modalMaxHeight())
	if w < 6 || h < 2 {
		return []string{chart.ClampTo(styleTitle.Render(title)+" "+value, m.modalMaxWidth())}
	}
	return chart.Frame(title, value, body, w, h)
}

func (m Model) dockerModalWidth() int { return min(m.modalMaxWidth(), 78) }

func (m Model) dockerModalValue() string {
	s := m.monitor.DockerSnapshot()
	if !m.monitor.DockerLoaded() {
		return "查询中…"
	}
	if s.Err != nil {
		return "不可达"
	}
	return fmt.Sprintf("%d/%d", s.Running, s.Total)
}

func (m Model) dockerModalLines() []string {
	limit := max(m.modalMaxHeight()-2, 1)
	return m.modalFrame("Docker 管理", m.dockerModalValue(), m.dockerBody(limit), 78)
}

func (m Model) dockerBody(limit int) []string {
	if m.dockerMode == dockerLogs {
		return m.dockerLogsBody(limit)
	}
	return m.dockerListBody(limit)
}

func (m Model) dockerListBody(limit int) []string {
	s := m.monitor.DockerSnapshot()
	body := make([]string, 0, limit)
	if !m.monitor.DockerLoaded() {
		w := m.dockerModalWidth() - 4
		body = append(body, chart.Dim.Render("首次查询中…"), "", chart.Dim.Render(strings.Repeat("─", w)),
			buttonLine(w, []string{"[刷新]"}, []string{"[关闭]"}))
		return body
	}
	if s.Err != nil {
		w := m.dockerModalWidth() - 4
		body = append(body, chart.Red.Render("Docker 不可达"), chart.Dim.Render(shortErrorText(s.Err)), "",
			chart.Dim.Render(strings.Repeat("─", w)), buttonLine(w, []string{"[刷新]"}, []string{"[关闭]"}))
		return body
	}
	summary := alignedCells([]alignedCell{
		{label: "容器", value: fmt.Sprintf("%d 个 · %d 运行", s.Total, s.Running)},
		{label: "CPU", value: chart.Pct(s.CPUPercent)},
		{label: "内存", value: chart.Bytes(float64(s.MemUsage))},
	}, m.dockerModalWidth()-4, chart.Dim)
	body = append(body, summary)
	innerW := m.dockerModalWidth() - 4
	containers := m.dockerContainers()
	nameW := max(innerW-27, 8)
	header := "    " + padCell("容器", nameW) + " " + padRight("CPU", 5) + " " +
		padRight("内存", 8) + " " + padRight("状态", 7)
	if m.dockerFiltering {
		draft := "过滤：" + m.dockerFilterDraft + "█"
		body = append(body, chart.Dim.Render(chart.ClampTo(draft, innerW)),
			chart.Dim.Render(chart.ClampTo(header, innerW)))
		rows := max(limit-5, 1)
		if len(containers) == 0 {
			body = append(body, chart.Dim.Render("暂无匹配容器"))
		} else {
			for i := 0; i < len(containers) && i < rows; i++ {
				body = append(body, m.dockerRow(containers[i], i == 0, innerW, nameW))
			}
		}
		body = append(body, chart.Dim.Render(strings.Repeat("─", innerW)),
			buttonLine(innerW, []string{"[应用]"}, []string{"[取消]"}))
		if len(body) > limit {
			body = body[:limit]
		}
		return body
	}

	if len(containers) == 0 {
		controls, _ := m.dockerListControls(innerW, 0, 0, 0)
		body = append(body, controls, chart.Dim.Render(chart.ClampTo(header, innerW)))
		if s.Total == 0 {
			body = append(body, chart.Dim.Render("没有容器"))
		} else {
			body = append(body, chart.Dim.Render("暂无匹配容器"))
		}
		body = append(body, "", chart.Dim.Render(strings.Repeat("─", innerW)),
			buttonLine(innerW, []string{"[刷新]"}, []string{"[关闭]"}))
		if len(body) > limit {
			body = body[:limit]
		}
		return body
	}

	sel := clamp(m.dockerSel, 0, len(containers)-1)
	feedback := ""
	if text, style := m.dockerActionFeedback(); text != "" {
		feedback = style.Render(chart.ClampTo(text, innerW))
	}
	detail := m.dockerDetailLines(containers[sel], innerW)
	fixed := 3 /*summary+controls+header*/ + 1 /*blank*/ + len(detail) + 2 /*separator+footer*/
	if feedback != "" {
		fixed++
	}
	rows := limit - fixed
	if rows < 1 {
		rows = 1
	}
	start := clamp(sel-rows/2, 0, max(len(containers)-rows, 0))
	end := min(start+rows, len(containers))
	controls, _ := m.dockerListControls(innerW, start, end-start, len(containers))
	body = append(body, controls, chart.Dim.Render(chart.ClampTo(header, innerW)))
	for i := start; i < end; i++ {
		body = append(body, m.dockerRow(containers[i], i == sel, innerW, nameW))
	}
	body = append(body, "")
	body = append(body, detail...)
	if feedback != "" {
		body = append(body, feedback)
	}
	action := "停止"
	if c, ok := m.dockerSelected(); ok && !c.Running {
		action = "启动"
	}
	body = append(body, chart.Dim.Render(strings.Repeat("─", innerW)), buttonLine(innerW,
		[]string{"[" + action + "]", "[重启]", "[日志]"},
		[]string{"[刷新]", "[关闭]"},
	))
	if len(body) > limit {
		body = body[:limit]
	}
	return body
}

func (m Model) dockerRow(c docker.Container, selected bool, innerW, nameW int) string {
	marker := "  "
	if selected {
		marker = styleSel.Render("▸ ")
	}
	stateDot, stateStyle := dockerState(c)
	cpu := "[--]"
	if c.HasCPU {
		cpu = chart.Pct(c.CPUPercent)
	}
	mem := "[--]"
	if c.HasStats {
		mem = chart.Bytes(float64(c.MemUsage))
	}
	line := marker + stateStyle.Render(stateDot) + " " +
		chart.PadTo(chart.FadeText(c.Name, nameW), nameW) + " " +
		padRight(cpu, 5) + " " + chart.Dim.Render(padRight(mem, 8)) + " " +
		stateStyle.Render(padRight(c.ShortState(), 7))
	return chart.ClampTo(line, innerW)
}

// dockerListControls 渲染过滤/排序按钮与当前可见范围；按钮标签保持稳定，便于鼠标命中。
func (m Model) dockerListControls(innerW, start, visible, total int) (string, int) {
	left := styleAction.Render("[过滤]") + "  排序 " +
		strings.Join([]string{
			m.dockerSortButton(dockerSortName),
			m.dockerSortButton(dockerSortCPU),
			m.dockerSortButton(dockerSortMem),
			m.dockerSortButton(dockerSortState),
		}, " ")
	rangeText := chart.ScrollRange(start, visible, total)
	if m.dockerFilter != "" {
		rangeText = "过滤 " + m.dockerFilter + " · " + rangeText
	}
	if total > 0 && m.monitor.DockerSnapshot().Total > total {
		rangeText += fmt.Sprintf(" · 总 %d", m.monitor.DockerSnapshot().Total)
	}
	maxRight := max(innerW-lipgloss.Width(left)-1, 1)
	right := runewidth.Truncate(rangeText, maxRight, "…")
	right = chart.Dim.Render(right)
	gap := max(innerW-lipgloss.Width(left)-lipgloss.Width(right), 1)
	return chart.ClampTo(left+strings.Repeat(" ", gap)+right, innerW), lipgloss.Width(left)
}

func (m Model) dockerSortButton(key dockerSortKey) string {
	label := "名称"
	switch key {
	case dockerSortCPU:
		label = "CPU"
	case dockerSortMem:
		label = "内存"
	case dockerSortState:
		label = "状态"
	}
	arrow := ""
	if m.dockerSort == key {
		if m.dockerSortDesc {
			arrow = "↓"
		} else {
			arrow = "↑"
		}
	}
	return styleAction.Render("[" + label + arrow + "]")
}

func dockerState(c docker.Container) (dot string, style lipgloss.Style) {
	switch strings.ToLower(c.State) {
	case "running":
		if strings.Contains(strings.ToLower(c.Status), "unhealthy") {
			return "●", styleErr
		}
		return "●", styleOK
	case "restarting", "paused":
		return "◐", styleWarn
	case "exited":
		return "○", styleInfo
	case "dead":
		return "×", styleErr
	default:
		return "○", styleInfo
	}
}

func (m Model) dockerDetailLines(c docker.Container, innerW int) []string {
	lines := []string{
		alignedField("ID", shortID(c.ID)+" · 镜像 "+c.Image+" · "+c.Status, innerW, chart.Dim),
	}
	if c.HasStats {
		cpu := "[--]"
		if c.HasCPU {
			cpu = chart.Pct(c.CPUPercent)
		}
		mem := chart.Bytes(float64(c.MemUsage)) + " / [--]"
		if c.MemLimit > 0 {
			mem = fmt.Sprintf("%s / %s (%s)",
				chart.Bytes(float64(c.MemUsage)), chart.Bytes(float64(c.MemLimit)), chart.Pct(c.MemPercent))
		}
		lines = append(lines,
			alignedField("CPU", cpu, innerW, chart.Dim),
			alignedField("内存", mem, innerW, chart.Dim),
			alignedField("网络", fmt.Sprintf("↓%s ↑%s",
				chart.Bytes(float64(c.NetRx)), chart.Bytes(float64(c.NetTx))), innerW, chart.Dim),
			alignedField("块 I/O", fmt.Sprintf("读%s 写%s",
				chart.Bytes(float64(c.BlockRead)), chart.Bytes(float64(c.BlockWrite))), innerW, chart.Dim),
			alignedField("PIDs", strconv.FormatUint(c.PIDs, 10), innerW, chart.Dim),
		)
	} else {
		lines = append(lines, chart.Dim.Render("[--] 统计不可用"))
	}
	return lines
}

func (m Model) dockerActionFeedback() (string, lipgloss.Style) {
	id, action, err, at, loading := m.monitor.DockerActionState()
	if loading {
		return "执行中…", styleInfo
	}
	if at.IsZero() {
		return "", styleInfo
	}
	if err != nil {
		return "操作失败：" + shortErrorText(err), styleErr
	}
	return fmt.Sprintf("%s %s · %s", dockerActionLabel(action), shortID(id), at.Format("15:04:05")), styleOK
}

func dockerActionLabel(a docker.Action) string {
	switch a {
	case docker.ActionStart:
		return "已启动"
	case docker.ActionStop:
		return "已停止"
	case docker.ActionRestart:
		return "已重启"
	default:
		return string(a)
	}
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func shortErrorText(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.ReplaceAll(err.Error(), "\n", " ")
	r := []rune(msg)
	if len(r) > 80 {
		msg = string(r[:80]) + "…"
	}
	return msg
}

func (m Model) dockerLogFilteredLines() []string {
	state := m.monitor.DockerLogsState()
	lines := state.Logs.Lines
	if m.dockerLogFilter == "" {
		return lines
	}
	filter := strings.ToLower(m.dockerLogFilter)
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.Contains(strings.ToLower(line), filter) {
			out = append(out, line)
		}
	}
	return out
}

func (m Model) dockerLogEffectiveScroll() int {
	lines := m.dockerLogFilteredLines()
	rows := m.dockerLogViewRows()
	maxScroll := max(len(lines)-rows, 0)
	if m.dockerLogScroll < 0 {
		return maxScroll
	}
	return clamp(m.dockerLogScroll, 0, maxScroll)
}

func (m Model) dockerLogsBody(limit int) []string {
	c, ok := m.dockerSelected()
	if !ok {
		return []string{chart.Dim.Render("没有可查看日志的容器"), "", chart.Dim.Render("点 [返回] 回到列表")}
	}
	state := m.monitor.DockerLogsState()
	innerW := m.dockerModalWidth() - 4
	header := fmt.Sprintf("日志 %s · %d 行", c.Name, len(state.Logs.Lines))
	if state.Logs.Truncated {
		header += " · 已截断"
	}
	rows := dockerLogRows(limit)
	filtered := m.dockerLogFilteredLines()
	start := m.dockerLogEffectiveScroll()
	if len(filtered) > 0 {
		header += " · " + chart.ScrollRange(start, min(rows, len(filtered)-start), len(filtered))
	}
	filterLine := "过滤：点 [过滤] 输入"
	if m.dockerLogFiltering {
		filterLine = "过滤：" + m.dockerLogFilterDraft + "█"
	} else if m.dockerLogFilter != "" {
		filterLine = "过滤：" + m.dockerLogFilter + fmt.Sprintf(" · %d 行", len(m.dockerLogFilteredLines()))
	}
	body := []string{
		chart.Text.Render(chart.ClampTo(header, innerW)),
		chart.Dim.Render(chart.ClampTo(filterLine, innerW)),
	}
	if state.Loading {
		body = append(body, chart.Dim.Render("读取中…"))
	} else if state.Err != nil {
		body = append(body, chart.Red.Render(chart.ClampTo("读取失败："+shortErrorText(state.Err), innerW)))
	} else {
		if len(filtered) == 0 {
			body = append(body, chart.Dim.Render("（无日志）"))
		} else {
			for i := start; i < len(filtered) && i < start+rows; i++ {
				body = append(body, chart.FadeText(filtered[i], innerW))
			}
		}
	}
	if m.dockerLogFiltering {
		body = append(body, chart.Dim.Render(strings.Repeat("─", innerW)),
			buttonLine(innerW, []string{"[应用]"}, []string{"[取消]"}))
	} else {
		body = append(body, chart.Dim.Render(strings.Repeat("─", innerW)), buttonLine(innerW,
			[]string{"[刷新]", "[过滤]"},
			[]string{"[返回]", "[关闭]"},
		))
	}
	if len(body) > limit {
		body = body[:limit]
	}
	return body
}

func (m Model) caddyModalLines() []string {
	if m.caddyMode == caddyConfig {
		return m.caddyConfigLines()
	}
	limit := max(m.modalMaxHeight()-2, 1)
	innerW := max(min(m.modalMaxWidth(), 66)-4, 1)
	s := m.monitor.CaddySnapshot()
	value := "查询中…"
	if m.monitor.CaddyLoaded() {
		if s.Reachable {
			value = "运行中"
		} else {
			value = "不可达"
		}
	}
	body := make([]string, 0, limit)
	if !m.monitor.CaddyLoaded() {
		body = append(body, chart.Dim.Render("首次查询中…"), "", chart.Dim.Render(strings.Repeat("─", innerW)),
			buttonLine(innerW, []string{"[刷新]", "[配置文件]"}, []string{"[关闭]"}))
	} else if !s.Reachable {
		body = append(body, chart.Red.Render("管理 API 不可达"))
		if s.Err != nil {
			body = append(body, chart.Dim.Render(chart.ClampTo(shortErrorText(s.Err), m.modalMaxWidth()-6)))
		}
		body = append(body, chart.Dim.Render("systemctl status caddy"), "", chart.Dim.Render(strings.Repeat("─", innerW)),
			buttonLine(innerW, []string{"[刷新]", "[配置文件]"}, []string{"[关闭]"}))
	} else {
		sysText := "systemd [--]"
		sys, sysErr, loaded, loading := m.monitor.CaddySystemdState()
		switch {
		case loading:
			sysText = "systemd 读取中…"
		case loaded && sysErr == nil:
			sysText = fmt.Sprintf("systemd %s (%s) · 重启 %s", sys.Active, sys.Sub, sys.Restarts)
		}
		upstream := "[--]"
		if s.UpstreamsErr == nil {
			upstream = fmt.Sprintf("%d/%d", s.Healthy, len(s.Upstreams))
		}
		body = append(body,
			alignedField("状态", "● 运行中", innerW, styleOK),
			alignedField("服务", sysText, innerW, chart.Dim),
			alignedField("管理", s.AdminURL+" 可达", innerW, chart.Dim),
			alignedField("路由", strconv.Itoa(s.Routes), innerW, chart.Dim),
			alignedField("上游", upstream, innerW, chart.Dim),
			alignedField("请求", strconv.Itoa(s.Requests), innerW, chart.Dim),
			alignedField("文件", s.ConfigPath, innerW, chart.Dim),
		)
		at, reloadErr, reloading := m.monitor.CaddyReloadState()
		switch {
		case reloading:
			body = append(body, alignedField("上次", "重载中…", innerW, chart.Dim))
		case reloadErr != nil:
			body = append(body, alignedField("上次", "失败："+shortErrorText(reloadErr), innerW, styleErr))
		case !at.IsZero():
			body = append(body, alignedField("上次", at.Format("15:04:05")+" 成功", innerW, chart.Dim))
		default:
			body = append(body, alignedField("上次", "尚未重载", innerW, chart.Dim))
		}
		body = append(body, "")
		if reloading {
			body = append(body, styleInfo.Render("[重载中…]"), chart.Dim.Render(strings.Repeat("─", innerW)),
				buttonLine(innerW, []string{"[配置文件]"}, []string{"[关闭]"}))
		} else {
			body = append(body, chart.Dim.Render(strings.Repeat("─", innerW)), buttonLine(innerW,
				[]string{"[刷新]", "[配置文件]", "[重载配置]"},
				[]string{"[关闭]"},
			))
		}
	}
	if len(body) > limit {
		body = body[:limit]
	}
	return m.modalFrame("Caddy 管理", value, body, 66)
}

func (m Model) caddyConfigWidth() int {
	return min(m.modalMaxWidth(), 100)
}

func (m Model) caddyConfigViewRows(limit int) int {
	return max(limit-4, 1)
}

func (m Model) caddyConfigLines() []string {
	limit := max(m.modalMaxHeight()-2, 1)
	cfg, loading := m.monitor.CaddyConfigState()
	innerW := m.caddyConfigWidth() - 4
	body := make([]string, 0, limit)
	body = append(body, chart.Dim.Render(chart.ClampTo("文件 "+cfg.Path, innerW)))
	rows := m.caddyConfigViewRows(limit)
	maxScroll := max(len(cfg.Lines)-rows, 0)
	start := clamp(m.caddyConfigScroll, 0, maxScroll)
	switch {
	case loading:
		body = append(body, chart.Dim.Render("读取中…"))
	case cfg.Err != nil:
		body = append(body, chart.Red.Render(chart.ClampTo("读取失败："+shortErrorText(cfg.Err), innerW)))
	case len(cfg.Lines) == 0:
		body = append(body, chart.Dim.Render("（空文件）"))
	default:
		meta := fmt.Sprintf("%d 行 · 只读", len(cfg.Lines))
		if cfg.Truncated {
			meta += " · 已截断"
		}
		if m.caddySearching {
			meta = fmt.Sprintf("%d 行 · 只读 · 搜索：%s█", len(cfg.Lines), m.caddySearchDraft)
		} else {
			meta += " · " + chart.ScrollRange(start, min(rows, len(cfg.Lines)-start), len(cfg.Lines))
		}
		if m.caddySearch != "" && !m.caddySearching {
			matches := m.caddySearchMatches()
			if len(matches) == 0 {
				meta += fmt.Sprintf(" · 搜索 %q 未命中", m.caddySearch)
			} else {
				hit := clamp(m.caddySearchHit, 0, len(matches)-1) + 1
				meta += fmt.Sprintf(" · 搜索 %q %d/%d", m.caddySearch, hit, len(matches))
			}
		}
		body = append(body, chart.Dim.Render(chart.ClampTo(meta, innerW)))
	}

	if cfg.Err == nil && !loading && len(cfg.Lines) > 0 {
		for i := start; i < len(cfg.Lines) && i < start+rows; i++ {
			prefix := fmt.Sprintf("%4d │ ", i+1)
			avail := max(innerW-runewidth.StringWidth(prefix), 1)
			content := runewidth.Truncate(cfg.Lines[i], avail, "…")
			body = append(body, chart.Dim.Render(prefix)+highlightFold(content, m.caddySearch))
		}
	}
	for len(body) < limit-2 {
		body = append(body, "")
	}
	var left []string
	switch {
	case m.caddySearching:
		left = []string{"[应用]"}
	case m.caddySearch != "":
		if innerW >= 52 {
			left = []string{"[刷新]", "[搜索]", "[上一个]", "[下一个]"}
		} else {
			left = []string{"[刷新]", "[搜索]", "[‹]", "[›]"}
		}
	default:
		left = []string{"[刷新]", "[搜索]"}
	}
	right := []string{"[返回]", "[关闭]"}
	if m.caddySearching {
		right = []string{"[取消]"}
	}
	body = append(body, chart.Dim.Render(strings.Repeat("─", innerW)), buttonLine(innerW, left, right))
	return m.modalFrame("Caddy 配置", "只读", body, m.caddyConfigWidth())
}

// highlightFold 高亮行内所有大小写不敏感的子串；没有查询时仍按正文色输出。
func highlightFold(line, query string) string {
	if query == "" {
		return chart.Text.Render(line)
	}
	src := []rune(line)
	folded := foldRunes(line)
	needle := foldRunes(query)
	if len(needle) == 0 {
		return chart.Text.Render(line)
	}
	var out strings.Builder
	last := 0
	for i := 0; i+len(needle) <= len(folded); {
		if runesEqual(folded[i:i+len(needle)], needle) {
			if last < i {
				out.WriteString(chart.Text.Render(string(src[last:i])))
			}
			out.WriteString(chart.Search.Render(string(src[i : i+len(needle)])))
			i += len(needle)
			last = i
			continue
		}
		i++
	}
	if last < len(src) {
		out.WriteString(chart.Text.Render(string(src[last:])))
	}
	if out.Len() == 0 {
		return chart.Text.Render(line)
	}
	return out.String()
}

func foldRunes(s string) []rune {
	r := []rune(s)
	for i := range r {
		r[i] = unicode.ToLower(r[i])
	}
	return r
}

func runesEqual(a, b []rune) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (m Model) caddySearchMatches() []int {
	if m.caddySearch == "" {
		return nil
	}
	cfg, _ := m.monitor.CaddyConfigState()
	needle := foldRunes(m.caddySearch)
	out := make([]int, 0)
	for i, line := range cfg.Lines {
		hay := foldRunes(line)
		for j := 0; j+len(needle) <= len(hay); j++ {
			if runesEqual(hay[j:j+len(needle)], needle) {
				out = append(out, i)
				break
			}
		}
	}
	return out
}

func (m Model) caddyApplySearch() Model {
	m.caddySearch = strings.TrimSpace(m.caddySearchDraft)
	m.caddySearching = false
	m.caddySearchHit = 0
	return m.caddyJumpToMatch()
}

func (m Model) caddyStepSearch(delta int) Model {
	matches := m.caddySearchMatches()
	if len(matches) == 0 {
		return m
	}
	m.caddySearchHit = (m.caddySearchHit + delta + len(matches)) % len(matches)
	return m.caddyJumpToMatch()
}

func (m Model) caddyJumpToMatch() Model {
	matches := m.caddySearchMatches()
	if len(matches) == 0 {
		return m
	}
	m.caddySearchHit = clamp(m.caddySearchHit, 0, len(matches)-1)
	limit := max(m.modalMaxHeight()-2, 1)
	rows := m.caddyConfigViewRows(limit)
	target := matches[m.caddySearchHit] - rows/2
	cfg, _ := m.monitor.CaddyConfigState()
	maxScroll := max(len(cfg.Lines)-rows, 0)
	m.caddyConfigScroll = clamp(target, 0, maxScroll)
	return m
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// openSettings 打开设置弹窗：重读配置（别处的改动要看得见）并退出编辑态。
// clearFocus 退出单面板放大，回到系统状态网格。
func (m Model) clearFocus() Model {
	m.focusPanel = ""
	m.scroll = 0
	return m
}

func (m Model) openSettings() Model {
	m = m.stopDividerDrag()
	m.modal = modalSettings
	m.modalScroll = 0
	m.settings = m.settings.Reload()
	return m.refreshVisibility()
}

// closeModal 关闭当前弹窗，回到系统状态页。
func (m Model) closeModal() Model {
	if m.modal == modalSettings {
		m.settings = m.settings.CancelEdit()
	}
	m.modal = modalNone
	m.modalScroll = 0
	m.dockerFiltering = false
	m.dockerLogFiltering = false
	m.caddySearching = false
	m.caddyMode = caddyStatus
	m.caddyConfigScroll = 0
	m.caddySearch = ""
	m.caddySearchDraft = ""
	m.caddySearchHit = 0
	m.caddySearching = false
	m.monitor = m.monitor.SetDockerDemand(false).SetCaddyDemand(false)
	return m
}

func (m Model) openDocker() (Model, tea.Cmd) {
	m = m.stopDividerDrag()
	m.modal = modalDocker
	m.monitor = m.monitor.SetDockerDemand(true).SetCaddyDemand(false)
	m.dockerMode = dockerList
	m.dockerSel = 0
	m.dockerFilter = ""
	m.dockerFilterDraft = ""
	m.dockerFiltering = false
	m.dockerSort = dockerSortState
	m.dockerSortDesc = false
	m.dockerLogFilter = ""
	m.dockerLogFilterDraft = ""
	m.dockerLogFiltering = false
	m.dockerLogScroll = -1
	mm, cmd := m.monitor.RefreshDockerNow()
	m.monitor = mm
	return m, cmd
}

func (m Model) openCaddy() (Model, tea.Cmd) {
	m = m.stopDividerDrag()
	m.modal = modalCaddy
	m.monitor = m.monitor.SetDockerDemand(false).SetCaddyDemand(true)
	m.caddyMode = caddyStatus
	m.caddyConfigScroll = 0
	mm, apiCmd := m.monitor.RefreshCaddyNow()
	m.monitor = mm
	mm, sysCmd := m.monitor.RefreshCaddySystemd()
	m.monitor = mm
	return m, batchCmds(apiCmd, sysCmd)
}

func (m Model) openHelp() Model {
	m = m.stopDividerDrag()
	m.modal = modalHelp
	m.modalScroll = 0
	return m
}

// stopDividerDrag 结束拖动状态；打开弹窗、窗口 resize 或面板开关变化时调用。
func (m Model) stopDividerDrag() Model {
	dirty := m.dividerDirty
	m.dragging = false
	m.dividerDirty = false
	m.monitor = m.monitor.EndDividerDrag()
	if dirty {
		if shares := m.monitor.LayoutShares(); len(shares) > 0 {
			_ = config.SaveLayoutShares(shares)
		}
	}
	return m
}

func (m Model) dockerSelected() (docker.Container, bool) {
	containers := m.dockerContainers()
	if len(containers) == 0 {
		return docker.Container{}, false
	}
	i := clamp(m.dockerSel, 0, len(containers)-1)
	return containers[i], true
}

// dockerContainers 返回当前过滤与排序后的派生列表；底层快照不改。
func (m Model) dockerContainers() []docker.Container {
	s := m.monitor.DockerSnapshot()
	if len(s.Containers) == 0 {
		return nil
	}
	query := strings.ToLower(strings.TrimSpace(m.dockerFilter))
	out := make([]docker.Container, 0, len(s.Containers))
	for _, c := range s.Containers {
		if query != "" && !strings.Contains(strings.ToLower(c.Name), query) {
			continue
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if m.dockerSort == dockerSortName {
			cmp := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
			if cmp == 0 {
				return false
			}
			return (cmp < 0) != m.dockerSortDesc
		}
		av, bv, aHas, bHas := dockerSortValues(m.dockerSort, a, b)
		if aHas != bHas {
			return aHas
		}
		if aHas {
			switch {
			case av < bv:
				return !m.dockerSortDesc
			case av > bv:
				return m.dockerSortDesc
			}
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	return out
}

func dockerSortValues(key dockerSortKey, a, b docker.Container) (av, bv float64, aHas, bHas bool) {
	switch key {
	case dockerSortCPU:
		return a.CPUPercent, b.CPUPercent, a.HasCPU, b.HasCPU
	case dockerSortMem:
		return float64(a.MemUsage), float64(b.MemUsage), a.HasStats, b.HasStats
	case dockerSortState:
		return float64(dockerStateRank(a)), float64(dockerStateRank(b)), true, true
	default:
		return 0, 0, false, false
	}
}

func dockerStateRank(c docker.Container) int {
	switch strings.ToLower(c.State) {
	case "running":
		return 0
	case "restarting":
		return 1
	case "paused":
		return 2
	case "created":
		return 3
	case "exited":
		return 4
	case "dead":
		return 5
	default:
		return 6
	}
}

func (m Model) dockerClick(msg tea.MouseClickMsg, r overlay.Rect) (Model, tea.Cmd) {
	bodyIdx := msg.Y - r.Y - 1
	limit := max(m.modalMaxHeight()-2, 1)
	body := m.dockerBody(limit)
	if bodyIdx < 0 || bodyIdx >= len(body) {
		return m, nil
	}
	window := m.modalWindow()
	visibleY := msg.Y - r.Y
	if visibleY < 0 || visibleY >= len(window) {
		return m, nil
	}
	line := window[visibleY]
	x := msg.X - r.X
	c, hasSel := m.dockerSelected()

	if m.dockerMode == dockerLogs {
		if m.dockerLogFiltering {
			switch {
			case buttonHit(line, x, "[应用]"):
				m.dockerLogFilter = m.dockerLogFilterDraft
				m.dockerLogFiltering = false
				m.dockerLogScroll = -1
			case buttonHit(line, x, "[取消]"):
				m.dockerLogFiltering = false
				m.dockerLogFilterDraft = m.dockerLogFilter
			}
			return m, nil
		}
		switch {
		case buttonHit(line, x, "[关闭]"):
			return m.closeModal(), nil
		case buttonHit(line, x, "[返回]"):
			m.dockerMode = dockerList
			return m, nil
		case buttonHit(line, x, "[过滤]"):
			m.dockerLogFiltering = true
			m.dockerLogFilterDraft = m.dockerLogFilter
			return m, nil
		case buttonHit(line, x, "[刷新]") && hasSel:
			mm, cmd := m.monitor.FetchDockerLogs(c.ID)
			m.monitor = mm
			m.dockerLogScroll = -1
			return m, cmd
		}
		return m, nil
	}

	if m.dockerFiltering {
		switch {
		case buttonHit(line, x, "[应用]"):
			m.dockerFilter = strings.TrimSpace(m.dockerFilterDraft)
			m.dockerFiltering = false
			m.dockerSel = 0
		case buttonHit(line, x, "[取消]"):
			m.dockerFiltering = false
			m.dockerFilterDraft = m.dockerFilter
		}
		return m, nil
	}

	switch {
	case buttonHit(line, x, "[关闭]"):
		return m.closeModal(), nil
	case buttonHit(line, x, "[刷新]"):
		mm, cmd := m.monitor.RefreshDockerNow()
		m.monitor = mm
		return m, cmd
	case buttonHit(line, x, "[过滤]"):
		m.dockerFiltering = true
		m.dockerFilterDraft = m.dockerFilter
		return m, nil
	case buttonHit(line, x, "[名称"):
		return m.toggleDockerSort(dockerSortName), nil
	case buttonHit(line, x, "[CPU"):
		return m.toggleDockerSort(dockerSortCPU), nil
	case buttonHit(line, x, "[内存"):
		return m.toggleDockerSort(dockerSortMem), nil
	case buttonHit(line, x, "[状态"):
		return m.toggleDockerSort(dockerSortState), nil
	case buttonHit(line, x, "[日志]"):
		return m.enterDockerLogs()
	case hasSel && buttonHit(line, x, "[重启]"):
		mm, cmd := m.monitor.DockerAction(c.ID, docker.ActionRestart)
		m.monitor = mm
		return m, cmd
	case hasSel && buttonHit(line, x, "[停止]"):
		mm, cmd := m.monitor.DockerAction(c.ID, docker.ActionStop)
		m.monitor = mm
		return m, cmd
	case hasSel && buttonHit(line, x, "[启动]"):
		mm, cmd := m.monitor.DockerAction(c.ID, docker.ActionStart)
		m.monitor = mm
		return m, cmd
	}

	containers := m.dockerContainers()
	innerW := m.dockerModalWidth() - 4
	nameW := max(innerW-27, 8)
	for i, cc := range containers {
		if body[bodyIdx] == m.dockerRow(cc, false, innerW, nameW) ||
			body[bodyIdx] == m.dockerRow(cc, true, innerW, nameW) {
			m.dockerSel = i
			return m, nil
		}
	}
	return m, nil
}

func (m Model) toggleDockerSort(key dockerSortKey) Model {
	if m.dockerSort == key {
		m.dockerSortDesc = !m.dockerSortDesc
	} else {
		m.dockerSort = key
		m.dockerSortDesc = false
	}
	m.dockerSel = 0
	return m
}

func (m Model) caddyClick(msg tea.MouseClickMsg, r overlay.Rect) (Model, tea.Cmd) {
	idx := msg.Y - r.Y
	lines := m.caddyModalLines()
	if idx < 0 || idx >= len(lines) {
		return m, nil
	}
	line := lines[idx]
	x := msg.X - r.X
	if m.caddyMode == caddyConfig {
		if m.caddySearching {
			switch {
			case buttonHit(line, x, "[应用]"):
				return m.caddyApplySearch(), nil
			case buttonHit(line, x, "[取消]"):
				m.caddySearching = false
				m.caddySearchDraft = m.caddySearch
			}
			return m, nil
		}
		switch {
		case buttonHit(line, x, "[关闭]"):
			return m.closeModal(), nil
		case buttonHit(line, x, "[返回]"):
			m.caddyMode = caddyStatus
			m.caddySearch = ""
			m.caddySearchDraft = ""
			m.caddySearchHit = 0
			m.caddySearching = false
			return m, nil
		case buttonHit(line, x, "[刷新]"):
			mm, cmd := m.monitor.LoadCaddyConfig()
			m.monitor = mm
			m.caddyConfigScroll = 0
			return m, cmd
		case buttonHit(line, x, "[搜索]"):
			m.caddySearching = true
			m.caddySearchDraft = m.caddySearch
			return m, nil
		case buttonHit(line, x, "[上一个]"):
			return m.caddyStepSearch(-1), nil
		case buttonHit(line, x, "[下一个]"):
			return m.caddyStepSearch(1), nil
		case buttonHit(line, x, "[‹]"):
			return m.caddyStepSearch(-1), nil
		case buttonHit(line, x, "[›]"):
			return m.caddyStepSearch(1), nil
		}
		return m, nil
	}
	if buttonHit(line, x, "[关闭]") {
		return m.closeModal(), nil
	}
	if buttonHit(line, x, "[刷新]") {
		mm, apiCmd := m.monitor.RefreshCaddyNow()
		m.monitor = mm
		mm, systemdCmd := m.monitor.RefreshCaddySystemd()
		m.monitor = mm
		return m, tea.Batch(apiCmd, systemdCmd)
	}
	if buttonHit(line, x, "[重载配置]") && m.monitor.CaddySnapshot().Reachable {
		mm, cmd := m.monitor.ReloadCaddy()
		m.monitor = mm
		return m, cmd
	}
	if buttonHit(line, x, "[配置文件]") {
		m.caddyMode = caddyConfig
		m.caddyConfigScroll = 0
		m.caddySearch = ""
		m.caddySearchDraft = ""
		m.caddySearchHit = 0
		m.caddySearching = false
		mm, cmd := m.monitor.LoadCaddyConfig()
		m.monitor = mm
		return m, cmd
	}
	if tailHit(line, x, "文件") {
		m.caddyMode = caddyConfig
		m.caddyConfigScroll = 0
		m.caddySearch = ""
		m.caddySearchDraft = ""
		m.caddySearchHit = 0
		m.caddySearching = false
		mm, cmd := m.monitor.LoadCaddyConfig()
		m.monitor = mm
		return m, cmd
	}
	return m, nil
}

func (m Model) caddyConfigScrollBy(delta int) Model {
	cfg, loading := m.monitor.CaddyConfigState()
	if loading || cfg.Err != nil || len(cfg.Lines) == 0 {
		return m
	}
	limit := max(m.modalMaxHeight()-2, 1)
	rows := m.caddyConfigViewRows(limit)
	maxScroll := max(len(cfg.Lines)-rows, 0)
	m.caddyConfigScroll = clamp(m.caddyConfigScroll+delta, 0, maxScroll)
	return m
}

func (m Model) enterDockerLogs() (Model, tea.Cmd) {
	c, ok := m.dockerSelected()
	if !ok {
		return m, nil
	}
	m.dockerMode = dockerLogs
	m.dockerLogScroll = -1
	m.dockerLogFilter = ""
	m.dockerLogFilterDraft = ""
	m.dockerLogFiltering = false
	mm, cmd := m.monitor.FetchDockerLogs(c.ID)
	m.monitor = mm
	return m, cmd
}

func (m Model) dockerScrollBy(delta int) Model {
	lines := m.dockerLogFilteredLines()
	view := m.dockerLogViewRows()
	maxScroll := max(len(lines)-view, 0)
	cur := m.dockerLogScroll
	if cur < 0 {
		cur = maxScroll
	}
	m.dockerLogScroll = clamp(cur+delta, 0, maxScroll)
	return m
}

func (m Model) dockerLogViewRows() int {
	bodyMax := max(m.modalMaxHeight()-2, 1)
	return dockerLogRows(bodyMax)
}

func dockerLogRows(bodyLimit int) int {
	return max(bodyLimit-4, 1)
}

// refreshVisibility 从设置页重算所有面板的可见性并交给系统状态页（A7）。
func (m Model) refreshVisibility() Model {
	p := m.settings.Panels()
	m.monitor = m.monitor.SetPanelVisibility(monitorVisibility(p))
	if m.focusPanel != "" && !m.monitor.PanelVisible(m.focusPanel) {
		m.clearFocus()
	}
	return m
}

// newlyVisibleRefresh 在开关/保存让面板重新出现时立即取一次数，而不是等下一个轮询周期。
func (m Model) newlyVisibleRefresh(before, after monitor.Visibility) (Model, tea.Cmd) {
	var cmds []tea.Cmd
	if !before.OpenCode && after.OpenCode {
		mm, cmd := m.monitor.Refresh(false)
		m.monitor = mm
		cmds = append(cmds, cmd)
	}
	if !before.CommandCode && after.CommandCode {
		mm, cmd := m.monitor.Refresh(true)
		m.monitor = mm
		cmds = append(cmds, cmd)
	}
	if !before.Docker && after.Docker {
		mm, cmd := m.monitor.RefreshDockerNow()
		m.monitor = mm
		cmds = append(cmds, cmd)
	}
	if !before.Caddy && after.Caddy {
		mm, cmd := m.monitor.RefreshCaddyNow()
		m.monitor = mm
		cmds = append(cmds, cmd)
	}
	return m, batchCmds(cmds...)
}

// keyScroll 处理不显示提示的常用滚动/选择键。
func (m Model) keyScroll(key string) Model {
	if m.modal == modalDocker && m.dockerMode == dockerLogs {
		switch key {
		case "up":
			return m.dockerScrollBy(-1)
		case "down":
			return m.dockerScrollBy(1)
		case "pgup":
			return m.dockerScrollBy(-10)
		case "pgdown":
			return m.dockerScrollBy(10)
		case "home":
			m.dockerLogScroll = 0
		case "end":
			m.dockerLogScroll = -1
		}
		return m
	}
	if m.modal == modalCaddy && m.caddyMode == caddyConfig {
		switch key {
		case "up":
			return m.caddyConfigScrollBy(-1)
		case "down":
			return m.caddyConfigScrollBy(1)
		case "pgup":
			return m.caddyConfigScrollBy(-10)
		case "pgdown":
			return m.caddyConfigScrollBy(10)
		case "home":
			m.caddyConfigScroll = 0
		case "end":
			return m.caddyConfigScrollBy(1 << 20)
		}
		return m
	}
	if m.modal == modalDocker && m.dockerMode == dockerList {
		n := len(m.dockerContainers())
		if n == 0 {
			return m
		}
		switch key {
		case "up":
			m.dockerSel = clamp(m.dockerSel-1, 0, n-1)
		case "down":
			m.dockerSel = clamp(m.dockerSel+1, 0, n-1)
		case "pgup":
			m.dockerSel = clamp(m.dockerSel-5, 0, n-1)
		case "pgdown":
			m.dockerSel = clamp(m.dockerSel+5, 0, n-1)
		case "home":
			m.dockerSel = 0
		case "end":
			m.dockerSel = n - 1
		}
		return m
	}
	if m.modal != modalNone {
		page := max(m.modalMaxHeight()-2, 1)
		switch key {
		case "up":
			m.modalScroll--
		case "down":
			m.modalScroll++
		case "pgup":
			m.modalScroll -= page
		case "pgdown":
			m.modalScroll += page
		case "home":
			m.modalScroll = 0
		case "end":
			m.modalScroll = m.maxModalScroll()
		}
		m.modalScroll = clamp(m.modalScroll, 0, m.maxModalScroll())
		return m
	}
	if m.focusPanel != "" {
		return m
	}
	page := max(m.viewHeight()-1, 1)
	switch key {
	case "up":
		m.scroll--
	case "down":
		m.scroll++
	case "pgup":
		m.scroll -= page
	case "pgdown":
		m.scroll += page
	case "home":
		m.scroll = 0
	case "end":
		m.scroll = m.maxScroll()
	}
	m.scroll = clamp(m.scroll, 0, m.maxScroll())
	return m
}

// keyRefresh 按当前视图刷新对应数据；主页面刷新全部可轮询数据。
func (m Model) keyRefresh() (Model, tea.Cmd) {
	switch {
	case m.modal == modalDocker && m.dockerMode == dockerLogs:
		if c, ok := m.dockerSelected(); ok {
			mm, cmd := m.monitor.FetchDockerLogs(c.ID)
			m.monitor = mm
			return m, cmd
		}
		return m, nil
	case m.modal == modalDocker:
		mm, cmd := m.monitor.RefreshDockerNow()
		m.monitor = mm
		return m, cmd
	case m.modal == modalCaddy && m.caddyMode == caddyConfig:
		mm, cmd := m.monitor.LoadCaddyConfig()
		m.monitor = mm
		return m, cmd
	case m.modal == modalCaddy:
		mm, apiCmd := m.monitor.RefreshCaddyNow()
		m.monitor = mm
		mm, sysCmd := m.monitor.RefreshCaddySystemd()
		m.monitor = mm
		return m, batchCmds(apiCmd, sysCmd)
	case m.modal != modalNone:
		return m, nil
	default:
		var cmds []tea.Cmd
		mm, cmd := m.monitor.Refresh(false)
		m.monitor = mm
		cmds = append(cmds, cmd)
		mm, cmd = m.monitor.Refresh(true)
		m.monitor = mm
		cmds = append(cmds, cmd)
		mm, cmd = m.monitor.RefreshDockerNow()
		m.monitor = mm
		cmds = append(cmds, cmd)
		mm, cmd = m.monitor.RefreshCaddyNow()
		m.monitor = mm
		cmds = append(cmds, cmd)
		return m, batchCmds(cmds...)
	}
}

func batchCmds(cmds ...tea.Cmd) tea.Cmd {
	out := make([]tea.Cmd, 0, len(cmds))
	for _, cmd := range cmds {
		if cmd != nil {
			out = append(out, cmd)
		}
	}
	switch len(out) {
	case 0:
		return nil
	case 1:
		return out[0]
	default:
		return tea.Batch(out...)
	}
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// Esc 和 Ctrl+C 是全局保留键，即使正在编辑输入框也生效。
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "esc":
			if m.modal != modalNone {
				return m.closeModal(), nil
			}
			if m.focusPanel != "" {
				return m.clearFocus(), tea.ClearScreen
			}
			return m, tea.Quit
		}
	}

	// 设置弹窗编辑态：所有按键只进输入框（q 也是文本；保存/取消用鼠标按钮）。
	if m.modal == modalSettings && m.settings.Editing() {
		if _, ok := msg.(tea.KeyPressMsg); ok {
			sm, cmd := m.settings.Update(msg)
			m.settings = sm
			return m, cmd
		}
		if _, ok := msg.(tea.PasteMsg); ok {
			sm, cmd := m.settings.Update(msg)
			m.settings = sm
			return m, cmd
		}
	}

	// Docker 日志过滤输入：只接受文本/退格，q 也是文本；鼠标点击继续往下走（应用/取消按钮）。
	if m.modal == modalDocker && m.dockerMode == dockerLogs && m.dockerLogFiltering {
		if key, ok := msg.(tea.KeyPressMsg); ok {
			if key.String() == "backspace" {
				r := []rune(m.dockerLogFilterDraft)
				if len(r) > 0 {
					m.dockerLogFilterDraft = string(r[:len(r)-1])
				}
				return m, nil
			}
			if key.Text != "" && key.Mod&tea.ModCtrl == 0 {
				m.dockerLogFilterDraft += key.Text
			}
			return m, nil
		}
	}

	// Docker 列表过滤输入同样只接受文本/退格。
	if m.modal == modalDocker && m.dockerMode == dockerList && m.dockerFiltering {
		if key, ok := msg.(tea.KeyPressMsg); ok {
			if key.String() == "backspace" {
				r := []rune(m.dockerFilterDraft)
				if len(r) > 0 {
					m.dockerFilterDraft = string(r[:len(r)-1])
				}
				return m, nil
			}
			if key.Text != "" && key.Mod&tea.ModCtrl == 0 {
				m.dockerFilterDraft += key.Text
			}
			return m, nil
		}
	}

	// Caddyfile 搜索输入：q/? 等普通字符都是查询文本。
	if m.modal == modalCaddy && m.caddyMode == caddyConfig && m.caddySearching {
		if key, ok := msg.(tea.KeyPressMsg); ok {
			if key.String() == "backspace" {
				r := []rune(m.caddySearchDraft)
				if len(r) > 0 {
					m.caddySearchDraft = string(r[:len(r)-1])
				}
				return m, nil
			}
			if key.Text != "" && key.Mod&tea.ModCtrl == 0 {
				m.caddySearchDraft += key.Text
			}
			return m, nil
		}
	}

	switch msg := msg.(type) {
	case tea.BackgroundColorMsg:
		if msg.Color == nil {
			return m, nil
		}
		dark := msg.IsDark()
		if dark == m.dark && theme.Current().Dark == dark {
			return m, nil
		}
		m.dark = dark
		applyTheme(dark)
		return m, tea.ClearScreen

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m = m.stopDividerDrag()
		m.scroll = clamp(m.scroll, 0, m.maxScroll())
		m.modalScroll = clamp(m.modalScroll, 0, m.maxModalScroll())
		// 清屏再整帧重画：窗口尺寸变化后旧布局的字符不会自己消失（Bubble Tea 只补差异格子）。
		return m, tea.ClearScreen

	case settings.SavedMsg:
		// 配置写回成功：重算可见性（填了 key 可能让面板自动出现），再让对应提供商重读配置并取数。
		m = m.refreshVisibility()
		mm, cmd := m.monitor.Refresh(msg.CommandCode)
		m.monitor = mm
		return m, cmd

	case settings.TogglesChangedMsg:
		// 展示开关变动：系统状态页增删面板并重排网格（同行其余变宽、整行都关则删行）。
		m = m.stopDividerDrag()
		before := m.monitor.PanelVisibility()
		m.monitor = m.monitor.SetPanelVisibility(monitorVisibility(msg.Panels))
		if m.focusPanel != "" && !m.monitor.PanelVisible(m.focusPanel) {
			m.clearFocus()
		}
		return m.newlyVisibleRefresh(before, m.monitor.PanelVisibility())

	case tea.KeyPressMsg:
		switch msg.String() {
		case "q", "Q":
			return m, tea.Quit
		case "up", "down", "pgup", "pgdown", "home", "end":
			return m.keyScroll(msg.String()), nil
		case "r":
			return m.keyRefresh()
		}
		if m.modal != modalNone {
			return m, nil
		}
		switch msg.String() {
		case "s":
			return m.openSettings(), nil
		case "d":
			return m.openDocker()
		case "c":
			return m.openCaddy()
		case "?", "shift+?":
			return m.openHelp(), nil
		}
		return m, nil

	case tea.MouseClickMsg:
		if msg.Button != tea.MouseLeft {
			return m, nil
		}
		if m.modal != modalNone {
			r := m.modalRect()
			inside := r.W > 0 && msg.X >= r.X && msg.X < r.X+r.W && msg.Y >= r.Y && msg.Y < r.Y+r.H
			if !inside {
				return m.closeModal(), nil // 点弹窗外侧关闭
			}
			switch m.modal {
			case modalSettings:
				visibleY := msg.Y - r.Y
				window := m.modalWindow()
				x := msg.X - r.X
				if visibleY >= 0 && visibleY < len(window) {
					lineText := window[visibleY]
					if m.settings.Editing() {
						if buttonHit(lineText, x, "[保存]") {
							sm, cmd := m.settings.SaveEdit()
							m.settings = sm
							m.modalScroll = clamp(m.modalScroll, 0, m.maxModalScroll())
							return m, cmd
						}
						if buttonHit(lineText, x, "[取消]") {
							m.settings = m.settings.CancelEdit()
							return m, nil
						}
					} else if buttonHit(lineText, x, "[关闭]") {
						return m.closeModal(), nil
					}
				}
				line := m.modalScroll + visibleY
				sm, cmd := m.settings.Click(x, line, r.W)
				m.settings = sm
				m.modalScroll = clamp(m.modalScroll, 0, m.maxModalScroll())
				return m, cmd
			case modalDocker:
				return m.dockerClick(msg, r)
			case modalCaddy:
				return m.caddyClick(msg, r)
			case modalHelp:
				visibleY := msg.Y - r.Y
				window := m.modalWindow()
				if visibleY >= 0 && visibleY < len(window) &&
					buttonHit(window[visibleY], msg.X-r.X, "[关闭]") {
					return m.closeModal(), nil
				}
			}
			return m, nil
		}
		if msg.Y == 0 {
			start, end := m.settingsButtonSpan()
			if msg.X >= start && msg.X < end {
				if m.focusPanel != "" {
					return m.clearFocus(), tea.ClearScreen
				}
				return m.openSettings(), nil
			}
			return m, nil
		}
		if msg.Y >= 1 && msg.Y <= m.height-1 {
			if m.focusPanel != "" {
				return m.clearFocus(), tea.ClearScreen
			}
			line := m.contentStart() + msg.Y - 1
			layoutH := m.contentLayoutHeight()
			if mm, handle, ok := m.monitor.BeginDividerDrag(msg.X, line, m.width, layoutH); ok {
				m.monitor = mm
				m.dividerDrag = handle
				m.dragging = true
				m.dividerDirty = false
				return m, nil
			}
			switch id := m.monitor.HitPanel(msg.X, line, m.width, layoutH); id {
			case monitor.PanelDocker:
				return m.openDocker()
			case monitor.PanelCaddy:
				return m.openCaddy()
			case monitor.PanelOpenCode, monitor.PanelCmdCode:
				mm, cmd := m.monitor.RetryProvider(id)
				m.monitor = mm
				return m, cmd
			}
			// 只有面板标题行（最上面的线框行）能触发放大，内部图表/空白不响应。
			if id := m.monitor.HitPanelTitle(msg.X, line, m.width, layoutH); id != "" {
				m.focusPanel = id
				m.scroll = 0
				return m, tea.ClearScreen
			}
		}

	case tea.MouseMotionMsg:
		if !m.dragging || m.modal != modalNone {
			return m, nil
		}
		line := m.contentStart() + msg.Y - 1
		layoutH := m.contentLayoutHeight()
		m.monitor = m.monitor.DragDivider(m.dividerDrag, msg.X, line, m.width, layoutH)
		m.dividerDirty = true
		return m, nil

	case tea.MouseReleaseMsg:
		if !m.dragging {
			return m, nil
		}
		return m.stopDividerDrag(), nil

	case tea.MouseWheelMsg:
		if m.modal == modalDocker && m.dockerMode == dockerLogs {
			switch msg.Button {
			case tea.MouseWheelUp:
				m = m.dockerScrollBy(-3)
			case tea.MouseWheelDown:
				m = m.dockerScrollBy(3)
			}
			return m, nil
		}
		if m.modal == modalCaddy && m.caddyMode == caddyConfig {
			switch msg.Button {
			case tea.MouseWheelUp:
				m = m.caddyConfigScrollBy(-3)
			case tea.MouseWheelDown:
				m = m.caddyConfigScrollBy(3)
			}
			m.modalScroll = 0
			return m, nil
		}
		if m.modal != modalNone {
			switch msg.Button {
			case tea.MouseWheelUp:
				m.modalScroll--
			case tea.MouseWheelDown:
				m.modalScroll++
			}
			m.modalScroll = clamp(m.modalScroll, 0, m.maxModalScroll())
			return m, nil
		}
		if msg.Y >= 1 && msg.Y <= m.height-1 {
			line := m.contentStart() + msg.Y - 1
			if m.focusPanel == "" {
				layoutH := m.contentLayoutHeight()
				switch id := m.monitor.HitPanel(msg.X, line, m.width, layoutH); id {
				case monitor.PanelDocker, monitor.PanelCaddy:
					delta := 0
					switch msg.Button {
					case tea.MouseWheelUp:
						delta = -1
					case tea.MouseWheelDown:
						delta = 1
					}
					if delta != 0 {
						m.monitor = m.monitor.ScrollPanel(id, delta, m.width, layoutH)
					}
					return m, nil
				}
			}
			switch msg.Button {
			case tea.MouseWheelUp:
				m.scroll--
			case tea.MouseWheelDown:
				m.scroll++
			}
			m.scroll = clamp(m.scroll, 0, m.maxScroll())
			return m, nil
		}
	}

	// 其余消息（每秒 tick、取数完成、输入框光标闪烁等）同时喂给两个子模型：
	// 系统状态页必须一直采样、用量轮询在设置页也要继续（章程「不被设置页影响」）。
	mm, mc := m.monitor.Update(msg)
	sm, sc := m.settings.Update(msg)
	m.monitor, m.settings = mm, sm
	return m, tea.Batch(mc, sc)
}

// 标题栏字段序号：左组是程序名、主机名与运行时长，右组是当前时间。
// 温度与负载已移到 CPU 面板（2026-10-12 用户要求，参考 btop）。
const (
	fieldProg = iota
	fieldHost
	fieldUptime
	fieldTime
	fieldCount
)

// titleDropOrder 是窄屏时的丢弃顺序：运行时长 → 主机名 → 程序名，**时钟保留到最后**。
var titleDropOrder = []int{fieldUptime, fieldHost, fieldProg, fieldTime}

// titleBase 是标题栏各字段的带样式文本；数据不可得的字段留空串，不参与拼接。
func (m Model) titleBase() [fieldCount]string {
	info := m.monitor.Title()
	base := [fieldCount]string{}
	base[fieldProg] = styleTitle.Render(title)
	base[fieldHost] = styleHost.Render(m.hostname)
	if info.UptimeOK {
		base[fieldUptime] = styleInfo.Render("已运行 " + chart.Dur(info.Uptime))
	}
	if !info.Now.IsZero() {
		base[fieldTime] = styleClock.Render(info.Now.Format("15:04:05"))
	}
	return base
}

// titleFields 逐级降级后返回标题栏左右两段：左侧 `with-linux · 主机名 · 已运行 X`，
// 右侧当前时间。丢弃顺序：运行时长 → 主机名 → 程序名，时钟保留到最后。
func titleFields(base [fieldCount]string, avail int) (left, right string) {
	if avail <= 0 {
		return "", ""
	}
	for level := 0; level <= len(titleDropOrder); level++ {
		dropped := map[int]bool{}
		for _, idx := range titleDropOrder[:min(level, len(titleDropOrder))] {
			dropped[idx] = true
		}
		leftParts := make([]string, 0, 3)
		rightParts := make([]string, 0, 1)
		for i := 0; i < fieldCount; i++ {
			if dropped[i] || base[i] == "" {
				continue
			}
			if i == fieldTime {
				rightParts = append(rightParts, base[i])
			} else {
				leftParts = append(leftParts, base[i])
			}
		}
		left = strings.Join(leftParts, " · ")
		right = strings.Join(rightParts, " · ")
		if left == "" && right == "" {
			return "", ""
		}
		need := lipgloss.Width(left) + lipgloss.Width(right)
		if left != "" && right != "" {
			need++ // 左右两段之间至少留 1 格
		}
		if need <= avail {
			return left, right
		}
	}
	return "", chart.ClampTo(base[fieldTime], avail)
}

// renderTitleBar 渲染第 0 行：左侧标题信息，最右侧是设置/返回按钮
// （放大单块面板时变成 [ 返回布局 ]）。任何宽度下都不折行。
func (m Model) renderTitleBar() string {
	btn := m.settingsButtonText()
	btnW := lipgloss.Width(btn)
	textW := max(m.width-2-btnW, 0) // 行首空格 ＋ 文本 ＋ 空格 ＋ 按钮
	left, right := titleFields(m.titleBase(), textW)
	text := left
	if right != "" {
		gap := max(textW-lipgloss.Width(left)-lipgloss.Width(right), 1)
		text += strings.Repeat(" ", gap) + right
	}
	text = chart.PadTo(chart.ClampTo(text, textW), textW)
	return chart.ClampTo(" "+text+" "+btn, m.width)
}

// settingsButtonText 是标题栏右上角按钮的可见文本；弹窗打开时它属于灰化背景。
// 正常态是「设置」，放大面板时是「返回布局」。窄屏逐级缩短。
func (m Model) settingsButtonText() string {
	if m.focusPanel != "" {
		switch {
		case m.width >= 36:
			return styleBtn.Render("[ 返回布局 ]")
		case m.width >= 24:
			return styleBtn.Render("[返回]")
		}
		return styleBtn.Render("[返]")
	}
	switch {
	case m.width >= 36:
		return styleBtn.Render("[ 设置 ]")
	case m.width >= 24:
		return styleBtn.Render("[设置]")
	}
	return styleBtn.Render("[设]")
}

// settingsButtonSpan 是标题栏右上角按钮的命中区间 [start,end)。
// 渲染与命中共用同一份计算，所以「画出来的」和「点得到的」永远一致。
func (m Model) settingsButtonSpan() (int, int) {
	return max(m.width-lipgloss.Width(m.settingsButtonText()), 0), m.width
}

// renderBase 组装三段式底层界面：标题栏 / 内容区（恰好 viewHeight 行）/ 状态提示。
func (m Model) renderBase() []string {
	vh := m.viewHeight()
	lines := m.contentLines()
	start := m.contentStart()
	body := make([]string, 0, vh)
	for i := 0; i < vh; i++ {
		if j := start + i; j >= 0 && j < len(lines) {
			body = append(body, lines[j])
		} else {
			body = append(body, "")
		}
	}
	out := make([]string, 0, m.height)
	out = append(out, m.renderTitleBar())
	out = append(out, body...)
	return out
}

// render 在底层界面上叠加灰化遮罩与居中弹窗。
func (m Model) render() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	base := m.renderBase()
	if m.modal == modalNone {
		return strings.Join(base, "\n")
	}
	modal := m.modalWindow()
	if len(modal) == 0 {
		return strings.Join(base, "\n")
	}
	out, _ := overlay.Compose(base, modal, m.width, m.height)
	return strings.Join(out, "\n")
}

func (m Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}
