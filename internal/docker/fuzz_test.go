package docker

import (
	"bytes"
	"strings"
	"testing"
)

func FuzzDecodeLogs(f *testing.F) {
	f.Add([]byte("plain tty log\n"), true, false)
	f.Add(append(logFrame(1, "stdout\n"), logFrame(2, "stderr\n")...), false, false)
	f.Add([]byte{1, 0, 0, 0, 0, 0, 0, 5, 'h', 'e', 'l', 'l', 'o'}, false, true)
	f.Fuzz(func(t *testing.T, data []byte, tty, startsMidStream bool) {
		lines, _ := decodeLogs(data, tty, startsMidStream)
		for _, line := range lines {
			if strings.ContainsRune(line, '\x00') {
				t.Fatalf("解码结果残留 NUL：%q", line)
			}
		}
	})
}

func FuzzReadLogTail(f *testing.F) {
	f.Add([]byte("0123456789"), 8, 10)
	f.Add(bytes.Repeat([]byte("abcdef"), 1000), 32, 4096)
	f.Fuzz(func(t *testing.T, data []byte, keepSeed, limitSeed int) {
		keep := int(uint(keepSeed)%8192) + 1
		limit := int(uint(limitSeed)%65536) + 1
		got, _, err := readLogTail(bytes.NewReader(data), keep, limit)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) > keep {
			t.Fatalf("尾读长度 %d 超过 keep %d", len(got), keep)
		}
		consumed := min(len(data), limit)
		if len(got) > 0 && !bytes.HasSuffix(data[:consumed], got) {
			t.Fatalf("尾读 %q 不是已消费前缀的后缀", got)
		}
	})
}
