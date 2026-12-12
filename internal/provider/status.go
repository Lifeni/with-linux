// Package provider 收敛两个用量提供商共用的状态与文案逻辑。
package provider

import (
	"fmt"
	"math"
	"strings"
	"time"
)

const (
	ErrNoKey       = "NO_KEY"
	ErrKeyInvalid  = "KEY_INVALID"
	ErrNoSub       = "NO_SUB"
	ErrBadResponse = "BAD_RESPONSE"
	ErrNetwork     = "NETWORK"
)

// Window 是单个用量时间窗的通用形状。
type Window struct {
	Percent  float64
	ResetsAt string
	Status   string
}

// Snapshot 是渲染用量小面板需要的全部信息。
type Snapshot struct {
	Windows  [3]*Window
	Notice   string
	Status   string
	Short    string
	Severity int
	Retrying bool
	RetryIn  int
}

// State 是生成快照所需的轮询状态。
type State struct {
	ConfigErr      string
	ConfigErrShort string
	ConfigPath     string
	HasKey         bool
	HasData        bool
	Fetching       bool
	LastError      string
	LastFetchAt    time.Time
	NextFetchAt    time.Time
	Now            time.Time
}

// RefreshSeconds 与旧 JS 的 Math.ceil 保持一致，避免还剩不足 1 秒时显示 0s。
func RefreshSeconds(next, now time.Time) int {
	secs := int(math.Ceil(next.Sub(now).Seconds()))
	if secs < 0 {
		return 0
	}
	return secs
}

// ErrorText 是错误码对应的显示文案。
func ErrorText(code string) string {
	switch code {
	case ErrKeyInvalid:
		return "Key 无效（401）"
	case ErrNoSub:
		return "无权限（403）"
	case ErrNetwork:
		return "连接失败"
	default:
		return "请求失败：" + code
	}
}

// ShortError 把错误码压到 2–4 格宽。
func ShortError(code string) string {
	switch code {
	case ErrKeyInvalid:
		return "401"
	case ErrNoSub:
		return "403"
	case ErrNetwork:
		return "网络"
	case ErrBadResponse:
		return "格式"
	}
	if s, ok := strings.CutPrefix(code, "HTTP_"); ok {
		return s
	}
	return code
}

// ShortStatusText 是窄屏降级用的短状态：只给码或秒数，不带文案。
func ShortStatusText(s State) string {
	switch {
	case s.ConfigErrShort != "":
		return s.ConfigErrShort
	case !s.HasKey:
		return "未配置"
	case s.Fetching && s.LastError != "":
		return "重试"
	case s.LastError != "":
		return ShortError(s.LastError)
	case s.Fetching:
		return "加载中"
	case s.LastFetchAt.IsZero():
		return "待刷新"
	default:
		return fmt.Sprintf("%ds", RefreshSeconds(s.NextFetchAt, s.Now))
	}
}

// StatusText 是完整状态摘要。severity：2=错误（红），1=注意（琥珀），0=正常。
func StatusText(s State) (text string, severity int) {
	switch {
	case s.ConfigErr != "":
		return s.ConfigErr, 2
	case !s.HasKey:
		return "未配置 Key", 1
	case s.Fetching && s.LastError != "":
		return "正在重试…", 2
	case s.LastError != "":
		return fmt.Sprintf("%s · %ds 后重试", ErrorText(s.LastError), RefreshSeconds(s.NextFetchAt, s.Now)), 2
	case s.Fetching:
		return "正在加载…", 0
	case s.LastFetchAt.IsZero():
		return "待刷新", 0
	default:
		return fmt.Sprintf("%ds 后刷新", RefreshSeconds(s.NextFetchAt, s.Now)), 0
	}
}

// Notice 是面板内的短提示；空串表示正常显示三窗数据。
func Notice(s State) string {
	switch {
	case s.ConfigErr != "":
		return s.ConfigErr
	case !s.HasKey:
		return "未配置 Key"
	case s.Fetching && s.LastError != "":
		return "正在重试…"
	case s.LastError != "":
		return ErrorText(s.LastError)
	case !s.HasData:
		return "正在加载…"
	}
	return ""
}

// BuildSnapshot 把轮询状态与三窗数据组装成渲染快照。
func BuildSnapshot(s State, windows [3]*Window) Snapshot {
	out := Snapshot{
		Notice: Notice(s),
		Short:  ShortStatusText(s),
	}
	out.Status, out.Severity = StatusText(s)
	out.Retrying = s.Fetching && s.HasKey && s.LastError != ""
	if s.HasKey && !s.Fetching && s.LastError != "" && !s.NextFetchAt.IsZero() {
		out.RetryIn = RefreshSeconds(s.NextFetchAt, s.Now)
	}
	if s.ConfigErr != "" || !s.HasKey {
		out.Status += "：" + s.ConfigPath
	}
	if s.HasData {
		out.Windows = windows
	}
	return out
}
