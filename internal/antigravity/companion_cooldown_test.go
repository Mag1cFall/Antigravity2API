package antigravity

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestFetchConfigCooldownPreservesExperimentSource 验证 fetchConfig 处于权限冷却期时保留上一次成功的开关来源，不切换到空的 aicode 表
func TestFetchConfigCooldownPreservesExperimentSource(t *testing.T) {
	var fetchCalls, listCalls atomic.Int32
	client := &Client{
		base:   EndpointDaily,
		device: Device{OS: "windows", Arch: "amd64"},
		http: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(r.URL.Path, "listExperiments"):
				listCalls.Add(1)
				body := `{"flags":[{"name":"use-aicode-mendel","boolValue":true},{"name":"generic-system-prompt","boolValue":true}]}`
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			case strings.Contains(r.URL.Path, "fetchConfig"):
				fetchCalls.Add(1)
				body := `{"error":{"code":403,"message":"Request had insufficient authentication scopes.","status":"PERMISSION_DENIED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"ACCESS_TOKEN_SCOPE_INSUFFICIENT"}]}}`
				return &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			default:
				return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
			}
		})},
	}

	ctx := context.Background()
	if err := client.listExperiments(ctx); err != nil {
		t.Fatalf("listExperiments: %v", err)
	}
	if !client.routed() {
		t.Fatal("expected routed=true from listExperiments")
	}

	// 第 1 轮：fetchConfig 返回 403 ACCESS_TOKEN_SCOPE_INSUFFICIENT，进入冷却并回退 listExperiments
	client.configure(ctx, true, false)
	if !client.aicodeScopeBlocked() {
		t.Fatal("expected aicode scope cooldown after 403 ACCESS_TOKEN_SCOPE_INSUFFICIENT")
	}
	if !client.Experiments()["generic-system-prompt"] {
		t.Fatalf("round 1 experiments = %v, want generic-system-prompt=true", client.Experiments())
	}

	// 第 2 轮（冷却期内）：不得把 mendel 翻成 true 切到空表，且跳过上游 fetchConfig
	client.configure(ctx, true, false)
	if got := fetchCalls.Load(); got != 1 {
		t.Fatalf("fetchConfig calls during cooldown = %d, want 1", got)
	}
	if !client.Experiments()["generic-system-prompt"] {
		t.Fatalf("round 2 experiments during cooldown = %v, want generic-system-prompt=true preserved", client.Experiments())
	}
	if listCalls.Load() < 3 {
		t.Fatalf("listExperiments calls = %d, want >= 3 (refreshed during cooldown while using ccpa)", listCalls.Load())
	}

	// 若上一次成功的开关来源本身是 fetchConfig，冷却期间同样保留该来源
	okVal := true
	client.mu.Lock()
	client.state.mendel = true
	client.state.aicode.ExperimentConfig.ExperimentFlags = []experimentFlag{{Name: "aicode-only-flag", BoolValue: &okVal}}
	client.state.aicodeScopeUntil = time.Now().Add(time.Hour)
	client.mu.Unlock()
	client.configure(ctx, true, false)
	if !client.Experiments()["aicode-only-flag"] {
		t.Fatalf("aicode experiments during cooldown = %v, want aicode-only-flag=true preserved", client.Experiments())
	}
}
