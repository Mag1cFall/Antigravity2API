package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/Mag1cFall/Antigravity2API/internal/requestdb"
)

// TestClearLogsKeepsLaterEntries 验证清空日志只删除 before 时刻及之前的记录：内存与账本中在它之后写入的日志保留
func TestClearLogsKeepsLaterEntries(t *testing.T) {
	ledger, err := requestdb.Open(filepath.Join(t.TempDir(), "requests.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	s := &server{events: newHub(), ledger: ledger}
	seen := time.Now().UTC().Truncate(time.Millisecond)
	for index, message := range []string{"cleared 1", "cleared 2", "written during the undo window"} {
		entry := requestdb.Log{Time: seen.Add(time.Duration(index-1) * time.Second), Level: "ERROR", Source: "service", Message: message}
		s.events.log(entry)
		ledger.RecordLog(entry)
	}
	saved := func() []requestdb.Log {
		items, _, err := ledger.Logs(context.Background(), requestdb.LogQuery{From: seen.Add(-time.Hour), To: seen.Add(time.Hour), Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		return items
	}
	for deadline := time.Now().Add(5 * time.Second); len(saved()) != 3; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("logs not saved: %+v", saved())
		}
	}
	response := httptest.NewRecorder()
	s.clearLogs(response, httptest.NewRequest(http.MethodDelete, "/api/logs?before="+url.QueryEscape(seen.Format(time.RFC3339Nano)), nil))
	if response.Code != http.StatusNoContent {
		t.Fatalf("clear = %d %s", response.Code, response.Body)
	}
	if items := saved(); len(items) != 1 || items[0].Message != "written during the undo window" {
		t.Errorf("saved logs after clear = %+v", items)
	}
	s.events.mu.Lock()
	defer s.events.mu.Unlock()
	if len(s.events.logs) != 1 || s.events.logs[0].Message != "written during the undo window" {
		t.Errorf("live logs after clear = %+v", s.events.logs)
	}
}
