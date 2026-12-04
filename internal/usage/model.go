package usage

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/Lifeni/with-linux/internal/config"
)

// Model 是用量工具的 TUI 状态：定时轮询、倒计时、错误态。
type Model struct {
	data        *Data
	lastFetchAt time.Time
	lastError   string // 错误码，空串表示无错误
	nextFetchAt time.Time
	fetching    bool
	hasKey      bool
	disabled    bool

	apiKey         string
	configPath     string
	configErr      string
	configErrShort string
	url            string // 测试可覆写
	client         *http.Client
	now            time.Time // 由每秒 tick 更新，渲染倒计时用

	fetchID  uint64
	fetchCtx context.Context
	cancel   context.CancelFunc
}

type fetchDoneMsg struct {
	id  uint64
	res Result
}

// RefreshMsg 是手动刷新消息（R 键），会重读配置文件。
type RefreshMsg struct{}

// New 读配置初始化模型。
func New() Model {
	m := Model{
		configPath: config.Path(),
		url:        UsageURL,
		client:     &http.Client{Timeout: RequestTimeout},
		now:        time.Now(),
	}
	m = m.reloadKey()
	m, _ = m.startFetch()
	return m
}

func (m Model) fetchCmd() tea.Cmd {
	id, ctx := m.fetchID, m.fetchCtx
	key, url, client := m.apiKey, m.url, m.client
	return func() tea.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		return fetchDoneMsg{id: id, res: fetchWithRetryContext(ctx, client, url, key)}
	}
}

// startFetch 取消旧请求并立即发起一轮新取数。请求代次会让迟到的旧结果失效。
func (m Model) startFetch() (Model, tea.Cmd) {
	if m.disabled {
		return m, nil
	}
	if m.cancel != nil {
		m.cancel()
	}
	m.fetchID++
	m.fetchCtx, m.cancel = context.WithCancel(context.Background())
	m.fetching = true
	m.nextFetchAt = time.Now().Add(RefreshInterval)
	return m, m.fetchCmd()
}

// Init 启动 New 中已经准备好的取数。每秒推进由 monitor 的主 tick 统一调用 Tick，
// 避免用量子模型各维护一条独立计时链。
func (m Model) Init() tea.Cmd {
	if m.disabled || !m.fetching {
		return nil
	}
	return m.fetchCmd()
}

// SetEnabled 暂停或恢复自动轮询。禁用时取消在途请求，避免隐藏面板继续占用网络。
func (m Model) SetEnabled(enabled bool) Model {
	if m.Enabled() == enabled {
		return m
	}
	m.disabled = !enabled
	if !enabled {
		if m.cancel != nil {
			m.cancel()
		}
		m.fetchID++
		m.fetching = false
		m.fetchCtx = nil
		m.cancel = nil
		m.nextFetchAt = time.Time{}
	}
	return m
}

// Enabled 报告自动轮询是否启用（测试与 monitor 同步用）。
func (m Model) Enabled() bool { return !m.disabled }

func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case fetchDoneMsg:
		if msg.id != m.fetchID {
			return m, nil
		}
		m.fetching = false
		if m.cancel != nil {
			m.cancel()
			m.cancel = nil
		}
		m.fetchCtx = nil
		m.lastFetchAt = time.Now()
		m.lastError = msg.res.Err
		m.hasKey = msg.res.Err != ErrNoKey
		if msg.res.Data != nil {
			m.data = msg.res.Data
			m.nextFetchAt = time.Now().Add(RefreshInterval)
		} else {
			m.nextFetchAt = time.Now().Add(RetryInterval)
		}
		return m, nil

	case RefreshMsg:
		if m.disabled {
			return m, nil
		}
		m = m.reloadKey()
		m, cmd := m.startFetch()
		return m, cmd

	case tea.KeyPressMsg:
		// R 手动刷新并重读配置（与旧实现按键一致）
		if s := msg.String(); s == "r" || s == "R" {
			m = m.reloadKey()
			m, cmd := m.startFetch()
			return m, cmd
		}
		return m, nil
	}
	return m, nil
}

// Tick 用主页面的每秒 tick 推进倒计时；到期时启动下一轮自动取数。
// 返回的命令只可能是取数命令，下一拍由 monitor 的主 tick 继续安排。
func (m Model) Tick(now time.Time) (Model, tea.Cmd) {
	m.now = now
	if m.disabled {
		return m, nil
	}
	if !m.fetching && m.hasKey && !m.nextFetchAt.IsZero() && !m.now.Before(m.nextFetchAt) {
		return m.startFetch()
	}
	return m, nil
}

func (m Model) reloadKey() Model {
	key, err := loadAPIKey()
	m.apiKey = key
	m.hasKey = key != ""
	m.configErr = ""
	m.configErrShort = ""
	if err != nil {
		m.configErr = config.UserMessage(err)
		m.configErrShort = config.UserShortMessage(err)
	}
	return m
}

// refreshSeconds 与旧 JS 的 Math.ceil 保持一致，避免还剩不足 1 秒时显示 0s。
func refreshSeconds(next, now time.Time) int {
	secs := int(math.Ceil(next.Sub(now).Seconds()))
	if secs < 0 {
		return 0
	}
	return secs
}

// ErrorText 是错误码对应的显示文案（docs/work/FINDINGS.md §1.2）。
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

// ShortStatusText 是窄屏降级用的短状态：只给码或秒数，不带文案。
func (m Model) ShortStatusText() string {
	if m.configErrShort != "" {
		return m.configErrShort
	}
	if !m.hasKey {
		return "未配置"
	}
	if m.fetching && m.lastError != "" {
		return "重试"
	}
	if m.lastError != "" {
		return shortError(m.lastError)
	}
	if m.fetching {
		return "加载中"
	}
	if m.lastFetchAt.IsZero() {
		return "待刷新"
	}
	secs := refreshSeconds(m.nextFetchAt, m.now)
	return fmt.Sprintf("%ds", secs)
}

// shortError 把错误码压到 2–4 格宽。
func shortError(code string) string {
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

// StatusText 是旧状态栏兼容用的摘要文本（主页面已无底部状态栏；docs/work/FINDINGS.md §1.2）。
// severity：2=错误（红），1=注意（琥珀），0=正常（暗色）。
func (m Model) StatusText() (text string, severity int) {
	if m.configErr != "" {
		return m.configErr, 2
	}
	if !m.hasKey {
		return "未配置 Key", 1
	}
	if m.fetching && m.lastError != "" {
		return "正在重试…", 2
	}
	if m.lastError != "" {
		return fmt.Sprintf("%s · %ds 后重试", ErrorText(m.lastError), refreshSeconds(m.nextFetchAt, m.now)), 2
	}
	if m.fetching {
		return "正在加载…", 0
	}
	if m.lastFetchAt.IsZero() {
		return "待刷新", 0
	}
	secs := refreshSeconds(m.nextFetchAt, m.now)
	return fmt.Sprintf("%ds 后刷新", secs), 0
}
