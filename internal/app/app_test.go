package app

import (
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/mattn/go-runewidth"

	"github.com/Lifeni/with-linux/internal/caddy"
	"github.com/Lifeni/with-linux/internal/config"
	"github.com/Lifeni/with-linux/internal/docker"
	"github.com/Lifeni/with-linux/internal/meta"
	"github.com/Lifeni/with-linux/internal/monitor"
	"github.com/Lifeni/with-linux/internal/settings"
	"github.com/Lifeni/with-linux/internal/theme"
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "wl-app-test")
	if err != nil {
		panic(err)
	}
	os.Setenv("XDG_CONFIG_HOME", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

var ansiRE = regexp.MustCompile("\x1b\\[[0-9;]*m")

func plain(s string) string { return ansiRE.ReplaceAllString(s, "") }

func plainPage(lines []string) string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		out = append(out, plain(l))
	}
	return strings.Join(out, "\n")
}

func separatorAboveButton(lines []string, label string) bool {
	for i, line := range lines {
		if i == 0 || !strings.Contains(plain(line), label) {
			continue
		}
		return strings.Count(plain(lines[i-1]), "─") >= 4
	}
	return false
}

func TestRenderBaseBuildsContentOnce(t *testing.T) {
	calls := 0
	m := Model{
		width:  80,
		height: 24,
		contentOverride: func() []string {
			calls++
			return []string{"only-line"}
		},
	}
	_ = m.renderBase()
	if calls != 1 {
		t.Fatalf("contentOverride 调用 %d 次, want 1", calls)
	}
}

func newTestModel() Model {
	m := New(meta.Info{Version: "test", Date: "2026-10-20"})
	m.width, m.height = 80, 24
	return m
}

func keyPress(code rune) tea.KeyPressMsg {
	return tea.KeyPressMsg(tea.Key{Code: code, Text: string(code)})
}

func writeConfig(t *testing.T, body string) {
	t.Helper()
	path := config.Path()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func rendered(m Model) []string { return strings.Split(m.render(), "\n") }

func settingsBoxLines(m Model) []string {
	return m.settings.ModalLines(m.modalMaxWidth())
}

func settingsRowIndex(t *testing.T, m Model, text string) int {
	t.Helper()
	for i, l := range settingsBoxLines(m) {
		if strings.Contains(plain(l), text) {
			return i
		}
	}
	t.Fatalf("设置弹窗找不到 %q", text)
	return -1
}

func clickTitleButton(t *testing.T, m Model) Model {
	t.Helper()
	start, end := m.settingsButtonSpan()
	nm, _ := updateModel(m, tea.MouseClickMsg{X: (start + end) / 2, Y: 0, Button: tea.MouseLeft})
	return nm
}

func enterSettings(t *testing.T, m Model) Model {
	t.Helper()
	got := clickTitleButton(t, m)
	if got.modal != modalSettings {
		t.Fatalf("点标题栏设置按钮后 modal = %d, want modalSettings", got.modal)
	}
	return got
}

// clickModalLine 在弹窗可见内容中找包含 text 的行，并在相对 x=dx 处点击。
func clickModalLine(t *testing.T, m Model, text string, dx int) (Model, tea.Cmd) {
	t.Helper()
	r := m.modalRect()
	for i, line := range m.modalWindow() {
		if strings.Contains(plain(line), text) {
			nm, cmd := updateModel(m, tea.MouseClickMsg{X: r.X + dx, Y: r.Y + i, Button: tea.MouseLeft})
			return nm, cmd
		}
	}
	t.Fatalf("弹窗找不到行 %q", text)
	return m, nil
}

// clickModalLabel 点击按钮文字（如 `[保存]`）。
func clickModalLabel(t *testing.T, m Model, label string) (Model, tea.Cmd) {
	t.Helper()
	r := m.modalRect()
	for i, line := range m.modalWindow() {
		plainLine := plain(line)
		idx := strings.Index(plainLine, label)
		if idx < 0 {
			continue
		}
		x := r.X + runewidth.StringWidth(plainLine[:idx]) + 1
		nm, cmd := updateModel(m, tea.MouseClickMsg{X: x, Y: r.Y + i, Button: tea.MouseLeft})
		return nm, cmd
	}
	t.Fatalf("弹窗找不到按钮 %q", label)
	return m, nil
}

func clickOutside(t *testing.T, m Model) Model {
	t.Helper()
	nm, _ := updateModel(m, tea.MouseClickMsg{X: 0, Y: 0, Button: tea.MouseLeft})
	return nm
}

func updateModel(m Model, msg tea.Msg) (Model, tea.Cmd) {
	nm, cmd := m.Update(msg)
	return nm.(Model), cmd
}

func typeText(m Model, text string) Model {
	for _, ch := range []rune(text) {
		if ch == 'q' {
			nm, _ := updateModel(m, keyPress('q'))
			m = nm
			continue
		}
		nm, _ := updateModel(m, keyPress(ch))
		m = nm
	}
	return m
}

func TestNewStartsOnMonitor(t *testing.T) {
	m := newTestModel()
	if m.modal != modalNone {
		t.Fatalf("启动时 modal = %d, want modalNone", m.modal)
	}
	if m.hostname == "" {
		t.Error("主机名为空")
	}
	lines := rendered(m)
	if len(lines) != m.height {
		t.Fatalf("整屏 %d 行, want %d", len(lines), m.height)
	}
	if !strings.Contains(plain(lines[0]), title) || !strings.Contains(plain(lines[0]), "[ 设置 ]") {
		t.Errorf("标题栏 = %q, want 标题与设置按钮", plain(lines[0]))
	}
	if strings.Contains(plain(lines[len(lines)-1]), "[ 设置 ]") {
		t.Errorf("底部状态栏应当已移除：%q", plain(lines[len(lines)-1]))
	}
	page := plainPage(m.monitor.Lines(m.width, m.viewHeight()))
	for _, want := range []string{"CPU", "内存", "磁盘", "网络"} {
		if !strings.Contains(page, want) {
			t.Errorf("主页面少了 %q：\n%s", want, page)
		}
	}
}

func TestTitleButtonLabelsAndClick(t *testing.T) {
	for _, w := range []int{100, 80, 45, 36, 35, 30, 24, 23, 20, 12} {
		m := newTestModel()
		m.width = w
		line := m.renderTitleBar()
		if got := lipgloss.Width(line); got != w {
			t.Fatalf("宽 %d 标题栏宽 = %d", w, got)
		}
		btn := plain(m.settingsButtonText())
		if strings.Contains(btn, "s") || !strings.HasSuffix(plain(line), btn) {
			t.Errorf("宽 %d 标题栏 = %q, 按钮 = %q", w, plain(line), btn)
		}
		start, end := m.settingsButtonSpan()
		if start != w-lipgloss.Width(btn) || end != w {
			t.Errorf("宽 %d 按钮命中区间 = [%d,%d)", w, start, end)
		}
	}
	m := newTestModel()
	got := clickTitleButton(t, m)
	if got.modal != modalSettings {
		t.Fatalf("点标题栏设置后 modal = %d", got.modal)
	}
	if got := clickOutside(t, got); got.modal != modalNone {
		t.Fatalf("点弹窗外侧后 modal = %d", got.modal)
	}
}

func TestPanelExpandsAndReturns(t *testing.T) {
	m := newTestModel()
	x, y, ok := findPanelTitlePoint(m, monitor.PanelCPU)
	if !ok {
		t.Fatal("找不到 CPU 标题行")
	}
	// 先点 CPU 内容区（非标题行）：不应放大。
	cx, cy, ok := findPanelContentPoint(m, monitor.PanelCPU)
	if !ok {
		t.Fatal("找不到 CPU 内容区")
	}
	nm, _ := updateModel(m, tea.MouseClickMsg{X: cx, Y: 1 + cy - m.contentStart(), Button: tea.MouseLeft})
	if got := nm.focusPanel; got != "" {
		t.Fatalf("点内容区就放大了：focus = %q", got)
	}
	nm, _ = updateModel(m, tea.MouseClickMsg{X: x, Y: 1 + y - m.contentStart(), Button: tea.MouseLeft})
	m = nm
	if m.focusPanel != monitor.PanelCPU {
		t.Fatalf("点 CPU 后面板 = %q, want 放大", m.focusPanel)
	}
	if got := len(m.contentLines()); got != m.viewHeight() {
		t.Fatalf("放大后内容 %d 行, want %d", got, m.viewHeight())
	}
	page := plainPage(m.contentLines())
	if !strings.Contains(page, "CPU") {
		t.Fatalf("放大后的 CPU 面板内容不对：\n%s", page)
	}
	if btn := plain(m.settingsButtonText()); !strings.Contains(btn, "返回布局") {
		t.Fatalf("放大时标题栏按钮 = %q", btn)
	}
	m = clickTitleButton(t, m)
	if m.focusPanel != "" || m.modal != modalNone {
		t.Fatalf("点返回后 focus=%q modal=%d", m.focusPanel, m.modal)
	}

	// 再放大内存，点内容区也能返回。
	x, y, ok = findPanelPoint(m, monitor.PanelMem)
	if !ok {
		t.Fatal("找不到内存面板")
	}
	m = scrollContentLineIntoView(m, y)
	nm, _ = updateModel(m, tea.MouseClickMsg{X: x, Y: 1 + y - m.contentStart(), Button: tea.MouseLeft})
	m = nm
	if m.focusPanel != monitor.PanelMem {
		t.Fatalf("点内存后面板 = %q", m.focusPanel)
	}
	nm, _ = updateModel(m, tea.MouseClickMsg{X: 10, Y: 1, Button: tea.MouseLeft})
	if got := nm.focusPanel; got != "" {
		t.Fatalf("放大态点内容后 focus = %q, want 空", got)
	}
}

func TestKeyboardQuitAndEscape(t *testing.T) {
	quitKeys := []tea.KeyPressMsg{
		keyPress('q'), keyPress('Q'),
		tea.KeyPressMsg(tea.Key{Code: 'c', Mod: tea.ModCtrl}),
		tea.KeyPressMsg(tea.Key{Code: tea.KeyEsc}),
	}
	for _, msg := range quitKeys {
		m := newTestModel()
		_, cmd := updateModel(m, msg)
		if cmd == nil {
			t.Fatalf("%v 在主页面没有返回 Cmd", msg)
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Fatalf("%v 在主页面产出 %T", msg, cmd())
		}
	}

	for _, msg := range append(quitKeys[:3], tea.KeyPressMsg(tea.Key{Code: tea.KeyEsc})) {
		m := enterSettings(t, newTestModel())
		nm, cmd := updateModel(m, msg)
		if msg.String() == "esc" {
			if cmd != nil {
				if _, quit := cmd().(tea.QuitMsg); quit {
					t.Fatal("Esc 在弹窗内不应退出应用")
				}
			}
			if nm.modal != modalNone {
				t.Fatalf("Esc 后 modal = %d, want none", nm.modal)
			}
			continue
		}
		if cmd == nil {
			t.Fatalf("%v 在弹窗内没有返回 Cmd", msg)
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Fatalf("%v 在弹窗内产出 %T", msg, cmd())
		}
	}

	m := newTestModel()
	m.focusPanel = monitor.PanelCPU
	nm, _ := updateModel(m, tea.KeyPressMsg(tea.Key{Code: tea.KeyEsc}))
	if nm.focusPanel != "" || nm.modal != modalNone {
		t.Fatalf("Esc 应退出放大态：focus=%q modal=%d", nm.focusPanel, nm.modal)
	}
}

func TestKeyboardShortcutsOpenAndRefresh(t *testing.T) {
	for key, want := range map[rune]modalKind{
		's': modalSettings,
		'd': modalDocker,
		'c': modalCaddy,
	} {
		m := newTestModel()
		nm, _ := updateModel(m, keyPress(key))
		if nm.modal != want {
			t.Errorf("%c 打开 modal = %d, want %d", key, nm.modal, want)
		}
		nm, _ = updateModel(nm, tea.KeyPressMsg(tea.Key{Code: tea.KeyEsc}))
		if nm.modal != modalNone {
			t.Errorf("%c 打开的弹窗未能用 Esc 关闭：%d", key, nm.modal)
		}
	}

	m := newTestModel()
	if _, cmd := updateModel(m, keyPress('r')); cmd == nil {
		t.Fatal("r 在主页应触发刷新")
	}
}

func TestKeyboardSelectsDockerContainer(t *testing.T) {
	f := newFakeServices(t)
	m := primeDocker(t, fakeModel(t, f))
	nm, cmd := updateModel(m, keyPress('d'))
	m = runCmd(t, nm, cmd)
	if m.modal != modalDocker {
		t.Fatalf("d 没有打开 Docker：%d", m.modal)
	}
	if c, ok := m.dockerSelected(); !ok || c.ID != "c1" {
		t.Fatalf("首次打开应自动选中第一项 web，got %+v/%v", c, ok)
	}
	nm, _ = updateModel(m, tea.KeyPressMsg(tea.Key{Code: tea.KeyDown}))
	if c, ok := nm.dockerSelected(); !ok || c.ID != "c2" {
		t.Fatalf("Down 后选中 = %+v/%v, want c2", c, ok)
	}
	nm, _ = updateModel(nm, tea.KeyPressMsg(tea.Key{Code: tea.KeyPgUp}))
	if c, ok := nm.dockerSelected(); !ok || c.ID != "c1" {
		t.Fatalf("PgUp 后选中 = %+v/%v, want c1", c, ok)
	}
	nm, _ = updateModel(nm, tea.KeyPressMsg(tea.Key{Code: tea.KeyPgDown}))
	if c, ok := nm.dockerSelected(); !ok || c.ID != "c2" {
		t.Fatalf("PgDown 后选中 = %+v/%v, want c2", c, ok)
	}
	nm, _ = updateModel(nm, tea.KeyPressMsg(tea.Key{Code: tea.KeyHome}))
	if c, ok := nm.dockerSelected(); !ok || c.ID != "c1" {
		t.Fatalf("Home 后选中 = %+v/%v, want c1", c, ok)
	}
	nm, _ = updateModel(nm, tea.KeyPressMsg(tea.Key{Code: tea.KeyEnd}))
	if c, ok := nm.dockerSelected(); !ok || c.ID != "c2" {
		t.Fatalf("End 后选中 = %+v/%v, want c2", c, ok)
	}
}

func syntheticTitleBase() [fieldCount]string {
	base := [fieldCount]string{}
	base[fieldProg] = title
	base[fieldHost] = "host"
	base[fieldUptime] = "已运行 22d3h"
	base[fieldTime] = "15:04:05"
	return base
}

func TestTitleFieldsDegradeKeepingClock(t *testing.T) {
	base := syntheticTitleBase()
	left, right := titleFields(base, 200)
	for _, want := range []string{title, "host", "已运行 22d3h"} {
		if !strings.Contains(plain(left), want) {
			t.Errorf("宽度充足时左侧 = %q, want %q", plain(left), want)
		}
	}
	if !strings.Contains(plain(right), "15:04:05") {
		t.Errorf("宽度充足时右侧 = %q, want 时钟", plain(right))
	}
	if l, r := titleFields(base, 12); strings.Contains(plain(l), title) || !strings.Contains(plain(r), "15:04:05") {
		t.Errorf("avail=12 时 = (%q,%q), 时钟应保留", plain(l), plain(r))
	}
	if l, r := titleFields(base, 0); l != "" || r != "" {
		t.Errorf("avail=0 时 = (%q,%q), want 空", plain(l), plain(r))
	}
}

func TestSettingsModalEditSaveAndCancel(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := enterSettings(t, newTestModel())

	nm, _ := clickModalLine(t, m, "OpenCode Key", 20)
	m = nm
	if !m.settings.Editing() {
		t.Fatal("点 key 行未进入编辑")
	}
	m = typeText(m, "oc_sk_fake_key_for_tests_0123")
	if !strings.Contains(plainPage(m.modalWindow()), "oc_sk_fake") {
		t.Fatal("输入未进入编辑框")
	}
	nm, cmd := clickModalLabel(t, m, "[保存]")
	m = nm
	if cmd == nil {
		t.Fatal("保存按钮没有返回 Cmd")
	}
	saved := cmd()
	if _, ok := saved.(settings.SavedMsg); !ok {
		t.Fatalf("保存产出 %T, want SavedMsg", saved)
	}
	nm, _ = updateModel(m, saved)
	m = nm
	if m.settings.Editing() {
		t.Fatal("保存后仍在编辑")
	}
	if raw, err := os.ReadFile(config.Path()); err != nil || !strings.Contains(string(raw), "oc_sk_fake_key_for_tests_0123") {
		t.Fatalf("配置未写回：%v %s", err, raw)
	}

	m = clickOutside(t, m)
	if m.modal != modalNone {
		t.Fatalf("保存后点外侧未关闭：%d", m.modal)
	}

	// 取消按钮
	m = enterSettings(t, newTestModel())
	nm, _ = clickModalLine(t, m, "OpenCode Key", 20)
	m = nm
	m = typeText(m, "x")
	nm, _ = clickModalLabel(t, m, "[取消]")
	m = nm
	if m.settings.Editing() {
		t.Fatal("取消按钮未退出编辑")
	}
	if line := plain(settingsBoxLines(m)[settingsRowIndex(t, m, "OpenCode Key")]); strings.Contains(line, "x") && !strings.Contains(line, "fake") {
		t.Fatalf("取消未还原输入：%q", line)
	}
}

func TestSettingsEditingKeyboardBehavior(t *testing.T) {
	m := enterSettings(t, newTestModel())
	nm, _ := clickModalLine(t, m, "OpenCode Key", 20)
	m = nm
	if !m.settings.Editing() {
		t.Fatal("未进入编辑")
	}
	// Enter 不保存；q 是文本；Esc 直接关闭整个弹窗。
	nm, _ = updateModel(m, tea.KeyPressMsg(tea.Key{Code: tea.KeyEnter}))
	m = nm
	nm, _ = updateModel(m, keyPress('q'))
	m = nm
	if !m.settings.Editing() {
		t.Fatal("Enter 或 q 意外退出编辑态")
	}
	if m.modal != modalSettings {
		t.Fatalf("q 在输入框里触发了模态变化：%d", m.modal)
	}
	nm, _ = updateModel(m, tea.KeyPressMsg(tea.Key{Code: tea.KeyEsc}))
	if nm.modal != modalNone {
		t.Fatalf("Esc 未关闭设置弹窗：%d", nm.modal)
	}
}

func TestSettingsSaveShowsProviderPanel(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := enterSettings(t, newTestModel())
	nm, _ := clickModalLine(t, m, "OpenCode Key", 20)
	m = nm
	m = typeText(m, "oc_sk_fake_key_for_tests_0123")
	nm, cmd := clickModalLabel(t, m, "[保存]")
	m = nm
	if cmd != nil {
		nm, _ := updateModel(m, cmd())
		m = nm
	}
	m = clickOutside(t, m)
	page := plainPage(m.monitor.Lines(100, 26))
	if !strings.Contains(page, "OpenCode") {
		t.Errorf("保存 key 后没有 OpenCode 面板：\n%s", page)
	}
	if strings.Contains(page, "Command Code") {
		t.Errorf("未填 Command Code key，却出现了它的面板：\n%s", page)
	}
}

func clickPanelToggle(t *testing.T, m Model, label string) (Model, tea.Cmd) {
	t.Helper()
	r := m.modalRect()
	for i, line := range m.modalWindow() {
		text := plain(line)
		if !strings.Contains(text, label) {
			continue
		}
		idx := strings.Index(text, "[✓]")
		if idx < 0 {
			idx = strings.Index(text, "[ ]")
		}
		if idx < 0 {
			continue
		}
		x := r.X + runewidth.StringWidth(text[:idx]) + 1
		return updateModel(m, tea.MouseClickMsg{X: x, Y: r.Y + i, Button: tea.MouseLeft})
	}
	t.Fatalf("设置弹窗找不到面板开关 %q", label)
	return m, nil
}

func TestSettingsSwitchesAllPanels(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := enterSettings(t, newTestModel())
	nm, cmd := clickPanelToggle(t, m, "CPU")
	m = nm
	if cmd == nil {
		t.Fatal("点 CPU 开关未产出消息")
	}
	if _, ok := cmd().(settings.TogglesChangedMsg); !ok {
		t.Fatalf("Cmd 产出 %T, want TogglesChangedMsg", cmd())
	}
	m, _ = updateModel(m, cmd())
	m, _ = updateModel(m, tea.KeyPressMsg(tea.Key{Code: tea.KeyEsc}))
	if got := m.monitor.PanelVisible(monitor.PanelCPU); got {
		t.Fatal("关闭 CPU 后监视页仍标记 CPU 可见")
	}
	page := plainPage(m.monitor.Lines(100, 26))
	if strings.Contains(page, "CPU") {
		t.Fatalf("关闭 CPU 后主页面仍在渲染 CPU：\n%s", page)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ShowCPU == nil || *cfg.ShowCPU {
		t.Fatalf("配置 showCPU = %v, want 显式 false", cfg.ShowCPU)
	}
}

func TestModalCentersAndDims(t *testing.T) {
	m := newTestModel()
	m.height = 34
	m.contentOverride = func() []string {
		lines := make([]string, m.viewHeight())
		for i := range lines {
			lines[i] = fmt.Sprintf("背景行 %02d", i)
		}
		return lines
	}
	m = enterSettings(t, m)
	lines := rendered(m)
	if !strings.Contains(plainPage(lines), "背景行 00") {
		t.Fatalf("弹窗打开后底层内容丢了")
	}
	r := m.modalRect()
	if r.W > 72 {
		t.Errorf("设置弹窗宽 = %d, want <=72", r.W)
	}
	if wantX := (m.width - r.W) / 2; r.X != wantX {
		t.Errorf("弹窗 X = %d, want %d", r.X, wantX)
	}
	if wantY := (m.height - r.H) / 2; r.Y != wantY {
		t.Errorf("弹窗 Y = %d, want %d", r.Y, wantY)
	}
	if !strings.Contains(plain(lines[r.Y]), "╭") || !strings.Contains(plain(lines[r.Y+2]), "设置") {
		t.Errorf("弹窗位置/标题不对：%q / %q", plain(lines[r.Y]), plain(lines[r.Y+2]))
	}
	for i, line := range lines {
		if w := lipgloss.Width(line); w > m.width {
			t.Fatalf("第 %d 行宽 %d 超宽", i, w)
		}
	}
}

func TestSettingsModalFooterInsideFrame(t *testing.T) {
	m := enterSettings(t, newTestModel())
	for _, editing := range []bool{false, true} {
		lines := m.modalContent()
		if editing {
			nm, _ := clickModalLine(t, m, "OpenCode Key", 20)
			m = nm
			lines = m.modalContent()
		}
		if len(lines) < 3 {
			t.Fatalf("弹窗内容只有 %d 行", len(lines))
		}
		want := "[关闭]"
		if editing {
			want = "[保存]"
		}
		footer := -1
		for i, line := range lines {
			if strings.Contains(plain(line), want) {
				footer = i
			}
		}
		if footer < 0 {
			t.Fatalf("找不到 %s", want)
		}
		if footer >= len(lines)-1 {
			t.Fatalf("%s 落在底边框之后：第 %d/%d 行", want, footer, len(lines))
		}
		if footer == 0 || strings.Count(plain(lines[footer-1]), "─") < 4 {
			t.Fatalf("%s 上方缺少分隔线：%q", want, plain(lines[footer-1]))
		}
		if got := plain(lines[footer]); !strings.HasPrefix(got, "│") || !strings.HasSuffix(got, "│") {
			for i, line := range lines {
				t.Logf("line %d w=%d %q", i, lipgloss.Width(plain(line)), plain(line))
			}
			t.Fatalf("按钮行不在线框内：%q", got)
		}
		if got := plain(lines[len(lines)-1]); !strings.HasPrefix(got, "╰") || !strings.HasSuffix(got, "╯") {
			t.Fatalf("最后一行不是底边框：%q", got)
		}
	}
}

func TestButtonLineSpreadsEndToEnd(t *testing.T) {
	for _, tc := range []struct {
		width int
		left  []string
		right []string
	}{
		{40, []string{"[保存]"}, []string{"[取消]"}},
		{78, []string{"[停止]", "[重启]", "[日志]"}, []string{"[刷新]", "[关闭]"}},
	} {
		line := plain(buttonLine(tc.width, tc.left, tc.right))
		if got := lipgloss.Width(line); got != tc.width {
			t.Errorf("按钮行宽 = %d, want %d：%q", got, tc.width, line)
		}
		if !strings.HasPrefix(line, tc.left[0]) {
			t.Errorf("首个按钮没有贴左：%q", line)
		}
		last := tc.right[len(tc.right)-1]
		if !strings.HasSuffix(line, last) {
			t.Errorf("末个按钮没有贴右：%q", line)
		}
	}
}

func TestSettingsModalWheelScroll(t *testing.T) {
	m := enterSettings(t, newTestModel())
	m.height = 8
	if got := m.maxModalScroll(); got <= 0 {
		t.Fatalf("maxModalScroll = %d, want >0", got)
	}
	r := m.modalRect()
	nm, _ := updateModel(m, tea.MouseWheelMsg{X: r.X + 1, Y: r.Y + 1, Button: tea.MouseWheelDown})
	m = nm
	if m.modalScroll <= 0 {
		t.Fatal("滚轮没有滚动弹窗")
	}
	nm, _ = updateModel(m, tea.MouseWheelMsg{X: r.X + 1, Y: r.Y + 1, Button: tea.MouseWheelUp})
	if got := nm.modalScroll; got != 0 {
		t.Fatalf("上滚后 modalScroll = %d", got)
	}
	nm, _ = updateModel(m, tea.KeyPressMsg(tea.Key{Code: tea.KeyPgDown}))
	if nm.modalScroll <= 0 {
		t.Fatal("PgDn 没有滚动弹窗")
	}
	nm, _ = updateModel(nm, tea.KeyPressMsg(tea.Key{Code: tea.KeyHome}))
	if nm.modalScroll != 0 {
		t.Fatalf("Home 后 modalScroll = %d", nm.modalScroll)
	}
}

func TestMonitorWheelAndResize(t *testing.T) {
	m := newTestModel()
	m.contentOverride = func() []string {
		lines := make([]string, 0, 40)
		for i := 1; i <= 40; i++ {
			lines = append(lines, fmt.Sprintf("第 %02d 行", i))
		}
		return lines
	}
	nm, _ := updateModel(m, tea.MouseWheelMsg{X: 5, Y: 5, Button: tea.MouseWheelDown})
	if got := nm.scroll; got != 1 {
		t.Fatalf("滚轮后 scroll = %d", got)
	}
	nm, _ = updateModel(nm, tea.KeyPressMsg(tea.Key{Code: tea.KeyDown}))
	if got := nm.scroll; got != 2 {
		t.Fatalf("Down 后 scroll = %d", got)
	}
	nm, _ = updateModel(nm, tea.KeyPressMsg(tea.Key{Code: tea.KeyPgDown}))
	if got := nm.scroll; got <= 2 {
		t.Fatalf("PgDn 后 scroll = %d", got)
	}
	nm, _ = updateModel(nm, tea.KeyPressMsg(tea.Key{Code: tea.KeyHome}))
	if got := nm.scroll; got != 0 {
		t.Fatalf("Home 后 scroll = %d", got)
	}
	nm, _ = updateModel(nm, tea.WindowSizeMsg{Width: 80, Height: 28})
	if got := nm; got.scroll > got.maxScroll() {
		t.Fatalf("resize 后 scroll 超界")
	}
}

func TestWheelOverDockerCardScrollsCard(t *testing.T) {
	f := newFakeServices(t)
	m := primeDocker(t, fakeModel(t, f))
	m.width, m.height = 120, 15

	x, y, ok := findPanelPoint(m, monitor.PanelDocker)
	if !ok {
		t.Fatal("找不到 Docker 卡片")
	}
	before := plainPage(m.contentLines())
	screenY := 1 + y - m.contentStart()
	nm, _ := updateModel(m, tea.MouseWheelMsg{X: x, Y: screenY, Button: tea.MouseWheelDown})
	after := plainPage(nm.contentLines())
	if before == after {
		t.Fatalf("滚轮落在 Docker 卡内没有滚动卡内列表：\n%s", after)
	}
	if nm.scroll != 0 {
		t.Fatalf("滚轮落在 Docker 卡内时页面也被滚动了：%d", nm.scroll)
	}
}

func TestNoWrapAtAnyWidth(t *testing.T) {
	for _, w := range []int{10, 12, 20, 30, 59, 80, 100, 120, 200} {
		m := newTestModel()
		m.width = w
		for _, h := range []int{8, 24, 30} {
			m.height = h
			for i, line := range rendered(m) {
				if got := lipgloss.Width(line); got > w {
					t.Fatalf("%dx%d 第 %d 行宽 %d 超宽：%q", w, h, i, got, plain(line))
				}
			}
		}
	}
	m := enterSettings(t, newTestModel())
	for i, line := range rendered(m) {
		if got := lipgloss.Width(line); got > m.width {
			t.Fatalf("弹窗第 %d 行宽 %d 超宽", i, got)
		}
	}
}

type fakeServices struct {
	svc               monitor.Services
	starts            atomic.Int32
	stops             atomic.Int32
	restarts          atomic.Int32
	mu                sync.Mutex
	caddy             []string
	reload            int
	dockerContainers  []fakeDockerContainer
	dockerActions     []string
	dockerLogRequests []string
	dockerLogs        map[string]string
}

type fakeDockerContainer struct {
	ID     string
	Name   string
	Image  string
	State  string
	Status string
}

type fakeDockerListEntry struct {
	ID     string   `json:"Id"`
	Names  []string `json:"Names"`
	Image  string   `json:"Image"`
	State  string   `json:"State"`
	Status string   `json:"Status"`
}

func (f *fakeServices) setDockerContainers(containers ...fakeDockerContainer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dockerContainers = append([]fakeDockerContainer(nil), containers...)
}

func (f *fakeServices) setDockerLogs(id, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dockerLogs == nil {
		f.dockerLogs = make(map[string]string)
	}
	f.dockerLogs[id] = body
}

func (f *fakeServices) dockerActionLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.dockerActions...)
}

func (f *fakeServices) dockerLogLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.dockerLogRequests...)
}

func (f *fakeServices) countCaddyCalls(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, call := range f.caddy {
		if strings.HasPrefix(call, prefix) {
			n++
		}
	}
	return n
}

func newFakeServices(t *testing.T) *fakeServices {
	t.Helper()
	f := &fakeServices{
		dockerContainers: []fakeDockerContainer{
			{ID: "c1", Name: "web", Image: "img/web", State: "running", Status: "Up 2 hours (healthy)"},
			{ID: "c2", Name: "api", Image: "img/api", State: "exited", Status: "Exited (0) 1 hour ago"},
		},
		dockerLogs: make(map[string]string),
	}
	var initialLogs strings.Builder
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&initialLogs, "filler log %02d\n", i)
	}
	initialLogs.WriteString("line one\nline two\nERROR boom\n")
	f.dockerLogs["c1"] = initialLogs.String()
	statsJSON := `{
		"cpu_stats":{"cpu_usage":{"total_usage":1000000000},"system_cpu_usage":10000000000,"online_cpus":8},
		"memory_stats":{"usage":300,"limit":1000,"stats":{"inactive_file":100}},
		"pids_stats":{"current":5},
		"networks":{"eth0":{"rx_bytes":100,"tx_bytes":200}},
		"blkio_stats":{"io_service_bytes_recursive":[{"op":"read","value":300},{"op":"write","value":400}]}
	}`

	socket := filepath.Join(t.TempDir(), "docker.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	dmux := http.NewServeMux()
	dmux.HandleFunc("/version", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ApiVersion":"1.56"}`))
	})
	dmux.HandleFunc("/v1.56/containers/json", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		containers := append([]fakeDockerContainer(nil), f.dockerContainers...)
		f.mu.Unlock()
		entries := make([]fakeDockerListEntry, 0, len(containers))
		for _, c := range containers {
			entries = append(entries, fakeDockerListEntry{
				ID:     c.ID,
				Names:  []string{"/" + c.Name},
				Image:  c.Image,
				State:  c.State,
				Status: c.Status,
			})
		}
		_ = json.NewEncoder(w).Encode(entries)
	})
	dmux.HandleFunc("/v1.56/containers/", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/v1.56/containers/")
		parts := strings.Split(rest, "/")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			http.NotFound(w, r)
			return
		}
		id, op := parts[0], parts[1]
		switch op {
		case "stats":
			_, _ = w.Write([]byte(statsJSON))
		case "json":
			_, _ = w.Write([]byte(`{"Config":{"Tty":true}}`))
		case "logs":
			f.mu.Lock()
			body, ok := f.dockerLogs[id]
			f.dockerLogRequests = append(f.dockerLogRequests, id)
			f.mu.Unlock()
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(body))
		case "start", "stop", "restart":
			switch op {
			case "start":
				f.starts.Add(1)
			case "stop":
				f.stops.Add(1)
			case "restart":
				f.restarts.Add(1)
			}
			f.mu.Lock()
			f.dockerActions = append(f.dockerActions, id+":"+op)
			f.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	})
	dserver := &http.Server{Handler: dmux}
	go func() { _ = dserver.Serve(ln) }()
	t.Cleanup(func() { _ = dserver.Close() })
	f.svc.Docker = docker.NewCollectorWithClient(docker.NewClientAt(socket))

	cmux := http.NewServeMux()
	cmux.HandleFunc("/config/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"apps":{"http":{"servers":{"srv0":{"routes":[
			{"match":[{"host":["a.example","b.example"]}],"handle":[{"handler":"reverse_proxy"}]},
			{"match":[{"host":["c.example"]}],"handle":[{"handler":"file_server"}]}
		]}}}}}`))
	})
	cmux.HandleFunc("/reverse_proxy/upstreams", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[
			{"address":"app:3000","num_requests":3,"fails":0},
			{"address":"app:3001","num_requests":2,"fails":0}
		]`))
	})
	csrv := httptest.NewServer(cmux)
	t.Cleanup(csrv.Close)
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		f.mu.Lock()
		f.caddy = append(f.caddy, name+" "+strings.Join(args, " "))
		f.mu.Unlock()
		if name == "systemctl" {
			return []byte("ActiveState=active\nSubState=running\nNRestarts=0\n"), nil
		}
		f.reload++
		return []byte("ok"), nil
	}
	configPath := filepath.Join(t.TempDir(), "Caddyfile")
	var configBody strings.Builder
	configBody.WriteString("example.com {\n\treverse_proxy 127.0.0.1:8080\n}\n")
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&configBody, "# filler %02d\n", i+1)
	}
	if err := os.WriteFile(configPath, []byte(configBody.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	f.svc.Caddy = caddy.NewClientWithOptions(csrv.URL, configPath, "caddy", csrv.Client(), run)
	return f
}

func fakeModel(t *testing.T, f *fakeServices) Model {
	t.Helper()
	m := NewWithServices(meta.Info{Version: "test", Date: "2026-10-20"}, f.svc)
	m.width, m.height = 120, 30
	return m
}

func primeDocker(t *testing.T, m Model) Model {
	t.Helper()
	mm, cmd := m.monitor.RefreshDockerNow()
	m.monitor = mm
	if cmd == nil {
		t.Fatal("Docker 刷新没有命令")
	}
	nm, _ := updateModel(m, cmd())
	return nm
}

func openDockerModal(t *testing.T, f *fakeServices) Model {
	t.Helper()
	m := primeDocker(t, fakeModel(t, f))
	nm, cmd := updateModel(m, keyPress('d'))
	return runCmd(t, nm, cmd)
}

func refreshDockerSnapshot(t *testing.T, m Model) Model {
	t.Helper()
	mm, cmd := m.monitor.RefreshDockerNow()
	m.monitor = mm
	if cmd == nil {
		t.Fatal("Docker 刷新没有命令")
	}
	return runCmdOnce(t, m, cmd)
}

func clickDockerListRow(t *testing.T, m Model, row int) Model {
	t.Helper()
	r := m.modalRect()
	nm, _ := updateModel(m, tea.MouseClickMsg{X: r.X + 10, Y: r.Y + 4 + row, Button: tea.MouseLeft})
	return nm
}

func primeCaddy(t *testing.T, m Model) Model {
	t.Helper()
	mm, cmd := m.monitor.RefreshCaddyNow()
	m.monitor = mm
	if cmd == nil {
		t.Fatal("Caddy 刷新没有命令")
	}
	nm, _ := updateModel(m, cmd())
	return nm
}

func runCmd(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	for i := 0; i < 3 && cmd != nil; i++ {
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, sub := range batch {
				if sub == nil {
					continue
				}
				nm, _ := updateModel(m, sub())
				m = nm
			}
			cmd = nil
			continue
		}
		nm, next := updateModel(m, msg)
		m = nm
		cmd = next
	}
	return m
}

// runCmdOnce 执行一个命令，并把 tea.Batch 中的子命令各执行一次。
// 测试里不能像 Program 那样递归追 tick，否则每秒采样会形成无限命令链。
func runCmdOnce(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	if cmd == nil {
		return m
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, sub := range batch {
			nm, _ := updateModel(m, sub())
			m = nm
		}
		return m
	}
	nm, _ := updateModel(m, msg)
	return nm
}

func findPanelPoint(m Model, id string) (int, int, bool) {
	layoutH := m.contentLayoutHeight()
	for y := 0; y < layoutH; y++ {
		for x := 0; x < m.width; x++ {
			if m.monitor.HitPanel(x, y, m.width, layoutH) == id {
				return x, y, true
			}
		}
	}
	return 0, 0, false
}

// findPanelTitlePoint 返回面板最上面一行（标题线框）的命中点。
func findPanelTitlePoint(m Model, id string) (int, int, bool) {
	layoutH := m.contentLayoutHeight()
	for y := 0; y < layoutH; y++ {
		for x := 0; x < m.width; x++ {
			if m.monitor.HitPanelTitle(x, y, m.width, layoutH) == id {
				return x, y, true
			}
		}
	}
	return 0, 0, false
}

// findPanelContentPoint 返回面板内部（非标题行）的命中点。
func findPanelContentPoint(m Model, id string) (int, int, bool) {
	layoutH := m.contentLayoutHeight()
	for y := 0; y < layoutH; y++ {
		for x := 0; x < m.width; x++ {
			if m.monitor.HitPanel(x, y, m.width, layoutH) == id &&
				m.monitor.HitPanelTitle(x, y, m.width, layoutH) != id {
				return x, y, true
			}
		}
	}
	return 0, 0, false
}

func findDividerPoint(m Model) (int, int, bool) {
	layoutH := m.contentLayoutHeight()
	for y := 0; y < layoutH; y++ {
		for x := 0; x < m.width; x++ {
			if _, ok := m.monitor.HitDivider(x, y, m.width, layoutH); ok {
				return x, y, true
			}
		}
	}
	return 0, 0, false
}

// scrollContentLineIntoView 把完整内容里的某一行滚进当前视口，返回页面模型。
func scrollContentLineIntoView(m Model, y int) Model {
	if y < m.contentStart() {
		m.scroll = clamp(y, 0, m.maxScroll())
	}
	if y >= m.contentStart()+m.viewHeight() {
		m.scroll = clamp(y-m.viewHeight()+1, 0, m.maxScroll())
	}
	return m
}

func TestDividerDragViaMouse(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := newTestModel()
	m.width, m.height = 160, 40
	x, y, ok := findDividerPoint(m)
	if !ok {
		t.Fatal("宽屏没有可拖动分隔线")
	}
	before := plainPage(m.monitor.Lines(m.width, m.viewHeight()))
	nm, _ := updateModel(m, tea.MouseClickMsg{X: x, Y: 1 + y, Button: tea.MouseLeft})
	if !nm.dragging {
		t.Fatal("按住分隔线没有进入拖动态")
	}
	if nm.modal != modalNone || nm.focusPanel != "" {
		t.Fatalf("拖动误触了弹窗/放大：modal=%d focus=%q", nm.modal, nm.focusPanel)
	}
	nm, _ = updateModel(nm, tea.MouseMotionMsg{X: x + 4, Y: 1 + y + 5, Button: tea.MouseLeft})
	after := plainPage(nm.monitor.Lines(nm.width, nm.viewHeight()))
	if before == after {
		t.Fatal("鼠标移动没有改变面板尺寸")
	}
	nm, _ = updateModel(nm, tea.MouseReleaseMsg{X: x + 4, Y: 1 + y + 5, Button: tea.MouseLeft})
	if nm.dragging {
		t.Fatal("松开鼠标后仍在拖动态")
	}
	if got := plainPage(nm.monitor.Lines(nm.width, nm.viewHeight())); got != after {
		t.Fatal("松开鼠标后布局没有停在拖动结果")
	}
}

func TestDividerDragPersistsLayoutAcrossRestart(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := newTestModel()
	m.width, m.height = 160, 40
	x, y, ok := findDividerPoint(m)
	if !ok {
		t.Fatal("宽屏没有可拖动分隔线")
	}
	nm, _ := updateModel(m, tea.MouseClickMsg{X: x, Y: 1 + y, Button: tea.MouseLeft})
	if !nm.dragging {
		t.Fatal("按住分隔线没有进入拖动态")
	}
	nm, _ = updateModel(nm, tea.MouseMotionMsg{X: x + 24, Y: 1 + y + 5, Button: tea.MouseLeft})
	nm, _ = updateModel(nm, tea.MouseReleaseMsg{X: x + 24, Y: 1 + y + 5, Button: tea.MouseLeft})

	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.LayoutShares) == 0 {
		t.Fatal("拖动结束后没有写回 layoutShares")
	}

	restarted := New(meta.Info{Version: "test"})
	restarted.width, restarted.height = m.width, m.height
	got := restarted.monitor.LayoutShares()
	for key, values := range cfg.LayoutShares {
		if len(got[key]) != len(values) {
			t.Fatalf("重启后 %s = %v, want %v", key, got[key], values)
		}
		for i := range values {
			if got[key][i] != values[i] {
				t.Fatalf("重启后 %s = %v, want %v", key, got[key], values)
			}
		}
	}
}

func TestDividerClickWithoutMotionDoesNotPersist(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := newTestModel()
	m.width, m.height = 160, 40
	x, y, ok := findDividerPoint(m)
	if !ok {
		t.Fatal("宽屏没有可拖动分隔线")
	}
	nm, _ := updateModel(m, tea.MouseClickMsg{X: x, Y: 1 + y, Button: tea.MouseLeft})
	if !nm.dragging {
		t.Fatal("按住分隔线没有进入拖动态")
	}
	nm, _ = updateModel(nm, tea.MouseReleaseMsg{X: x, Y: 1 + y, Button: tea.MouseLeft})
	if nm.dragging {
		t.Fatal("松开鼠标后仍在拖动态")
	}
	if _, err := config.Load(); !config.IsMissing(err) {
		t.Fatalf("没有移动的分隔线点击不应写配置，Load err = %v", err)
	}
}

func TestWindowResizePersistsDraggedLayout(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := newTestModel()
	m.width, m.height = 160, 40
	x, y, ok := findDividerPoint(m)
	if !ok {
		t.Fatal("宽屏没有可拖动分隔线")
	}
	nm, _ := updateModel(m, tea.MouseClickMsg{X: x, Y: 1 + y, Button: tea.MouseLeft})
	if !nm.dragging {
		t.Fatal("按住分隔线没有进入拖动态")
	}
	nm, _ = updateModel(nm, tea.MouseMotionMsg{X: x + 18, Y: 1 + y + 5, Button: tea.MouseLeft})
	nm, _ = updateModel(nm, tea.WindowSizeMsg{Width: 150, Height: 38})
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.LayoutShares) == 0 {
		t.Fatal("拖动被 resize 收尾时没有写回 layoutShares")
	}
}

func TestStartupRestoresSavedLayoutShares(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	writeConfig(t, `{"layoutShares":{"wide.main":[110,50]}}`)
	m := New(meta.Info{Version: "test"})
	m.width, m.height = 160, 40
	got := m.monitor.LayoutShares()["wide.main"]
	if len(got) != 2 || got[0] != 110 || got[1] != 50 {
		t.Fatalf("启动恢复 wide.main = %v, want [110 50]", got)
	}
}

func TestDividerDragDisabledInModal(t *testing.T) {
	m := newTestModel()
	m.width, m.height = 160, 40
	m = m.openSettings()
	x, y, ok := findDividerPoint(m)
	if !ok {
		t.Fatal("宽屏没有可拖动分隔线")
	}
	nm, _ := updateModel(m, tea.MouseClickMsg{X: x, Y: 1 + y, Button: tea.MouseLeft})
	if nm.dragging {
		t.Fatal("弹窗打开时仍从背景分隔线进入拖动态")
	}
}

func TestDividerDragDisabledInFocus(t *testing.T) {
	m := newTestModel()
	m.width, m.height = 160, 40
	x, y, ok := findPanelTitlePoint(m, monitor.PanelCPU)
	if !ok {
		t.Fatal("找不到 CPU 标题行")
	}
	nm, _ := updateModel(m, tea.MouseClickMsg{X: x, Y: 1 + y, Button: tea.MouseLeft})
	if nm.focusPanel != monitor.PanelCPU {
		t.Fatalf("点击 CPU 标题后 focusPanel = %q", nm.focusPanel)
	}
	divX, divY, ok := findDividerPoint(nm)
	if !ok {
		t.Fatal("宽屏没有可拖动分隔线")
	}
	nm, _ = updateModel(nm, tea.MouseClickMsg{X: divX, Y: 1 + divY, Button: tea.MouseLeft})
	if nm.dragging {
		t.Fatal("放大态仍从背景分隔线进入拖动态")
	}
	if nm.focusPanel != "" {
		t.Fatalf("放大态点击内容没有返回布局：focusPanel = %q", nm.focusPanel)
	}
}

func TestWindowResizeEndsDividerDrag(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := newTestModel()
	m.width, m.height = 160, 40
	x, y, ok := findDividerPoint(m)
	if !ok {
		t.Fatal("宽屏没有可拖动分隔线")
	}
	nm, _ := updateModel(m, tea.MouseClickMsg{X: x, Y: 1 + y, Button: tea.MouseLeft})
	if !nm.dragging {
		t.Fatal("按住分隔线没有进入拖动态")
	}
	if !strings.Contains(strings.Join(nm.monitor.Lines(nm.width, nm.viewHeight()), "\n"), "48;5;68") {
		t.Fatal("拖动中的分隔线没有高亮")
	}
	nm, _ = updateModel(nm, tea.MouseMotionMsg{X: x + 6, Y: 1 + y, Button: tea.MouseLeft})
	nm, _ = updateModel(nm, tea.WindowSizeMsg{Width: 150, Height: 38})
	if nm.dragging {
		t.Fatal("窗口 resize 后仍在拖动态")
	}
	if strings.Contains(strings.Join(nm.monitor.Lines(nm.width, nm.viewHeight()), "\n"), "48;5;68") {
		t.Fatal("窗口 resize 后拖动高亮没有清除")
	}
	nm, _ = updateModel(nm, tea.MouseReleaseMsg{X: x + 6, Y: 1 + y, Button: tea.MouseLeft})
	if nm.dragging {
		t.Fatal("resize 收尾后松开鼠标又进入了拖动态")
	}
}

func TestDockerModalButtonsAndLogs(t *testing.T) {
	f := newFakeServices(t)
	m := primeDocker(t, primeCaddy(t, fakeModel(t, f)))
	x, y, ok := findPanelPoint(m, monitor.PanelDocker)
	if !ok {
		t.Fatal("找不到 Docker 面板")
	}
	nm, _ := updateModel(m, tea.MouseClickMsg{X: x, Y: 1 + y - m.contentStart(), Button: tea.MouseLeft})
	m = nm
	if m.modal != modalDocker {
		t.Fatalf("点 Docker 卡片后 modal = %d", m.modal)
	}
	page := plainPage(m.modalWindow())
	for _, want := range []string{
		"Docker 管理", "web", "api", "UP", "EXIT",
		"200B / 1000B (20%)", "网络", "块 I/O", "PIDs",
		"[停止]", "[重启]", "[日志]", "[关闭]",
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("Docker 弹窗缺少 %q：\n%s", want, page)
		}
	}
	if !separatorAboveButton(m.modalWindow(), "[关闭]") {
		t.Fatal("Docker 按钮上方缺少分隔线")
	}
	rightEdges := map[string]int{}
	for _, field := range []struct {
		label string
		value string
	}{
		{"CPU", "[--]"},
		{"内存", "200B / 1000B (20%)"},
		{"网络", "↓100B ↑200B"},
		{"块 I/O", "读300B 写400B"},
		{"PIDs", "5"},
	} {
		for _, line := range m.modalWindow() {
			text := plain(line)
			if !strings.Contains(text, field.label) || !strings.Contains(text, field.value) {
				continue
			}
			text = strings.TrimRight(strings.TrimSuffix(text, "│"), " ")
			rightEdges[field.label] = lipgloss.Width(text)
			break
		}
	}
	if len(rightEdges) != 5 {
		t.Fatalf("没有找到全部 Docker 详情字段：%v\n%s", rightEdges, page)
	}
	wantRight := rightEdges["内存"]
	for label, right := range rightEdges {
		if right != wantRight {
			t.Errorf("Docker 详情 %s 值右边界 = %d, want %d（%v）", label, right, wantRight, rightEdges)
		}
	}
	for _, line := range m.modalWindow() {
		text := plain(line)
		switch {
		case strings.Contains(text, "容器") && strings.Contains(text, "CPU") && strings.Contains(text, "状态"):
			want := padRight("CPU", 5) + " " + padRight("内存", 8) + " " + padRight("状态", 7)
			if !strings.Contains(text, want) {
				t.Errorf("Docker 列表列头没有右对齐：%q", text)
			}
		case strings.Contains(text, "web") && strings.Contains(text, "UP"):
			if !strings.HasSuffix(strings.TrimRight(strings.TrimSuffix(text, "│"), " "), "UP") {
				t.Errorf("Docker 列表状态列没有贴右：%q", text)
			}
		}
	}

	nm, _ = clickModalLine(t, m, "api", 10)
	m = nm
	if m.dockerSelectedID != "c2" {
		t.Fatalf("点 api 后 dockerSelectedID = %q, want c2", m.dockerSelectedID)
	}
	nm, cmd := clickModalLabel(t, m, "[启动]")
	m = runCmd(t, nm, cmd)
	if got := f.starts.Load(); got != 1 {
		t.Fatalf("start = %d, want 1", got)
	}
	nm, _ = clickModalLine(t, m, "web", 10)
	m = nm
	nm, cmd = clickModalLabel(t, m, "[停止]")
	m = runCmd(t, nm, cmd)
	if got := f.stops.Load(); got != 1 {
		t.Fatalf("stop = %d, want 1", got)
	}
	nm, cmd = clickModalLabel(t, m, "[重启]")
	m = runCmd(t, nm, cmd)
	if got := f.restarts.Load(); got != 1 {
		t.Fatalf("restart = %d, want 1", got)
	}
	if got := strings.Join(f.dockerActionLog(), ","); got != "c2:start,c1:stop,c1:restart" {
		t.Fatalf("Docker 操作目标 = %q", got)
	}
	nm, cmd = clickModalLabel(t, m, "[日志]")
	m = runCmd(t, nm, cmd)
	page = plainPage(m.modalWindow())
	for _, want := range []string{"日志 web", "line one", "ERROR boom"} {
		if !strings.Contains(page, want) {
			t.Fatalf("日志视图缺少 %q：\n%s", want, page)
		}
	}
	nm, _ = clickModalLabel(t, m, "[过滤]")
	m = nm
	if !m.dockerLogFiltering {
		t.Fatal("[过滤] 未进入筛选")
	}
	m = typeText(m, "error")
	nm, _ = clickModalLabel(t, m, "[应用]")
	m = nm
	page = plainPage(m.modalWindow())
	if strings.Contains(page, "line one") || !strings.Contains(page, "ERROR boom") {
		t.Errorf("筛选结果不对：\n%s", page)
	}
	nm, _ = clickModalLabel(t, m, "[返回]")
	m = nm
	nm, _ = clickModalLabel(t, m, "[关闭]")
	m = nm
	if m.modal != modalNone {
		t.Fatalf("[关闭] 后 modal = %d", m.modal)
	}
}

func TestCaddyModalButtons(t *testing.T) {
	f := newFakeServices(t)
	m := primeCaddy(t, fakeModel(t, f))
	x, y, ok := findPanelPoint(m, monitor.PanelCaddy)
	if !ok {
		t.Fatal("找不到 Caddy 面板")
	}
	nm, cmd := updateModel(m, tea.MouseClickMsg{X: x, Y: 1 + y - m.contentStart(), Button: tea.MouseLeft})
	m = runCmd(t, nm, cmd)
	if m.modal != modalCaddy {
		t.Fatalf("点 Caddy 卡片后 modal = %d", m.modal)
	}
	page := plainPage(m.modalWindow())
	for _, want := range []string{"Caddy 管理", "systemd", "[刷新]", "[配置文件]", "重载配置", "[关闭]"} {
		if !strings.Contains(page, want) {
			t.Fatalf("Caddy 弹窗缺少 %q：\n%s", want, page)
		}
	}
	if !separatorAboveButton(m.modalWindow(), "[关闭]") {
		t.Fatal("Caddy 按钮上方缺少分隔线")
	}

	nm, cmd = clickModalLine(t, m, "文件 ", 20)
	m = runCmdOnce(t, nm, cmd)
	if m.caddyMode != caddyConfig || !strings.Contains(plainPage(m.modalWindow()), "Caddy 配置") {
		t.Fatal("点击配置文件路径没有打开配置视图")
	}
	nm, _ = clickModalLabel(t, m, "[返回]")
	m = nm

	nm, cmd = clickModalLabel(t, m, "[配置文件]")
	m = runCmdOnce(t, nm, cmd)
	page = plainPage(m.modalWindow())
	for _, want := range []string{"Caddy 配置", "只读", "Caddyfile", "example.com", "reverse_proxy 127.0.0.1:8080"} {
		if !strings.Contains(page, want) {
			t.Fatalf("Caddy 配置视图缺少 %q：\n%s", want, page)
		}
	}
	nm, _ = updateModel(m, tea.MouseWheelMsg{X: 1, Y: 1, Button: tea.MouseWheelDown})
	m = nm
	if m.caddyConfigScroll == 0 {
		t.Fatal("Caddy 配置视图滚轮没有滚动")
	}
	nm, _ = clickModalLabel(t, m, "[返回]")
	m = nm
	if m.caddyMode != caddyStatus || !strings.Contains(plainPage(m.modalWindow()), "Caddy 管理") {
		t.Fatal("[返回] 没有回到 Caddy 状态视图")
	}

	systemdBefore := f.countCaddyCalls("systemctl ")
	nm, cmd = clickModalLabel(t, m, "[刷新]")
	m = runCmdOnce(t, nm, cmd)
	if !strings.Contains(plainPage(m.modalWindow()), "Caddy 管理") {
		t.Fatal("刷新后 Caddy 弹窗不见了")
	}
	if got := f.countCaddyCalls("systemctl "); got <= systemdBefore {
		t.Fatalf("[刷新] 应同时刷新 systemd：before=%d after=%d", systemdBefore, got)
	}
	nm, cmd = clickModalLabel(t, m, "[重载配置]")
	m = runCmd(t, nm, cmd)
	if f.reload != 1 {
		t.Fatalf("reload = %d, want 1", f.reload)
	}
	nm, _ = clickModalLabel(t, m, "[关闭]")
	m = nm
	if m.modal != modalNone {
		t.Fatalf("关闭后 modal = %d", m.modal)
	}
}

func TestNarrowServiceCardClickAndProviderRetry(t *testing.T) {
	f := newFakeServices(t)
	m := primeDocker(t, primeCaddy(t, fakeModel(t, f)))
	m.width, m.height = 80, 24
	x, y, ok := findPanelPoint(m, monitor.PanelDocker)
	if !ok {
		t.Fatal("窄屏找不到 Docker 完整卡片")
	}
	if got := m.monitor.HitService(x, y, m.width, m.contentLayoutHeight()); got != monitor.PanelDocker {
		t.Fatalf("窄屏 Docker 卡片命中 = %q", got)
	}
	m = scrollContentLineIntoView(m, y)
	nm, _ := updateModel(m, tea.MouseClickMsg{X: x, Y: 1 + y - m.contentStart(), Button: tea.MouseLeft})
	if got := nm.modal; got != modalDocker {
		t.Fatalf("点 Docker 卡片后 modal = %d", got)
	}

	r := newTestModel()
	r.monitor = r.monitor.SetVisibility(true, false)
	x, yy, ok := findPanelPoint(r, monitor.PanelOpenCode)
	if !ok {
		t.Fatal("找不到 OpenCode 面板")
	}
	r = scrollContentLineIntoView(r, yy)
	nm, cmd := updateModel(r, tea.MouseClickMsg{X: x, Y: 1 + yy - r.contentStart(), Button: tea.MouseLeft})
	if got := nm.modal; got != modalNone {
		t.Fatalf("点 AI 面板打开了弹窗：%d", got)
	}
	if cmd == nil {
		t.Fatal("点 AI 面板没有重试命令")
	}
}

func TestNarrowPageScrollsToRevealServiceCards(t *testing.T) {
	m := newTestModel()
	m.width, m.height = 80, 24
	layoutH := m.contentLayoutHeight()
	if layoutH <= m.viewHeight() {
		t.Fatalf("窄屏完整布局高度 = %d, want > 视口 %d", layoutH, m.viewHeight())
	}
	first := plainPage(rendered(m))
	if strings.Contains(first, "╭─ Docker") || strings.Contains(first, "╭─ Caddy") {
		t.Fatalf("80×24 初始视口不应已经露出整张服务卡：\n%s", first)
	}

	m.scroll = m.maxScroll()
	last := plainPage(rendered(m))
	for _, want := range []string{"╭─ Docker", "╭─ Caddy"} {
		if !strings.Contains(last, want) {
			t.Fatalf("滚到底后缺少 %q：\n%s", want, last)
		}
	}

	lines := m.contentLines()
	if len(lines) != layoutH {
		t.Fatalf("内容行数 = %d, want %d", len(lines), layoutH)
	}
	if m.scroll != layoutH-m.viewHeight() {
		t.Fatalf("maxScroll = %d, want %d", m.scroll, layoutH-m.viewHeight())
	}
}

func TestWidePageStillFillsExactlyOneScreen(t *testing.T) {
	m := newTestModel()
	m.width, m.height = 160, 40
	if got := m.contentLayoutHeight(); got != m.viewHeight() {
		t.Fatalf("宽屏布局高度 = %d, want 视口 %d", got, m.viewHeight())
	}
	if got := len(m.contentLines()); got != m.viewHeight() {
		t.Fatalf("宽屏内容行数 = %d, want %d（不能引入整页滚动）", got, m.viewHeight())
	}
	if got := len(rendered(m)); got != m.height {
		t.Fatalf("宽屏整帧 = %d 行, want %d", got, m.height)
	}
}

func TestHelpOverlayAndInputIsolation(t *testing.T) {
	m := newTestModel()
	nm, _ := updateModel(m, keyPress('?'))
	if nm.modal != modalHelp {
		t.Fatalf("? 后 modal = %d, want modalHelp", nm.modal)
	}
	page := plainPage(nm.modalWindow())
	for _, want := range []string{"帮助", "主页面", "Docker", "Caddy", "自动", "暂停轮询", "[关闭]"} {
		if !strings.Contains(page, want) {
			t.Fatalf("帮助浮层缺少 %q：\n%s", want, page)
		}
	}
	nm, _ = updateModel(nm, tea.KeyPressMsg(tea.Key{Code: tea.KeyEsc}))
	if nm.modal != modalNone {
		t.Fatalf("Esc 后帮助仍打开：modal=%d", nm.modal)
	}

	nm, _ = updateModel(m, keyPress('?'))
	nm = clickOutside(t, nm)
	if nm.modal != modalNone {
		t.Fatalf("点帮助外侧后 modal=%d", nm.modal)
	}

	// 日志过滤输入里的 ? 是文本，不应打开帮助。
	nm = m
	nm.modal = modalDocker
	nm.dockerMode = dockerLogs
	nm.dockerLogFiltering = true
	nm, _ = updateModel(nm, keyPress('?'))
	if nm.modal != modalDocker || !strings.Contains(nm.dockerLogFilterDraft, "?") {
		t.Fatalf("日志过滤没有把 ? 当文本：modal=%d draft=%q", nm.modal, nm.dockerLogFilterDraft)
	}
}

func TestBackgroundColorSwitchesTheme(t *testing.T) {
	t.Cleanup(func() { applyTheme(true) })
	m := newTestModel()
	nm, cmd := updateModel(m, tea.BackgroundColorMsg{Color: color.RGBA{R: 255, G: 255, B: 255, A: 255}})
	if nm.dark || theme.Current().Dark {
		t.Fatal("浅色背景没有切到浅色主题")
	}
	if cmd == nil {
		t.Fatal("主题切换后没有请求清屏重绘")
	}
	if got := nm.renderTitleBar(); !strings.Contains(got, "38;5;25") {
		t.Fatalf("浅色标题没有使用深蓝标题色：%q", got)
	}
	nm, _ = updateModel(nm, tea.BackgroundColorMsg{Color: color.RGBA{R: 0, G: 0, B: 0, A: 255}})
	if !nm.dark || !theme.Current().Dark {
		t.Fatal("深色背景没有恢复深色主题")
	}
}

func TestDockerListFilterAndSort(t *testing.T) {
	f := newFakeServices(t)
	m := primeDocker(t, fakeModel(t, f))
	nm, cmd := updateModel(m, keyPress('d'))
	m = runCmd(t, nm, cmd)

	containers := m.dockerContainers()
	if len(containers) != 2 || containers[0].Name != "web" {
		t.Fatalf("默认应按状态把运行中的 web 放前面：%+v", containers)
	}

	nm, _ = clickModalLabel(t, m, "[过滤]")
	m = nm
	if !m.dockerFiltering {
		t.Fatal("[过滤] 没有进入 Docker 列表过滤输入态")
	}
	m = typeText(m, "api")
	nm, _ = clickModalLabel(t, m, "[应用]")
	m = nm
	containers = m.dockerContainers()
	if len(containers) != 1 || containers[0].Name != "api" {
		t.Fatalf("过滤 api 后列表 = %+v", containers)
	}
	if c, ok := m.dockerSelected(); !ok || c.Name != "api" {
		t.Fatalf("过滤后选中容器 = %+v/%v, want api", c, ok)
	}

	// 清空过滤保留原选中容器，而不是重置到列表第一项。
	nm, _ = clickModalLabel(t, m, "[过滤]")
	m = nm
	for range m.dockerFilterDraft {
		nm, _ = updateModel(m, tea.KeyPressMsg(tea.Key{Code: tea.KeyBackspace}))
		m = nm
	}
	nm, _ = clickModalLabel(t, m, "[应用]")
	m = nm
	if c, ok := m.dockerSelected(); !ok || c.ID != "c2" {
		t.Fatalf("清空过滤后选中容器 = %+v/%v, want c2", c, ok)
	}

	// 重新打开会清空过滤与会话内排序。
	nm, _ = updateModel(m, tea.KeyPressMsg(tea.Key{Code: tea.KeyEsc}))
	m = nm
	nm, cmd = updateModel(m, keyPress('d'))
	m = runCmd(t, nm, cmd)
	nm, _ = clickModalLabel(t, m, "[名称")
	m = nm
	containers = m.dockerContainers()
	if containers[0].Name != "api" {
		t.Fatalf("名称升序应以 api 开头：%+v", containers)
	}
	if c, ok := m.dockerSelected(); !ok || c.ID != "c1" {
		t.Fatalf("切换排序不应改变选中容器，got %+v/%v", c, ok)
	}
	nm, _ = clickModalLabel(t, m, "[名称")
	m = nm
	containers = m.dockerContainers()
	if containers[0].Name != "web" {
		t.Fatalf("再次点名称应切换为降序：%+v", containers)
	}
	if c, ok := m.dockerSelected(); !ok || c.ID != "c1" {
		t.Fatalf("再次切换排序后选中容器 = %+v/%v, want c1", c, ok)
	}
	nm, _ = clickModalLabel(t, m, "[内存")
	m = nm
	if m.dockerSort != dockerSortMem || m.dockerSortDesc {
		t.Fatalf("点内存应切到内存升序，got key=%d desc=%v", m.dockerSort, m.dockerSortDesc)
	}
	containers = m.dockerContainers()
	if !containers[0].HasStats {
		t.Fatalf("内存排序应把有统计的容器排在前面：%+v", containers)
	}

	// 过滤无匹配时清空选中，且不自动回落到其他容器。
	nm, _ = clickModalLabel(t, m, "[过滤]")
	m = nm
	m = typeText(m, "zzz")
	nm, _ = clickModalLabel(t, m, "[应用]")
	m = nm
	if _, ok := m.dockerSelected(); ok || m.dockerSelectedID != "" {
		t.Fatalf("无匹配过滤后仍选中 %q", m.dockerSelectedID)
	}
}

func TestDockerAutoSelectsFirstWhenListFirstLoads(t *testing.T) {
	f := newFakeServices(t)
	m := fakeModel(t, f)
	nm, cmd := updateModel(m, keyPress('d'))
	if cmd == nil {
		t.Fatal("打开 Docker 弹窗没有触发刷新")
	}
	m = nm
	if !m.dockerAutoSelect || m.dockerSelectedID != "" {
		t.Fatalf("列表尚未加载时 auto=%v id=%q", m.dockerAutoSelect, m.dockerSelectedID)
	}
	if page := plainPage(m.modalWindow()); !strings.Contains(page, "首次查询中") {
		t.Fatalf("首次查询态不对：\n%s", page)
	}
	m = runCmdOnce(t, m, cmd)
	if m.dockerAutoSelect || m.dockerSelectedID != "c1" {
		t.Fatalf("列表首次出现后 auto=%v id=%q, want c1", m.dockerAutoSelect, m.dockerSelectedID)
	}
}

func TestDockerSelectionSurvivesRefreshReorderAndSort(t *testing.T) {
	f := newFakeServices(t)
	m := openDockerModal(t, f)
	nm, _ := updateModel(m, tea.KeyPressMsg(tea.Key{Code: tea.KeyDown}))
	m = nm
	if c, ok := m.dockerSelected(); !ok || c.ID != "c2" {
		t.Fatalf("切换选中失败：%+v/%v", c, ok)
	}

	f.setDockerContainers(
		fakeDockerContainer{ID: "c2", Name: "api", Image: "img/api", State: "running", Status: "Up 1 minute"},
		fakeDockerContainer{ID: "c1", Name: "web", Image: "img/web", State: "running", Status: "Up 2 hours"},
	)
	m = refreshDockerSnapshot(t, m)
	if c, ok := m.dockerSelected(); !ok || c.ID != "c2" || m.dockerSelectedID != "c2" {
		t.Fatalf("重排刷新后选中漂移：%+v/%v id=%q", c, ok, m.dockerSelectedID)
	}

	nm, _ = clickModalLabel(t, m, "[名称")
	m = nm
	if c, ok := m.dockerSelected(); !ok || c.ID != "c2" {
		t.Fatalf("排序后选中漂移：%+v/%v", c, ok)
	}
	nm, _ = clickModalLabel(t, m, "[名称")
	m = nm
	if c, ok := m.dockerSelected(); !ok || c.ID != "c2" {
		t.Fatalf("反向排序后选中漂移：%+v/%v", c, ok)
	}

	nm, cmd := clickModalLabel(t, m, "[重启]")
	m = runCmd(t, nm, cmd)
	if got := strings.Join(f.dockerActionLog(), ","); got != "c2:restart" {
		t.Fatalf("重启目标 = %q, want c2:restart", got)
	}
	if c, ok := m.dockerSelected(); !ok || c.ID != "c2" {
		t.Fatalf("操作刷新后选中漂移：%+v/%v", c, ok)
	}
}

func TestDockerSelectionClearsWhenContainerDisappears(t *testing.T) {
	f := newFakeServices(t)
	m := openDockerModal(t, f)
	nm, _ := updateModel(m, tea.KeyPressMsg(tea.Key{Code: tea.KeyDown}))
	m = nm

	f.setDockerContainers(
		fakeDockerContainer{ID: "c1", Name: "web", Image: "img/web", State: "running", Status: "Up 2 hours"},
	)
	m = refreshDockerSnapshot(t, m)
	if m.dockerSelectedID != "" || m.dockerAutoSelect {
		t.Fatalf("容器消失后 id=%q auto=%v", m.dockerSelectedID, m.dockerAutoSelect)
	}
	if c, ok := m.dockerSelected(); ok {
		t.Fatalf("容器消失后仍选中 %+v", c)
	}
	page := plainPage(m.modalWindow())
	for _, want := range []string{"web", "未选择容器", "[刷新]", "[关闭]"} {
		if !strings.Contains(page, want) {
			t.Fatalf("无选中列表缺少 %q：\n%s", want, page)
		}
	}
	for _, hidden := range []string{"[启动]", "[停止]", "[重启]", "[日志]"} {
		if strings.Contains(page, hidden) {
			t.Fatalf("无选中列表不应出现 %q：\n%s", hidden, page)
		}
	}

	m = refreshDockerSnapshot(t, m)
	if _, ok := m.dockerSelected(); ok {
		t.Fatal("后续刷新不应自动回落到第一项")
	}

	nm, _ = updateModel(m, tea.KeyPressMsg(tea.Key{Code: tea.KeyDown}))
	m = nm
	if c, ok := m.dockerSelected(); !ok || c.ID != "c1" {
		t.Fatalf("显式键盘选择应选中第一项，got %+v/%v", c, ok)
	}
}

func TestDockerRowClickUsesRenderedRowIdentity(t *testing.T) {
	f := newFakeServices(t)
	prefix := strings.Repeat("container-", 5)
	f.setDockerContainers(
		fakeDockerContainer{ID: "long-a", Name: prefix + "alpha", Image: "img/a", State: "running", Status: "Up"},
		fakeDockerContainer{ID: "long-b", Name: prefix + "beta", Image: "img/a", State: "running", Status: "Up"},
	)
	m := openDockerModal(t, f)
	rows := m.dockerListWindow(m.modalMaxHeight() - 2)
	if rows.end-rows.start != 2 {
		t.Fatalf("可见行数 = %d, want 2", rows.end-rows.start)
	}
	innerW := m.dockerModalWidth() - 4
	nameW := max(innerW-27, 8)
	if m.dockerRow(rows.containers[0], false, innerW, nameW) !=
		m.dockerRow(rows.containers[1], false, innerW, nameW) {
		t.Fatal("测试前提不成立：两条截断后的未选中行应完全一致")
	}

	m = clickDockerListRow(t, m, 1)
	if c, ok := m.dockerSelected(); !ok || c.ID != "long-b" {
		t.Fatalf("点第二行选中了 %+v/%v, want long-b", c, ok)
	}
	nm, cmd := clickModalLabel(t, m, "[重启]")
	m = runCmd(t, nm, cmd)
	if got := strings.Join(f.dockerActionLog(), ","); got != "long-b:restart" {
		t.Fatalf("重启目标 = %q, want long-b:restart", got)
	}
}

func TestDockerRowClickUsesScrollWindowOffset(t *testing.T) {
	f := newFakeServices(t)
	containers := make([]fakeDockerContainer, 0, 16)
	for i := 0; i < 16; i++ {
		id := fmt.Sprintf("c%02d", i)
		name := fmt.Sprintf("svc-%02d", i)
		containers = append(containers, fakeDockerContainer{
			ID: id, Name: name, Image: "img/" + name, State: "running", Status: "Up",
		})
	}
	f.setDockerContainers(containers...)
	m := openDockerModal(t, f)
	nm, _ := updateModel(m, tea.KeyPressMsg(tea.Key{Code: tea.KeyEnd}))
	m = nm
	rows := m.dockerListWindow(m.modalMaxHeight() - 2)
	if rows.start <= 0 || rows.end-rows.start >= len(rows.containers) {
		t.Fatalf("测试前提不成立：start=%d end=%d total=%d", rows.start, rows.end, len(rows.containers))
	}
	want := rows.containers[rows.start].ID
	m = clickDockerListRow(t, m, 0)
	if c, ok := m.dockerSelected(); !ok || c.ID != want {
		t.Fatalf("点首个可见行选中了 %+v/%v, want %s", c, ok, want)
	}
}

func TestDockerLogsStayBoundToLogID(t *testing.T) {
	const (
		idA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		idB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	)
	setup := func(t *testing.T) (*fakeServices, Model) {
		t.Helper()
		f := newFakeServices(t)
		f.setDockerContainers(
			fakeDockerContainer{ID: idA, Name: "alpha", Image: "img/a", State: "running", Status: "Up 1 hour"},
			fakeDockerContainer{ID: idB, Name: "beta", Image: "img/b", State: "running", Status: "Up 2 hours"},
		)
		f.setDockerLogs(idA, "alpha log line\n")
		f.setDockerLogs(idB, "beta log line\n")
		m := openDockerModal(t, f)
		if c, ok := m.dockerSelected(); !ok || c.ID != idA {
			t.Fatalf("打开后选中 = %+v/%v, want %s", c, ok, idA)
		}
		nm, cmd := clickModalLabel(t, m, "[日志]")
		if cmd == nil {
			t.Fatal("进入日志没有触发读取")
		}
		m = runCmdOnce(t, nm, cmd)
		if got := m.monitor.DockerLogsState().ID; got != idA {
			t.Fatalf("日志绑定 ID = %q, want %s", got, idA)
		}
		return f, m
	}

	t.Run("missing container keeps log id and clears list selection", func(t *testing.T) {
		f, m := setup(t)
		if page := plainPage(m.modalWindow()); !strings.Contains(page, "日志 alpha") || !strings.Contains(page, "alpha log line") {
			t.Fatalf("日志视图不对：\n%s", page)
		}

		f.setDockerContainers(
			fakeDockerContainer{ID: idB, Name: "beta", Image: "img/b", State: "running", Status: "Up 2 hours"},
		)
		m = refreshDockerSnapshot(t, m)
		if m.dockerSelectedID != "" || m.dockerAutoSelect {
			t.Fatalf("日志所属容器消失后列表 id=%q auto=%v", m.dockerSelectedID, m.dockerAutoSelect)
		}
		page := plainPage(m.modalWindow())
		if !strings.Contains(page, "日志 "+shortID(idA)) || !strings.Contains(page, "alpha log line") {
			t.Fatalf("日志视图没有继续绑定原 ID：\n%s", page)
		}

		before := len(f.dockerLogLog())
		nm, cmd := updateModel(m, keyPress('r'))
		if cmd == nil {
			t.Fatal("日志模式 r 没有触发刷新")
		}
		m = runCmdOnce(t, nm, cmd)
		requests := f.dockerLogLog()
		if len(requests) != before+1 || requests[len(requests)-1] != idA {
			t.Fatalf("r 刷新日志请求 = %v, want 追加 %s", requests, idA)
		}

		before = len(requests)
		nm, cmd = clickModalLabel(t, m, "[刷新]")
		if cmd == nil {
			t.Fatal("日志 [刷新] 没有触发读取")
		}
		m = runCmdOnce(t, nm, cmd)
		requests = f.dockerLogLog()
		if len(requests) != before+1 || requests[len(requests)-1] != idA {
			t.Fatalf("[刷新] 日志请求 = %v, want 追加 %s", requests, idA)
		}

		nm, _ = clickModalLabel(t, m, "[返回]")
		m = nm
		if m.dockerMode != dockerList || m.dockerSelectedID != "" || m.dockerAutoSelect {
			t.Fatalf("返回列表后 mode=%d id=%q auto=%v", m.dockerMode, m.dockerSelectedID, m.dockerAutoSelect)
		}
		page = plainPage(m.modalWindow())
		if !strings.Contains(page, "beta") || !strings.Contains(page, "未选择容器") {
			t.Fatalf("返回列表后显示不对：\n%s", page)
		}
		for _, hidden := range []string{"[启动]", "[停止]", "[重启]", "[日志]"} {
			if strings.Contains(page, hidden) {
				t.Fatalf("返回后不应出现 %q：\n%s", hidden, page)
			}
		}
	})

	t.Run("present container restores selection after return", func(t *testing.T) {
		f, m := setup(t)
		f.setDockerContainers(
			fakeDockerContainer{ID: idB, Name: "beta", Image: "img/b", State: "running", Status: "Up 2 hours"},
		)
		m = refreshDockerSnapshot(t, m)
		if m.dockerSelectedID != "" {
			t.Fatalf("日志容器暂时消失后列表仍选中 %q", m.dockerSelectedID)
		}
		f.setDockerContainers(
			fakeDockerContainer{ID: idB, Name: "beta", Image: "img/b", State: "running", Status: "Up 2 hours"},
			fakeDockerContainer{ID: idA, Name: "alpha", Image: "img/a", State: "running", Status: "Up 1 hour"},
		)
		m = refreshDockerSnapshot(t, m)
		if m.dockerSelectedID != "" || m.dockerAutoSelect {
			t.Fatalf("恢复快照不应在日志模式自动选列表，id=%q auto=%v", m.dockerSelectedID, m.dockerAutoSelect)
		}
		nm, _ := clickModalLabel(t, m, "[返回]")
		m = nm
		if c, ok := m.dockerSelected(); !ok || c.ID != idA {
			t.Fatalf("返回列表后选中 = %+v/%v, want %s", c, ok, idA)
		}
	})
}

func TestCaddyConfigSearchAndScrollIndicators(t *testing.T) {
	f := newFakeServices(t)
	m := primeCaddy(t, fakeModel(t, f))
	nm, cmd := updateModel(m, keyPress('c'))
	m = runCmd(t, nm, cmd)
	nm, cmd = clickModalLabel(t, m, "[配置文件]")
	m = runCmdOnce(t, nm, cmd)
	page := plainPage(m.modalWindow())
	if !strings.Contains(page, "1–22/63") {
		t.Fatalf("Caddy 配置视图没有显示可见行范围：\n%s", page)
	}

	nm, _ = clickModalLabel(t, m, "[搜索]")
	m = nm
	if !m.caddySearching {
		t.Fatal("[搜索] 没有进入输入态")
	}
	m = typeText(m, "?")
	if !strings.Contains(m.caddySearchDraft, "?") || m.modal != modalCaddy {
		t.Fatalf("Caddy 搜索没有把 ? 当文本：draft=%q modal=%d", m.caddySearchDraft, m.modal)
	}
	for range m.caddySearchDraft {
		nm, _ = updateModel(m, tea.KeyPressMsg(tea.Key{Code: tea.KeyBackspace}))
		m = nm
	}
	m = typeText(m, "filler 50")
	nm, _ = clickModalLabel(t, m, "[应用]")
	m = nm
	if m.caddySearch != "filler 50" || m.caddySearchHit != 0 {
		t.Fatalf("搜索应用后 query=%q hit=%d", m.caddySearch, m.caddySearchHit)
	}
	if matches := m.caddySearchMatches(); len(matches) != 1 || matches[0] != 52 {
		t.Fatalf("filler 50 命中行 = %v, want [52]", matches)
	}
	if m.caddyConfigScroll == 0 {
		t.Fatal("搜索命中后没有把视口跳到匹配行")
	}
	page = plainPage(m.modalWindow())
	if !strings.Contains(page, "搜索 \"filler 50\" 1/1") {
		t.Fatalf("没有显示搜索命中计数：\n%s", page)
	}
	foundHighlight := false
	for _, line := range m.modalWindow() {
		if strings.Contains(plain(line), "filler 50") && strings.Contains(line, "48;5;220") {
			foundHighlight = true
			break
		}
	}
	if !foundHighlight {
		t.Fatalf("匹配文本没有高亮：\n%s", page)
	}
}

func TestDockerScrollIndicators(t *testing.T) {
	f := newFakeServices(t)
	m := primeDocker(t, fakeModel(t, f))
	m.height = 17
	nm, cmd := updateModel(m, keyPress('d'))
	m = runCmd(t, nm, cmd)
	if page := plainPage(m.modalWindow()); !strings.Contains(page, "1/2") {
		t.Fatalf("Docker 列表没有显示可见/总数：\n%s", page)
	}

	m.height = 30
	nm, cmd = clickModalLabel(t, m, "[日志]")
	m = runCmdOnce(t, nm, cmd)
	page := plainPage(m.modalWindow())
	if !strings.Contains(page, "/63") {
		t.Fatalf("Docker 日志没有显示行范围：\n%s", page)
	}
}
