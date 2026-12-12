package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func fakeVersion(w http.ResponseWriter, _ *http.Request) {
	_, _ = w.Write([]byte(`{"ApiVersion":"1.56"}`))
}

func TestCollectorStatsAndCPU(t *testing.T) {
	var calls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/version", fakeVersion)
	mux.HandleFunc("/v1.56/containers/json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[
			{"Id":"c1","Names":["/web"],"Image":"img/web","State":"running","Status":"Up 2 hours"},
			{"Id":"c2","Names":["/api"],"Image":"img/api","State":"exited","Status":"Exited (0) 1 hour ago"}
		]`))
	})
	mux.HandleFunc("/v1.56/containers/c1/stats", func(w http.ResponseWriter, _ *http.Request) {
		n := calls.Add(1)
		total, system := uint64(1_000_000_000), uint64(10_000_000_000)
		if n > 1 {
			total, system = 2_000_000_000, 18_000_000_000
		}
		_, _ = fmt.Fprintf(w, `{
			"cpu_stats":{"cpu_usage":{"total_usage":%d},"system_cpu_usage":%d,"online_cpus":8},
			"memory_stats":{"usage":300,"limit":1000,"stats":{"inactive_file":100}},
			"pids_stats":{"current":5},
			"networks":{"eth0":{"rx_bytes":100,"tx_bytes":200}},
			"blkio_stats":{"io_service_bytes_recursive":[{"op":"read","value":300},{"op":"write","value":400}]}
		}`, total, system)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	col := NewCollectorWithClient(newClientWithBase(srv.URL, srv.Client()))
	ctx := context.Background()
	first := col.Refresh(ctx)
	if first.Err != nil {
		t.Fatalf("第一次刷新：%v", first.Err)
	}
	if first.Total != 2 || first.Running != 1 {
		t.Fatalf("计数 = %d/%d, want 2/1", first.Total, first.Running)
	}
	c := first.Containers[0]
	if c.Name != "web" || !c.Running || !c.HasStats {
		t.Fatalf("第一个容器 = %+v", c)
	}
	if c.HasCPU {
		t.Errorf("第一次采样不该有 CPU%%（没有基线）：%+v", c)
	}
	if c.MemUsage != 200 || c.MemPercent != 20 {
		t.Errorf("内存 = %d (%.1f%%), want 200/20%%", c.MemUsage, c.MemPercent)
	}
	if c.NetRx != 100 || c.NetTx != 200 || c.BlockRead != 300 || c.BlockWrite != 400 || c.PIDs != 5 {
		t.Errorf("I/O/PIDs = %+v", c)
	}

	second := col.Refresh(ctx)
	if second.Err != nil {
		t.Fatalf("第二次刷新：%v", second.Err)
	}
	c = second.Containers[0]
	if !c.HasCPU || c.CPUPercent != 100 {
		t.Fatalf("第二次 CPU = %v/%v, want 100%%", c.CPUPercent, c.HasCPU)
	}
	if second.CPUPercent != 100 || second.MemUsage != 200 {
		t.Errorf("聚合 = CPU %.1f mem %d", second.CPUPercent, second.MemUsage)
	}
	if top, ok := second.BusiestCPU(); !ok || top.ID != "c1" {
		t.Errorf("BusiestCPU = %+v/%v", top, ok)
	}
}

func TestCollectorStatsConcurrencyLimit(t *testing.T) {
	const containers = 24
	var inFlight, peak, calls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/version", fakeVersion)
	mux.HandleFunc("/v1.56/containers/json", func(w http.ResponseWriter, _ *http.Request) {
		var b strings.Builder
		b.WriteString("[")
		for i := 0; i < containers; i++ {
			if i > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `{"Id":"c%02d","Names":["/c%02d"],"State":"running"}`, i, i)
		}
		b.WriteString("]")
		_, _ = w.Write([]byte(b.String()))
	})
	mux.HandleFunc("/v1.56/containers/", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/stats") {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		cur := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			old := peak.Load()
			if cur <= old || peak.CompareAndSwap(old, cur) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		_, _ = w.Write([]byte(`{
			"cpu_stats":{"cpu_usage":{"total_usage":1},"system_cpu_usage":0},
			"memory_stats":{"usage":0,"limit":0}
		}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	snap := NewCollectorWithClient(newClientWithBase(srv.URL, srv.Client())).Refresh(context.Background())
	if snap.Err != nil {
		t.Fatal(snap.Err)
	}
	if got := calls.Load(); got != containers {
		t.Fatalf("统计请求 = %d, want %d", got, containers)
	}
	if got := peak.Load(); got > StatsConcurrency {
		t.Fatalf("统计并发峰值 = %d, want <= %d", got, StatsConcurrency)
	} else if got < 2 {
		t.Fatalf("统计并发峰值 = %d, worker pool 没有并发执行", got)
	}
}

func TestActions(t *testing.T) {
	var got []string
	var mu sync.Mutex
	mux := http.NewServeMux()
	mux.HandleFunc("/version", fakeVersion)
	for _, act := range []string{"start", "stop", "restart"} {
		act := act
		mux.HandleFunc("/v1.56/containers/c1/"+act, func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			got = append(got, r.Method+" "+r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		})
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	cl := newClientWithBase(srv.URL, srv.Client())
	for _, act := range []Action{ActionStart, ActionStop, ActionRestart} {
		if err := cl.Act(context.Background(), "c1", act); err != nil {
			t.Fatalf("%s: %v", act, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 3 || !strings.HasPrefix(got[0], "POST ") {
		t.Errorf("动作请求 = %v", got)
	}
	if err := cl.Act(context.Background(), "c1", Action("rm")); err == nil {
		t.Error("不允许的动作没有报错")
	}
}

func TestActionUsesLongerClientTimeout(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/version", fakeVersion)
	mux.HandleFunc("/v1.56/containers/c1/restart", func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(50 * time.Millisecond)
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	fast := srv.Client()
	fast.Timeout = 10 * time.Millisecond
	slow := &http.Client{Transport: srv.Client().Transport}
	cl := &Client{base: srv.URL, hc: fast, actHC: slow}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := cl.Act(ctx, "c1", ActionRestart); err != nil {
		t.Fatalf("重启不应被普通查询超时截断：%v", err)
	}
}

func TestNewClientUsesActionTimeout(t *testing.T) {
	cl := NewClientAt("/tmp/nonexistent-docker.sock")
	if cl.actHC == nil || cl.actHC.Timeout != ActionTimeout {
		t.Fatalf("action timeout = %v, want %v", cl.actHC, ActionTimeout)
	}
	if cl.actHC.Timeout <= cl.hc.Timeout {
		t.Fatalf("动作超时 %v 应大于普通查询超时 %v", cl.actHC.Timeout, cl.hc.Timeout)
	}
}

// TestRealDockerRestart 是显式开启的真实 daemon 集成检查；默认跳过，避免日常测试碰用户容器。
// 运行前必须把一次性容器 ID 放进 WL_TEST_CONTAINER_ID。
func TestRealDockerRestart(t *testing.T) {
	id := os.Getenv("WL_TEST_CONTAINER_ID")
	if id == "" {
		t.Skip("未指定 WL_TEST_CONTAINER_ID")
	}
	ctx, cancel := context.WithTimeout(context.Background(), ActionTimeout)
	defer cancel()
	if err := NewClient().Act(ctx, id, ActionRestart); err != nil {
		t.Fatalf("真实 Docker 重启失败：%v", err)
	}
}

func TestActionError(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/version", fakeVersion)
	mux.HandleFunc("/v1.56/containers/c1/stop", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"boom"}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	err := newClientWithBase(srv.URL, srv.Client()).Act(context.Background(), "c1", ActionStop)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("错误 = %v, want 含 boom", err)
	}
}

func logFrame(stream byte, s string) []byte {
	b := make([]byte, 8+len(s))
	b[0] = stream
	binary.BigEndian.PutUint32(b[4:8], uint32(len(s)))
	copy(b[8:], s)
	return b
}

func TestLogsMultiplexAndTTY(t *testing.T) {
	for _, tc := range []struct {
		name string
		tty  bool
		body []byte
		want []string
	}{
		{
			name: "non-tty",
			body: append(logFrame(1, "hello\nwarn\n"), logFrame(2, "err\n")...),
			want: []string{"hello", "warn", "err"},
		},
		{
			name: "tty",
			tty:  true,
			body: []byte("\x1b[31mred\x1b[0m\nline2\n"),
			want: []string{"red", "line2"},
		},
		{
			name: "tty-control",
			tty:  true,
			body: []byte("a\tb\x01c\n"),
			want: []string{"a    bc"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("/version", fakeVersion)
			mux.HandleFunc("/v1.56/containers/c1/json", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprintf(w, `{"Config":{"Tty":%v}}`, tc.tty)
			})
			mux.HandleFunc("/v1.56/containers/c1/logs", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write(tc.body)
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()
			got, err := newClientWithBase(srv.URL, srv.Client()).Logs(context.Background(), "c1", 200)
			if err != nil {
				t.Fatalf("Logs: %v", err)
			}
			if strings.Join(got.Lines, "|") != strings.Join(tc.want, "|") {
				t.Errorf("lines = %q, want %q", got.Lines, tc.want)
			}
			if got.Truncated {
				t.Error("不该 truncated")
			}
		})
	}
}

func TestLogsTailAndTruncate(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/version", fakeVersion)
	mux.HandleFunc("/v1.56/containers/c1/json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"Config":{"Tty":true}}`))
	})
	mux.HandleFunc("/v1.56/containers/c1/logs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("old\nnew\n"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	got, err := newClientWithBase(srv.URL, srv.Client()).Logs(context.Background(), "c1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Lines) != 1 || got.Lines[0] != "new" || !got.Truncated {
		t.Fatalf("tail 1 = %+v", got)
	}
}

func TestLogsLargeMultiplexKeepsWholeFrames(t *testing.T) {
	var body []byte
	for i := 0; i < 320; i++ {
		line := fmt.Sprintf("line-%03d %s\n", i, strings.Repeat("x", 1024))
		body = append(body, logFrame(1, line)...)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/version", fakeVersion)
	mux.HandleFunc("/v1.56/containers/c1/json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"Config":{"Tty":false}}`))
	})
	mux.HandleFunc("/v1.56/containers/c1/logs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	got, err := newClientWithBase(srv.URL, srv.Client()).Logs(context.Background(), "c1", 500)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Truncated {
		t.Fatal("超过字节上限后应标记 truncated")
	}
	if len(got.Lines) < 200 {
		t.Fatalf("保留行数 = %d，过少", len(got.Lines))
	}
	for i, line := range got.Lines {
		if !strings.HasPrefix(line, "line-") || strings.ContainsRune(line, '\x00') {
			t.Fatalf("第 %d 行被帧头污染: %q", i, line)
		}
	}
	if !strings.HasPrefix(got.Lines[len(got.Lines)-1], "line-319 ") {
		t.Fatalf("末行 = %q，want line-319", got.Lines[len(got.Lines)-1])
	}
}

func TestLogsDropsIncompleteTrailingFrame(t *testing.T) {
	body := append(logFrame(1, "complete\n"), []byte{1, 0, 0, 0, 0}...)
	mux := http.NewServeMux()
	mux.HandleFunc("/version", fakeVersion)
	mux.HandleFunc("/v1.56/containers/c1/json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"Config":{"Tty":false}}`))
	})
	mux.HandleFunc("/v1.56/containers/c1/logs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	got, err := newClientWithBase(srv.URL, srv.Client()).Logs(context.Background(), "c1", 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Lines) != 1 || got.Lines[0] != "complete" {
		t.Fatalf("lines = %#v", got.Lines)
	}
	if !got.Truncated {
		t.Fatal("截断的尾帧应标记 truncated")
	}
}

func TestReadLogTailKeepsNewestBytes(t *testing.T) {
	data := []byte("0123456789abcdefghij")
	got, truncated, err := readLogTail(bytes.NewReader(data), 8, len(data))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "cdefghij" {
		t.Fatalf("tail = %q, want cdefghij", got)
	}
	if !truncated {
		t.Fatal("丢弃开头字节后应标记 truncated")
	}
}

func TestReadLogTailHonorsReadLimit(t *testing.T) {
	input := bytes.Repeat([]byte("0123456789"), 10)
	r := bytes.NewReader(input)
	got, truncated, err := readLogTail(r, 8, 32)
	if err != nil {
		t.Fatal(err)
	}
	if want := input[24:32]; !bytes.Equal(got, want) {
		t.Fatalf("tail = %q, want %q", got, want)
	}
	if r.Len() != len(input)-32 {
		t.Fatalf("剩余 %d 字节, want %d", r.Len(), len(input)-32)
	}
	if !truncated {
		t.Fatal("达到读取上限后应标记 truncated")
	}
}

func TestReadLogTailWrapsLargeStream(t *testing.T) {
	data := make([]byte, 100_000)
	for i := range data {
		data[i] = byte('a' + i%26)
	}
	got, truncated, err := readLogTail(bytes.NewReader(data), 1000, len(data))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data[len(data)-1000:]) {
		t.Fatal("环形缓冲回绕后内容顺序错误")
	}
	if !truncated {
		t.Fatal("丢弃开头字节后应标记 truncated")
	}
}

func TestDecodeLogsRecoversAfterMidFrameTail(t *testing.T) {
	body := append(logFrame(1, "old1\n"), logFrame(1, "old2\n")...)
	body = append(body, logFrame(1, "keep1\n")...)
	body = append(body, logFrame(1, "keep2\n")...)

	tail, truncated, err := readLogTail(bytes.NewReader(body), 30, len(body))
	if err != nil {
		t.Fatal(err)
	}
	if !truncated {
		t.Fatal("预期尾读标记 truncated")
	}
	lines, _ := decodeLogs(tail, false, truncated)
	if strings.Join(lines, "|") != "keep1|keep2" {
		t.Fatalf("lines = %#v, want keep1/keep2", lines)
	}

	tail, _, err = readLogTail(bytes.NewReader(body), 24, len(body))
	if err != nil {
		t.Fatal(err)
	}
	lines, _ = decodeLogs(tail, false, true)
	if strings.Join(lines, "|") != "keep2" {
		t.Fatalf("帧头中间开始 tail 后 lines = %#v, want keep2", lines)
	}
}

func TestDecodeLogsTTYDropsPartialFirstLine(t *testing.T) {
	body := []byte("first\nsecond\nthird\n")
	tail, truncated, err := readLogTail(bytes.NewReader(body), 10, len(body))
	if err != nil {
		t.Fatal(err)
	}
	if string(tail) != "ond\nthird\n" {
		t.Fatalf("tail = %q", tail)
	}
	lines, incomplete := decodeLogs(tail, true, truncated)
	if strings.Join(lines, "|") != "third" {
		t.Fatalf("lines = %#v, want third", lines)
	}
	if !incomplete {
		t.Fatal("半行尾读应标记 incomplete")
	}
}

func TestUnixSocketTransport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "docker.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/version", fakeVersion)
	mux.HandleFunc("/v1.56/containers/json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"Id":"c1","Names":["/web"],"State":"running"}]`))
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	list, err := NewClientAt(path).List(context.Background())
	if err != nil {
		t.Fatalf("Unix socket 列表：%v", err)
	}
	if len(list) != 1 || list[0].Name != "web" {
		t.Fatalf("列表 = %+v", list)
	}
}

func TestSnapshotJSONShape(t *testing.T) {
	// 只是一个编译期/回归哨兵：Container 的主要字段名保持稳定，方便 monitor 渲染。
	b, err := json.Marshal(Container{ID: "c1", Name: "web", CPUPercent: 12.5, MemUsage: 1})
	if err != nil || !strings.Contains(string(b), `"Name":"web"`) {
		t.Fatalf("json = %s, err %v", b, err)
	}
}
