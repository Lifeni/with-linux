package app

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/mattn/go-runewidth"

	"github.com/Lifeni/with-linux/internal/chart"
)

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
