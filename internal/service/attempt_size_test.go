package service

import (
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Mag1cFall/Antigravity2API/internal/antigravity"
	"github.com/Mag1cFall/Antigravity2API/internal/requestdb"
)

// TestAttemptPreservesOriginalBodySizeAndUTF8 验证超过 ExchangeBodyLimit 的上游请求与响应正文在账本中保留原始字节数，并在截断处裁剪不完整的 UTF-8 边界
func TestAttemptPreservesOriginalBodySizeAndUTF8(t *testing.T) {
	// 构造恰好在 64 KiB 处落入 3 字节中文字符中间的正文（65536 % 3 == 1）
	raw := []byte(strings.Repeat("汉", 22000))
	if utf8.Valid(raw[:antigravity.ExchangeBodyLimit]) {
		t.Fatal("test fixture must split a UTF-8 rune at ExchangeBodyLimit")
	}

	exchange := &antigravity.Exchange{
		URL:          "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse",
		Request:      append([]byte(nil), raw[:antigravity.ExchangeBodyLimit]...),
		RequestSize:  int64(len(raw)),
		Response:     append([]byte(nil), raw[:antigravity.ExchangeBodyLimit]...),
		ResponseSize: int64(len(raw)),
	}

	now := time.Now()
	trace := requestdb.NewTrace(now, requestdb.Row{ID: "req-size-1"})
	trace.AddAttempt(attempt("acc-1", exchange, now, nil, antigravity.Event{Kind: antigravity.EventFinish, FinishReason: "STOP"}))
	entry := trace.Finish(now, http.StatusOK, nil, "STOP", true)

	if len(entry.Upstream) != 1 {
		t.Fatalf("len(entry.Upstream) = %d, want 1", len(entry.Upstream))
	}
	body := entry.Upstream[0]
	if body.RequestSize != int64(len(raw)) {
		t.Fatalf("Upstream[0].RequestSize = %d, want %d", body.RequestSize, len(raw))
	}
	if body.ResponseSize != int64(len(raw)) {
		t.Fatalf("Upstream[0].ResponseSize = %d, want %d", body.ResponseSize, len(raw))
	}
	if !utf8.ValidString(body.Request) {
		t.Fatalf("Upstream[0].Request ends with invalid UTF-8 (len=%d)", len(body.Request))
	}
	if !utf8.ValidString(body.Response) {
		t.Fatalf("Upstream[0].Response ends with invalid UTF-8 (len=%d)", len(body.Response))
	}
	if len(body.Request) >= antigravity.ExchangeBodyLimit || len(body.Response) >= antigravity.ExchangeBodyLimit {
		t.Fatalf("expected truncated UTF-8 rune trimmed below %d, got req=%d resp=%d", antigravity.ExchangeBodyLimit, len(body.Request), len(body.Response))
	}
}
