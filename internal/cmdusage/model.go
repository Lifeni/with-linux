package cmdusage

import (
	"context"
	"net/http"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/Lifeni/with-linux/internal/config"
	"github.com/Lifeni/with-linux/internal/provider"
)

// Model 是 Command Code 用量工具的 TUI 状态：定时轮询、倒计时、错误态。
// 结构对齐 internal/usage.Model，便于框架按同一形状分发。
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
	base           string // 测试可覆写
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
		base:       APIBase,
		client:     &http.Client{Timeout: RequestTimeout},
		now:        time.Now(),
	}
	m = m.reloadKey()
	m, _ = m.startFetch()
	return m
}

func (m Model) fetchCmd() tea.Cmd {
	id, ctx := m.fetchID, m.fetchCtx
	key, base, client := m.apiKey, m.base, m.client
	return func() tea.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		return fetchDoneMsg{id: id, res: fetchWithRetryContext(ctx, client, base, key)}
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

// providerState 把模型字段归一成共享状态包的输入。
func (m Model) providerState() provider.State {
	return provider.State{
		ConfigErr:      m.configErr,
		ConfigErrShort: m.configErrShort,
		ConfigPath:     m.configPath,
		HasKey:         m.hasKey,
		HasData:        m.data != nil,
		Fetching:       m.fetching,
		LastError:      m.lastError,
		LastFetchAt:    m.lastFetchAt,
		NextFetchAt:    m.nextFetchAt,
		Now:            m.now,
	}
}

// refreshSeconds 保留包内名称，行为由共享状态包统一维护。
func refreshSeconds(next, now time.Time) int {
	return provider.RefreshSeconds(next, now)
}

// ErrorText 是错误码对应的显示文案（与 OpenCode 页一致）。
func ErrorText(code string) string { return provider.ErrorText(code) }

// ShortStatusText 是窄屏降级用的短状态：只给码或秒数，不带文案。
func (m Model) ShortStatusText() string { return provider.ShortStatusText(m.providerState()) }

// StatusText 是完整状态摘要。
// severity：2=错误（红），1=注意（琥珀），0=正常（暗色）。
func (m Model) StatusText() (text string, severity int) {
	return provider.StatusText(m.providerState())
}
