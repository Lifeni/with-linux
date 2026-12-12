package docker

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxLogBytes  = 256 << 10
	readLogLimit = 4 << 20
	maxLogRead   = 64 << 20
)

// Logs 是最近一次日志读取结果；只在内存里保留，不落盘。
type Logs struct {
	Lines     []string
	Truncated bool
}

var (
	ansiLogRE = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]|\x1b\\][^\x07]*(?:\x07|\x1b\\\\)")
	ctrlLogRE = regexp.MustCompile(`[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]`)
)

// Logs 读取容器尾部日志。非 TTY 容器按 Docker 多路复用帧解析，TTY 容器按原始流处理。
func (c *Client) Logs(ctx context.Context, id string, tail int) (Logs, error) {
	if id == "" {
		return Logs{}, fmt.Errorf("容器 ID 为空")
	}
	if tail <= 0 {
		tail = 200
	}
	if tail > 500 {
		tail = 500
	}

	var info struct {
		Config struct {
			Tty bool `json:"Tty"`
		} `json:"Config"`
	}
	if err := c.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/json", &info); err != nil {
		return Logs{}, err
	}

	q := url.Values{}
	q.Set("stdout", "1")
	q.Set("stderr", "1")
	q.Set("timestamps", "0")
	q.Set("tail", strconv.Itoa(tail))
	path := "/containers/" + url.PathEscape(id) + "/logs?" + q.Encode()
	data, truncated, err := c.raw(ctx, http.MethodGet, path)
	if err != nil {
		return Logs{}, err
	}

	lines, incomplete := decodeLogs(data, info.Config.Tty, truncated)
	truncated = truncated || incomplete
	if len(lines) > tail {
		lines = lines[len(lines)-tail:]
		truncated = true
	}
	if capped, ok := capLogLines(lines, maxLogBytes); ok {
		lines = capped
		truncated = true
	}
	return Logs{Lines: lines, Truncated: truncated}, nil
}

func (c *Client) raw(ctx context.Context, method, path string) ([]byte, bool, error) {
	c.ensureVersion(ctx)
	resp, err := c.request(ctx, method, c.prefix+path)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false, responseError(resp)
	}
	data, truncated, err := readLogTail(resp.Body, readLogLimit, maxLogRead)
	if err != nil {
		return nil, false, fmt.Errorf("读取 Docker 日志失败：%w", err)
	}
	return data, truncated, nil
}

// readLogTail 保留响应末尾 keep 字节；最多消费 maxRead 字节，避免异常流无限占用内存。
func readLogTail(r io.Reader, keep, maxRead int) ([]byte, bool, error) {
	if keep <= 0 || maxRead <= 0 {
		return nil, false, nil
	}
	ring := make([]byte, keep)
	chunk := make([]byte, min(32<<10, maxRead))
	total := 0
	filled := 0
	pos := 0
	for total < maxRead {
		n, err := r.Read(chunk[:min(len(chunk), maxRead-total)])
		if n > 0 {
			total += n
			p := chunk[:n]
			if n >= keep {
				copy(ring, p[n-keep:])
				filled = keep
				pos = 0
			} else {
				first := min(n, keep-pos)
				copy(ring[pos:], p[:first])
				if rest := n - first; rest > 0 {
					copy(ring, p[first:])
				}
				pos = (pos + n) % keep
				filled = min(filled+n, keep)
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false, err
		}
	}
	if filled == 0 {
		return nil, total > 0, nil
	}
	if filled < keep {
		return append([]byte(nil), ring[:filled]...), total >= maxRead, nil
	}
	out := make([]byte, keep)
	copy(out, ring[pos:])
	copy(out[keep-pos:], ring[:pos])
	return out, total > keep || total >= maxRead, nil
}

func decodeLogs(data []byte, tty bool, startsMidStream bool) ([]string, bool) {
	if startsMidStream && len(data) > 0 {
		if tty {
			lines := splitLogLines(data)
			if len(lines) > 0 {
				lines = lines[1:] // 尾读可能从半行开始，丢掉第一个不完整行
			}
			return lines, true
		}
		data = firstCompleteFrame(data)
		if data == nil {
			return nil, true
		}
	}
	if tty {
		return splitLogLines(data), false
	}
	var out []string
	sawFrame := false
	for len(data) > 0 {
		if len(data) < 8 || !validLogHeader(data[:8]) {
			if !sawFrame {
				return splitLogLines(data), false
			}
			return out, true
		}
		n := int(binary.BigEndian.Uint32(data[4:8]))
		if n < 0 || 8+n > len(data) {
			return out, true
		}
		out = append(out, splitLogLines(data[8:8+n])...)
		sawFrame = true
		data = data[8+n:]
	}
	return out, false
}

// firstCompleteFrame 在尾读数据中寻找第一个完整的 Docker 多路复用帧头。
func firstCompleteFrame(data []byte) []byte {
	for i := 0; i+8 <= len(data); i++ {
		header := data[i : i+8]
		if !validLogHeader(header) {
			continue
		}
		n := int(binary.BigEndian.Uint32(header[4:8]))
		if n >= 0 && 8+n <= len(data)-i {
			return data[i:]
		}
	}
	return nil
}

// capLogLines 只从完整行边界裁掉旧日志，保留最新内容；单行本身超限时保留其末尾。
func capLogLines(lines []string, maxBytes int) ([]string, bool) {
	if maxBytes <= 0 || len(lines) == 0 {
		return lines, false
	}
	used := 0
	start := len(lines)
	for start > 0 {
		n := len(lines[start-1]) + 1
		if used+n > maxBytes {
			break
		}
		used += n
		start--
	}
	if start == 0 {
		return lines, false
	}
	if start == len(lines) {
		last := lines[len(lines)-1]
		if len(last) > maxBytes {
			last = last[len(last)-maxBytes:]
			for len(last) > 0 && !utf8.ValidString(last) {
				last = last[1:]
			}
		}
		return []string{last}, true
	}
	return lines[start:], true
}

func validLogHeader(h []byte) bool {
	return len(h) >= 8 && h[0] <= 2 && h[1] == 0 && h[2] == 0 && h[3] == 0
}

func splitLogLines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	text := ansiLogRE.ReplaceAllString(string(data), "")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "")
	text = strings.ReplaceAll(text, "\t", "    ")
	text = ctrlLogRE.ReplaceAllString(text, "")
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}
