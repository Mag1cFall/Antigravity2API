package app

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mag1cFall/Antigravity2API/internal/antigravity"
	"github.com/Mag1cFall/Antigravity2API/internal/requestdb"
)

type recordedLog struct {
	level   slog.Level
	message string
}

type levelCapture struct {
	mu      sync.Mutex
	entries []recordedLog
}

func (c *levelCapture) Enabled(context.Context, slog.Level) bool { return true }

func (c *levelCapture) Handle(_ context.Context, record slog.Record) error {
	record.Attrs(func(attr slog.Attr) bool {
		if attr.Key == "event" && attr.Value.String() == "request.progress" {
			c.mu.Lock()
			c.entries = append(c.entries, recordedLog{level: record.Level, message: record.Message})
			c.mu.Unlock()
		}
		return true
	})
	return nil
}

func (c *levelCapture) WithAttrs([]slog.Attr) slog.Handler { return c }
func (c *levelCapture) WithGroup(string) slog.Handler      { return c }

// TestWaitProgressLevels 验证正常思考等待与流中沉默记为 INFO、不落盘到账本 logs 表，未选定账户的排队等待仍记为 WARN
func TestWaitProgressLevels(t *testing.T) {
	oldStall, oldInterval := stallThreshold, progressInterval
	stallThreshold, progressInterval = 25*time.Millisecond, 50*time.Millisecond
	defer func() { stallThreshold, progressInterval = oldStall, oldInterval }()

	dbPath := filepath.Join(t.TempDir(), "requests.db")
	ledger, err := requestdb.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()

	h := newHub()
	var lv slog.LevelVar
	lv.Set(slog.LevelDebug)
	capture := &levelCapture{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewMultiHandler(capture, h.handler(&lv, ledger))))
	defer slog.SetDefault(previous)

	// 场景 1：已选定账户等待首个事件与流中思考沉默，均应为 INFO 且不入 logs 表
	trace := requestdb.NewTrace(time.Now(), requestdb.Row{ID: "req_think"})
	trace.SetAccount("alice@example.com")
	events, err := waitGenerate(context.Background(), trace, "gemini-4-neon", func() (<-chan antigravity.Event, error) {
		time.Sleep(40 * time.Millisecond)
		ch := make(chan antigravity.Event)
		go func() {
			defer close(ch)
			time.Sleep(40 * time.Millisecond)
			ch <- antigravity.Event{Kind: antigravity.EventReasoning, Text: "thinking"}
			time.Sleep(40 * time.Millisecond)
			ch <- antigravity.Event{Kind: antigravity.EventText, Text: "ok"}
			ch <- antigravity.Event{Kind: antigravity.EventFinish, FinishReason: "STOP"}
		}()
		return ch, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	observed := make(chan antigravity.Event)
	go func() {
		defer close(observed)
		relay(context.Background(), trace, "gemini-4-neon", events, observed)
	}()
	for range observed {
	}

	// 场景 2：未选定账户排队等待，应记为 WARN 并写入 logs 表
	queueTrace := requestdb.NewTrace(time.Now(), requestdb.Row{ID: "req_queue"})
	_, err = waitGenerate(context.Background(), queueTrace, "gemini-4-neon", func() (<-chan antigravity.Event, error) {
		time.Sleep(40 * time.Millisecond)
		ch := make(chan antigravity.Event)
		close(ch)
		return ch, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.Close(); err != nil {
		t.Fatal(err)
	}

	capture.mu.Lock()
	entries := append([]recordedLog(nil), capture.entries...)
	capture.mu.Unlock()

	var sawModelWait, sawFirstWait, sawContinueWait, sawResumed, sawQueueWarn bool
	for _, entry := range entries {
		switch {
		case strings.HasPrefix(entry.message, "等待模型输出 |"):
			sawModelWait = true
			if entry.level != slog.LevelInfo {
				t.Errorf("等待模型输出级别 = %v，期望 INFO", entry.level)
			}
		case strings.HasPrefix(entry.message, "上游首事件等待 |"):
			sawFirstWait = true
			if entry.level != slog.LevelInfo {
				t.Errorf("上游首事件等待级别 = %v，期望 INFO", entry.level)
			}
		case strings.HasPrefix(entry.message, "等待模型继续输出 |"):
			sawContinueWait = true
			if entry.level != slog.LevelInfo {
				t.Errorf("等待模型继续输出级别 = %v，期望 INFO", entry.level)
			}
		case strings.HasPrefix(entry.message, "模型继续输出 |"):
			sawResumed = true
			if entry.level != slog.LevelInfo {
				t.Errorf("模型继续输出级别 = %v，期望 INFO", entry.level)
			}
		case strings.HasPrefix(entry.message, "排队等待 |"):
			sawQueueWarn = true
			if entry.level != slog.LevelWarn {
				t.Errorf("排队等待级别 = %v，期望 WARN", entry.level)
			}
		}
	}
	if !sawModelWait || !sawFirstWait || !sawContinueWait || !sawResumed || !sawQueueWarn {
		t.Fatalf("未观察到全部进度日志：modelWait=%v firstWait=%v continueWait=%v resumed=%v queueWarn=%v entries=%+v",
			sawModelWait, sawFirstWait, sawContinueWait, sawResumed, sawQueueWarn, entries)
	}

	reopened, err := requestdb.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	saved, _, err := reopened.Logs(context.Background(), requestdb.LogQuery{
		From:  time.Now().Add(-time.Hour),
		To:    time.Now().Add(time.Hour),
		Limit: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(saved) == 0 {
		t.Fatal("期望排队等待 WARN 写入 logs 表")
	}
	for _, entry := range saved {
		if !strings.HasPrefix(entry.Message, "排队等待 |") {
			t.Errorf("logs 表中出现非排队等待的进度日志：level=%s msg=%q", entry.Level, entry.Message)
		}
	}
}
