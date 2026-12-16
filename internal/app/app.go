// Package app 是 with-linux 的 TUI 框架：标题栏（第 0 行）＋ 系统状态网格（其余行）。
// 主页面始终是系统状态页；设置、Docker、Caddy 以弹窗覆盖在灰化背景上。
// 布局、键位与鼠标行为见 AGENTS.md「界面布局」。
//
// 注意：框架与工具的组合方式只是内部实现，不是对外扩展约定
// （章程：扩展"机制不定、余地要留"——加工具时再定机制）。
package app

import (
	"os"
	"regexp"
	"sort"
	"strings"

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
	dockerSelectedID  string
	dockerAutoSelect  bool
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

// contentViewport 返回当前帧要画的内容与起始行号。渲染一帧只生成一次面板文本，
// 避免 contentStart / contentLines 各重建一遍整页。
func (m Model) contentViewport() ([]string, int) {
	lines := m.contentLines()
	vh := m.viewHeight()
	if len(lines) >= vh {
		return lines, m.scroll
	}
	return lines, m.scroll - (vh-len(lines))/2
}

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
	m.dockerSelectedID = ""
	m.dockerAutoSelect = true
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
	m = m.syncDockerSelection()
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
	i := findDockerContainer(containers, m.dockerSelectedID)
	if i < 0 {
		return docker.Container{}, false
	}
	return containers[i], true
}

func findDockerContainer(containers []docker.Container, id string) int {
	if id == "" {
		return -1
	}
	for i := range containers {
		if containers[i].ID == id {
			return i
		}
	}
	return -1
}

// syncDockerSelection 让选中项绑定稳定的容器 ID：首次有列表时自动选第一项，
// 选中容器从成功快照中消失后清空且不回落到其他容器。
func (m Model) syncDockerSelection() Model {
	if m.modal != modalDocker {
		return m
	}
	s := m.monitor.DockerSnapshot()
	if !m.monitor.DockerLoaded() || s.Err != nil {
		return m
	}
	containers := m.dockerContainers()
	if m.dockerAutoSelect {
		if len(containers) > 0 {
			m.dockerSelectedID = containers[0].ID
			m.dockerAutoSelect = false
		}
		return m
	}
	if m.dockerSelectedID != "" && findDockerContainer(containers, m.dockerSelectedID) < 0 {
		m.dockerSelectedID = ""
	}
	return m
}

type dockerListRows struct {
	containers []docker.Container
	selected   int
	start      int
	end        int
}

// dockerListWindow 计算列表当前可见的容器窗口；渲染与鼠标命中共用同一份结果。
func (m Model) dockerListWindow(limit int) dockerListRows {
	containers := m.dockerContainers()
	rows := dockerListRows{
		containers: containers,
		selected:   findDockerContainer(containers, m.dockerSelectedID),
	}
	if len(containers) == 0 {
		return rows
	}
	visible := max(limit-5, 1)
	if !m.dockerFiltering {
		innerW := m.dockerModalWidth() - 4
		detailRows := 1
		if rows.selected >= 0 {
			detailRows = len(m.dockerDetailLines(containers[rows.selected], innerW))
		}
		fixed := 3 /*summary+controls+header*/ + 1 /*blank*/ + detailRows + 2 /*separator+footer*/
		if text, _ := m.dockerActionFeedback(); text != "" {
			fixed++
		}
		visible = max(limit-fixed, 1)
	}
	visible = min(visible, len(containers))
	if rows.selected >= 0 {
		rows.start = clamp(rows.selected-visible/2, 0, len(containers)-visible)
	}
	rows.end = rows.start + visible
	return rows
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
	visible := m.modalWindow()
	visibleY := msg.Y - r.Y
	if visibleY < 0 || visibleY >= len(visible) {
		return m, nil
	}
	line := visible[visibleY]
	x := msg.X - r.X

	if m.dockerMode == dockerLogs {
		logsID := m.monitor.DockerLogsState().ID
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
			return m.leaveDockerLogs(), nil
		case buttonHit(line, x, "[过滤]"):
			m.dockerLogFiltering = true
			m.dockerLogFilterDraft = m.dockerLogFilter
			return m, nil
		case buttonHit(line, x, "[刷新]") && logsID != "":
			mm, cmd := m.monitor.FetchDockerLogs(logsID)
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
			m = m.applyDockerFilterSelection()
		case buttonHit(line, x, "[取消]"):
			m.dockerFiltering = false
			m.dockerFilterDraft = m.dockerFilter
		}
		return m, nil
	}

	c, hasSel := m.dockerSelected()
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
	case hasSel && buttonHit(line, x, "[日志]"):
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

	rows := m.dockerListWindow(limit)
	rowOffset := bodyIdx - 3
	if rowOffset < 0 || rowOffset >= rows.end-rows.start {
		return m, nil
	}
	idx := rows.start + rowOffset
	if idx < 0 || idx >= len(rows.containers) {
		return m, nil
	}
	m.dockerSelectedID = rows.containers[idx].ID
	m.dockerAutoSelect = false
	return m, nil
}

// applyDockerFilterSelection 在应用列表过滤后更新选择：非空过滤选首个匹配项，
// 清空过滤保留原选中 ID（若仍存在）。
func (m Model) applyDockerFilterSelection() Model {
	m.dockerAutoSelect = false
	containers := m.dockerContainers()
	if m.dockerFilter != "" {
		if len(containers) > 0 {
			m.dockerSelectedID = containers[0].ID
		} else {
			m.dockerSelectedID = ""
		}
		return m
	}
	if m.dockerSelectedID != "" && findDockerContainer(containers, m.dockerSelectedID) < 0 {
		m.dockerSelectedID = ""
	}
	return m
}

func (m Model) toggleDockerSort(key dockerSortKey) Model {
	if m.dockerSort == key {
		m.dockerSortDesc = !m.dockerSortDesc
	} else {
		m.dockerSort = key
		m.dockerSortDesc = false
	}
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

// leaveDockerLogs 返回容器列表，并按日志绑定的 ID 恢复选择；
// 原容器已不在当前列表时不回落到其他容器。
func (m Model) leaveDockerLogs() Model {
	id := m.monitor.DockerLogsState().ID
	m.dockerMode = dockerList
	m.dockerSelectedID = ""
	m.dockerAutoSelect = false
	if id != "" {
		containers := m.dockerContainers()
		if findDockerContainer(containers, id) >= 0 {
			m.dockerSelectedID = id
		}
	}
	return m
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
		containers := m.dockerContainers()
		n := len(containers)
		if n == 0 {
			return m
		}
		cur := findDockerContainer(containers, m.dockerSelectedID)
		next := 0
		switch key {
		case "up":
			if cur < 0 {
				next = n - 1
			} else {
				next = cur - 1
			}
		case "down":
			if cur >= 0 {
				next = cur + 1
			}
		case "pgup":
			if cur < 0 {
				next = n - 1
			} else {
				next = cur - 5
			}
		case "pgdown":
			if cur >= 0 {
				next = cur + 5
			}
		case "home":
			next = 0
		case "end":
			next = n - 1
		default:
			return m
		}
		m.dockerSelectedID = containers[clamp(next, 0, n-1)].ID
		m.dockerAutoSelect = false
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
		if id := m.monitor.DockerLogsState().ID; id != "" {
			mm, cmd := m.monitor.FetchDockerLogs(id)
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
	m = m.syncDockerSelection()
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
	lines, start := m.contentViewport()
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
