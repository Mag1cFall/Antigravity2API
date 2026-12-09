package logging

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLoggerCompressAndCrashCap 验证轮转日志开启 gzip 压缩且超过上限的 crash.log 在启动时截留末尾并保留上次崩溃首行
func TestLoggerCompressAndCrashCap(t *testing.T) {
	dir := t.TempDir()
	crashPath := filepath.Join(dir, CrashFileName)
	var content bytes.Buffer
	line := strings.Repeat("x", 1023) + "\n"
	for content.Len() <= crashMaxBytes+200*1024 {
		content.WriteString(line)
	}
	content.WriteString(crashMarker + "2026-12-09T00:00:00Z ===\n")
	content.WriteString("panic: boom\nstack trace\n")
	if err := os.WriteFile(crashPath, content.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	logger, err := New(dir, "info", "json", true, 50)
	if err != nil {
		t.Fatal(err)
	}
	defer logger.Close()

	if got := logger.Crashed(); got != "panic: boom" {
		t.Fatalf("Crashed() = %q，期望 panic: boom", got)
	}
	if !logger.file.Compress {
		t.Fatal("轮转日志未开启 Compress")
	}
	info, err := os.Stat(crashPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > crashMaxBytes {
		t.Fatalf("crash.log 大小 = %d，超过上限 %d", info.Size(), crashMaxBytes)
	}
	trimmed, err := os.ReadFile(crashPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(trimmed, []byte("panic: boom")) {
		t.Fatal("截留后的 crash.log 丢失了最近的崩溃记录")
	}
}
