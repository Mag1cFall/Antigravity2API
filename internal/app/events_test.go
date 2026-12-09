package app

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mag1cFall/Antigravity2API/internal/logging"
	"github.com/Mag1cFall/Antigravity2API/internal/requestdb"
)

// TestHubBeginAfterEndDropped 复现 #11：请求已通过 end 移除后，迟到的 begin 推送必须被丢弃，不再把已结束请求推回进行中列表
func TestHubBeginAfterEndDropped(t *testing.T) {
	h := newHub()
	sub := h.subscribe()
	defer h.unsubscribe(sub)
	// 排空初始 ready
	<-sub

	id := "req_issue11"
	trace := requestdb.NewTrace(time.Now(), requestdb.Row{ID: id, Model: "gemini-4-neon"})
	h.track(id, &activeRequest{trace: trace})

	running := requestdb.Row{ID: id, State: requestdb.StateRunning, Model: "gemini-4-neon"}
	finished := requestdb.Row{ID: id, State: requestdb.StateCompleted, Model: "gemini-4-neon", Status: 200}

	h.begin(running)
	h.end(id, finished)
	// 模拟竞态：end 之后迟到的 watch 回调再次调用 begin
	h.begin(running)

	var seen []string
	for {
		select {
		case ev := <-sub:
			if ev.Type == "request" {
				seen = append(seen, ev.Data.(requestdb.Row).State)
			}
		default:
			goto done
		}
	}
done:
	if len(seen) != 2 || seen[0] != requestdb.StateRunning || seen[1] != requestdb.StateCompleted {
		t.Fatalf("期望顺序 [running completed]，实际 %v", seen)
	}
}

// TestHubBeginEndConcurrent 并发调用 begin 与 end 时，最后一个发出的该请求事件必为终态而非 running
func TestHubBeginEndConcurrent(t *testing.T) {
	for range 200 {
		h := newHub()
		sub := h.subscribe()
		<-sub
		id := "req_race"
		trace := requestdb.NewTrace(time.Now(), requestdb.Row{ID: id})
		h.track(id, &activeRequest{trace: trace})

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			h.begin(requestdb.Row{ID: id, State: requestdb.StateRunning})
		}()
		go func() {
			defer wg.Done()
			h.end(id, requestdb.Row{ID: id, State: requestdb.StateCompleted})
		}()
		wg.Wait()

		var last string
		for {
			select {
			case ev := <-sub:
				if ev.Type == "request" {
					last = ev.Data.(requestdb.Row).State
				}
			default:
				goto checked
			}
		}
	checked:
		h.unsubscribe(sub)
		if last != requestdb.StateCompleted {
			t.Fatalf("最后一条事件应为 completed，实际 %q", last)
		}
	}
}

// TestAccessLogLevelAndRequestID 验证管理接口成功降为 DEBUG，且未写入账本的访问行不附带 request_id
func TestAccessLogLevelAndRequestID(t *testing.T) {
	h := newHub()
	levelVar := &slog.LevelVar{}
	levelVar.Set(slog.LevelDebug)
	logger := slog.New(h.handler(levelVar, nil))
	prev := slog.Default()
	slog.SetDefault(logger)
	defer slog.SetDefault(prev)

	s := &server{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/accounts", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		markRecorded(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	handler := s.access(mux)

	for _, tc := range []struct {
		method    string
		path      string
		wantLevel string
		wantReqID bool
	}{
		{"GET", "/api/accounts", "DEBUG", false},
		{"GET", "/v1/models", "INFO", false},
		{"POST", "/v1/chat/completions", "INFO", true},
	} {
		h.clearLogs(time.Now())
		req := httptest.NewRequest(tc.method, tc.path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		h.mu.Lock()
		logs := append([]requestdb.Log(nil), h.logs...)
		h.mu.Unlock()
		if len(logs) != 1 {
			t.Fatalf("%s %s 期望 1 条日志，实际 %d", tc.method, tc.path, len(logs))
		}
		if logs[0].Level != tc.wantLevel {
			t.Errorf("%s %s 期望级别 %s，实际 %s", tc.method, tc.path, tc.wantLevel, logs[0].Level)
		}
		if (logs[0].RequestID != "") != tc.wantReqID {
			t.Errorf("%s %s 期望 hasRequestID=%v，实际 request_id=%q", tc.method, tc.path, tc.wantReqID, logs[0].RequestID)
		}
	}

	// 验证未入账上下文中带 request_id 不会污染其他日志
	ctx := withRecorded(logging.WithRequestID(context.Background(), "req_nope"), &atomic.Bool{})
	h.clearLogs(time.Now())
	slog.InfoContext(ctx, "管理操作日志", "source", "auth")
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.logs) != 1 || h.logs[0].RequestID != "" {
		t.Fatalf("未入账请求的管理日志不应携带 request_id，实际 %+v", h.logs)
	}
}
