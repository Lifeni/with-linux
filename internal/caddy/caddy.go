// Package caddy 通过 Caddy admin API 读取状态，并在用户显式操作时热重载 Caddyfile。
// Caddyfile 只能只读查看，不做启停/重启或编辑。
package caddy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
)

const (
	DefaultAdminURL   = "http://127.0.0.1:2019"
	DefaultConfigPath = "/etc/caddy/Caddyfile"
	DefaultCommand    = "caddy"
	requestTimeout    = 3 * time.Second
	maxConfigBytes    = 2 << 20
)

// Upstream 是反向代理上游的健康摘要。
type Upstream struct {
	Address  string `json:"address"`
	Requests int    `json:"num_requests"`
	Fails    int    `json:"fails"`
}

// Snapshot 是一次 Caddy 状态刷新。
type Snapshot struct {
	Reachable    bool
	Err          error
	Routes       int
	Domains      []string
	Upstreams    []Upstream
	Healthy      int
	Requests     int
	UpstreamsErr error
	AdminURL     string
	ConfigPath   string
	Updated      time.Time
}

// SystemdStatus 是只读的 systemd 摘要，仅在弹窗刷新时读取。
type SystemdStatus struct {
	Active   string
	Sub      string
	Restarts string
}

// ConfigFile 是 Caddyfile 的只读内容；超限时 Truncated=true。
type ConfigFile struct {
	Path      string
	Lines     []string
	Truncated bool
	Err       error
	Updated   time.Time
}

// Client 是 Caddy 管理 API / CLI 客户端。
type Client struct {
	adminURL   string
	configPath string
	command    string
	hc         *http.Client
	run        func(ctx context.Context, name string, args ...string) ([]byte, error)
}

// NewClient 使用本机默认管理地址与 Caddyfile。
func NewClient() *Client {
	return NewClientWithOptions(DefaultAdminURL, DefaultConfigPath, DefaultCommand, nil, nil)
}

// NewClientWithOptions 供测试注入地址、命令与运行器。
func NewClientWithOptions(adminURL, configPath, command string, hc *http.Client, run func(context.Context, string, ...string) ([]byte, error)) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: requestTimeout}
	}
	if command == "" {
		command = DefaultCommand
	}
	if configPath == "" {
		configPath = DefaultConfigPath
	}
	if adminURL == "" {
		adminURL = DefaultAdminURL
	}
	if run == nil {
		run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).CombinedOutput()
		}
	}
	return &Client{
		adminURL:   strings.TrimRight(adminURL, "/"),
		configPath: configPath,
		command:    command,
		hc:         hc,
		run:        run,
	}
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.adminURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("Caddy 管理 API 不可达：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Caddy 管理 API 返回 HTTP %d", resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// ConfigPath 返回当前客户端使用的 Caddyfile 路径。
func (c *Client) ConfigPath() string { return c.configPath }

// LoadConfigFile 只读加载 Caddyfile。内容只在调用方内存中存在，最多读取 2 MiB。
func (c *Client) LoadConfigFile(ctx context.Context) ConfigFile {
	out := ConfigFile{Path: c.configPath, Updated: time.Now()}
	if err := ctx.Err(); err != nil {
		out.Err = err
		return out
	}
	f, err := os.Open(c.configPath)
	if err != nil {
		out.Err = fmt.Errorf("读取 Caddyfile 失败：%w", err)
		return out
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil {
		out.Err = fmt.Errorf("读取 Caddyfile 失败：%w", err)
		return out
	}
	if len(data) > maxConfigBytes {
		data = data[:maxConfigBytes]
		out.Truncated = true
	}
	text := strings.ToValidUTF8(string(data), "�")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.ReplaceAll(text, "\x00", "")
	text = strings.TrimSuffix(text, "\n")
	if text != "" {
		out.Lines = strings.Split(text, "\n")
	}
	return out
}

// Snapshot 读取配置摘要与反向代理上游健康。配置读不到时 Reachable=false。
func (c *Client) Snapshot(ctx context.Context) Snapshot {
	now := time.Now()
	s := Snapshot{
		AdminURL:   c.adminURL,
		ConfigPath: c.configPath,
		Updated:    now,
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	type upstreamResult struct {
		upstreams []Upstream
		err       error
	}
	upstreamCh := make(chan upstreamResult, 1)
	go func() {
		var upstreams []Upstream
		err := c.get(ctx, "/reverse_proxy/upstreams", &upstreams)
		upstreamCh <- upstreamResult{upstreams: upstreams, err: err}
	}()

	var config any
	if err := c.get(ctx, "/config/", &config); err != nil {
		s.Err = err
		return s
	}
	s.Reachable = true
	s.Routes = countHandles(config)
	s.Domains = collectDomains(config)

	res := <-upstreamCh
	if res.err != nil {
		s.UpstreamsErr = res.err
		return s
	}
	s.Upstreams = res.upstreams
	for _, u := range res.upstreams {
		if u.Fails == 0 {
			s.Healthy++
		}
		s.Requests += u.Requests
	}
	return s
}

// collectDomains 从 match.host / hosts / tls.subjects 里收集域名，去重并按稳定顺序返回：
// JSON 对象键排序后遍历，数组保持原顺序。这样多个 server / route 分支不会因 Go map
// 的随机迭代顺序在每次刷新时改变域名列表。
// 只用于列表展示，不把完整配置带出 package。
func collectDomains(v any) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				child := x[k]
				switch k {
				case "host", "hosts", "subjects":
					switch val := child.(type) {
					case string:
						add(val)
					case []any:
						for _, item := range val {
							if s, ok := item.(string); ok {
								add(s)
							}
						}
					}
				}
				walk(child)
			}
		case []any:
			for _, child := range x {
				walk(child)
			}
		}
	}
	walk(v)
	return out
}

// countHandles 递归统计配置里带 handle 的对象，作为“路由数”的保守近似。
func countHandles(v any) int {
	switch x := v.(type) {
	case map[string]any:
		n := 0
		if _, ok := x["handle"]; ok {
			n++
		}
		for _, child := range x {
			n += countHandles(child)
		}
		return n
	case []any:
		n := 0
		for _, child := range x {
			n += countHandles(child)
		}
		return n
	default:
		return 0
	}
}

// Systemd 读取只读的 systemd 状态；失败时返回错误交由弹窗降级。
func (c *Client) Systemd(ctx context.Context) (SystemdStatus, error) {
	out, err := c.run(ctx, "systemctl", "show", "caddy",
		"-p", "ActiveState", "-p", "SubState", "-p", "NRestarts")
	if err != nil {
		return SystemdStatus{}, fmt.Errorf("读取 systemd 状态失败：%w", err)
	}
	var st SystemdStatus
	for _, line := range strings.Split(string(out), "\n") {
		key, val, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch key {
		case "ActiveState":
			st.Active = val
		case "SubState":
			st.Sub = val
		case "NRestarts":
			st.Restarts = val
		}
	}
	if st.Active == "" {
		return SystemdStatus{}, fmt.Errorf("systemd 未返回 Caddy 状态")
	}
	return st, nil
}

// Reload 执行与 systemd ExecReload 相同的 `caddy reload`，失败时旧配置继续运行。
func (c *Client) Reload(ctx context.Context) error {
	admin := c.adminURL
	if u, err := url.Parse(c.adminURL); err == nil && u.Host != "" {
		admin = u.Host
	}
	out, err := c.run(ctx, c.command, "reload", "--config", c.configPath, "--force", "--address", admin)
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 300 {
			msg = msg[len(msg)-300:]
		}
		if msg != "" {
			return fmt.Errorf("Caddy 重载失败：%s", msg)
		}
		return fmt.Errorf("Caddy 重载失败：%w", err)
	}
	return nil
}
