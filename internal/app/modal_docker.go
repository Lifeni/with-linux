package app

import (
	"fmt"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/mattn/go-runewidth"

	"github.com/Lifeni/with-linux/internal/chart"
	"github.com/Lifeni/with-linux/internal/docker"
)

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
	if !m.monitor.DockerLoaded() {
		w := m.dockerModalWidth() - 4
		return []string{chart.Dim.Render("首次查询中…"), "", chart.Dim.Render(strings.Repeat("─", w)),
			buttonLine(w, []string{"[刷新]"}, []string{"[关闭]"})}
	}
	if s.Err != nil {
		w := m.dockerModalWidth() - 4
		return []string{chart.Red.Render("Docker 不可达"), chart.Dim.Render(shortErrorText(s.Err)), "",
			chart.Dim.Render(strings.Repeat("─", w)), buttonLine(w, []string{"[刷新]"}, []string{"[关闭]"})}
	}
	innerW := m.dockerModalWidth() - 4
	summary := alignedCells([]alignedCell{
		{label: "容器", value: fmt.Sprintf("%d 个 · %d 运行", s.Total, s.Running)},
		{label: "CPU", value: chart.Pct(s.CPUPercent)},
		{label: "内存", value: chart.Bytes(float64(s.MemUsage))},
	}, innerW, chart.Dim)
	containers := m.dockerContainers()
	nameW := max(innerW-27, 8)
	header := "    " + padCell("容器", nameW) + " " + padRight("CPU", 5) + " " +
		padRight("内存", 8) + " " + padRight("状态", 7)
	rows := m.dockerListWindow(limit)
	if m.dockerFiltering {
		body := []string{
			summary,
			chart.Dim.Render(chart.ClampTo("过滤："+m.dockerFilterDraft+"█", innerW)),
			chart.Dim.Render(chart.ClampTo(header, innerW)),
		}
		if len(containers) == 0 {
			body = append(body, chart.Dim.Render("暂无匹配容器"))
		} else {
			for i := rows.start; i < rows.end; i++ {
				body = append(body, m.dockerRow(containers[i], i == rows.selected, innerW, nameW))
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
		body := []string{
			summary,
			controls,
			chart.Dim.Render(chart.ClampTo(header, innerW)),
		}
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

	body := make([]string, 0, limit)
	body = append(body, summary)
	controls, _ := m.dockerListControls(innerW, rows.start, rows.end-rows.start, len(containers))
	body = append(body, controls, chart.Dim.Render(chart.ClampTo(header, innerW)))
	for i := rows.start; i < rows.end; i++ {
		body = append(body, m.dockerRow(containers[i], i == rows.selected, innerW, nameW))
	}
	body = append(body, "")
	if rows.selected >= 0 {
		body = append(body, m.dockerDetailLines(containers[rows.selected], innerW)...)
	} else {
		body = append(body, chart.Dim.Render("未选择容器"))
	}
	if text, style := m.dockerActionFeedback(); text != "" {
		body = append(body, style.Render(chart.ClampTo(text, innerW)))
	}
	body = append(body, chart.Dim.Render(strings.Repeat("─", innerW)))
	if rows.selected >= 0 {
		action := "停止"
		if !containers[rows.selected].Running {
			action = "启动"
		}
		body = append(body, buttonLine(innerW,
			[]string{"[" + action + "]", "[重启]", "[日志]"},
			[]string{"[刷新]", "[关闭]"},
		))
	} else {
		body = append(body, buttonLine(innerW, nil, []string{"[刷新]", "[关闭]"}))
	}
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
	state := m.monitor.DockerLogsState()
	innerW := m.dockerModalWidth() - 4
	if state.ID == "" {
		body := []string{
			chart.Dim.Render("没有可查看日志的容器"),
			"",
			chart.Dim.Render(strings.Repeat("─", innerW)),
			buttonLine(innerW, nil, []string{"[返回]", "[关闭]"}),
		}
		if len(body) > limit {
			body = body[:limit]
		}
		return body
	}
	header := fmt.Sprintf("日志 %s · %d 行", m.dockerContainerName(state.ID), len(state.Logs.Lines))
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

func (m Model) dockerContainerName(id string) string {
	for _, c := range m.monitor.DockerSnapshot().Containers {
		if c.ID == id && c.Name != "" {
			return c.Name
		}
	}
	if id == "" {
		return "未选择"
	}
	return shortID(id)
}
