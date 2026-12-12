package provider

import (
	"testing"
	"time"
)

func TestStatusTextStates(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	base := State{HasKey: true, LastFetchAt: now, NextFetchAt: now.Add(7 * time.Second), Now: now}

	cases := []struct {
		name  string
		state State
		want  string
		sev   int
	}{
		{"config", State{ConfigErr: "配置损坏"}, "配置损坏", 2},
		{"no-key", State{}, "未配置 Key", 1},
		{"retrying", State{HasKey: true, Fetching: true, LastError: ErrNetwork}, "正在重试…", 2},
		{"failed", State{HasKey: true, LastError: ErrNetwork, NextFetchAt: now.Add(7 * time.Second), Now: now}, "连接失败 · 7s 后重试", 2},
		{"loading", State{HasKey: true, Fetching: true}, "正在加载…", 0},
		{"pending", State{HasKey: true}, "待刷新", 0},
		{"ok", base, "7s 后刷新", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text, sev := StatusText(tc.state)
			if text != tc.want || sev != tc.sev {
				t.Fatalf("StatusText = (%q,%d), want (%q,%d)", text, sev, tc.want, tc.sev)
			}
		})
	}
}

func TestBuildSnapshotAddsConfigPathAndWindows(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	win := &Window{Percent: 42}
	got := BuildSnapshot(State{
		ConfigErr:   "配置损坏",
		ConfigPath:  "/tmp/config.json",
		HasData:     true,
		NextFetchAt: now.Add(5 * time.Second),
		Now:         now,
	}, [3]*Window{win})
	if got.Notice != "配置损坏" || got.Status != "配置损坏：/tmp/config.json" {
		t.Fatalf("snapshot = %+v", got)
	}
	if got.Windows[0] != win {
		t.Fatal("有数据时 Windows 没有原样带入")
	}
}

func TestErrorTextAndShortError(t *testing.T) {
	if got := ErrorText(ErrKeyInvalid); got != "Key 无效（401）" {
		t.Fatalf("ErrorText = %q", got)
	}
	if got := ErrorText("HTTP_502"); got != "请求失败：HTTP_502" {
		t.Fatalf("ErrorText HTTP = %q", got)
	}
	if got := ShortError("HTTP_502"); got != "502" {
		t.Fatalf("ShortError HTTP = %q", got)
	}
	if got := ShortError(ErrBadResponse); got != "格式" {
		t.Fatalf("ShortError bad response = %q", got)
	}
}

func TestRefreshSecondsCeilsAndClamps(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	if got := RefreshSeconds(now.Add(500*time.Millisecond), now); got != 1 {
		t.Fatalf("RefreshSeconds = %d, want 1", got)
	}
	if got := RefreshSeconds(now.Add(-time.Millisecond), now); got != 0 {
		t.Fatalf("过期 RefreshSeconds = %d, want 0", got)
	}
}
