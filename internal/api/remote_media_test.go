package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

// TestRemoteMediaTransportHeaderTimeout 验证远程媒体传输层设有 30 秒响应头超时
func TestRemoteMediaTransportHeaderTimeout(t *testing.T) {
	tr := remoteMediaTransport()
	if tr.ResponseHeaderTimeout != 30*time.Second {
		t.Fatalf("ResponseHeaderTimeout = %v, want 30s", tr.ResponseHeaderTimeout)
	}
}

// TestRemoteMediaUsesConfiguredProxy 验证远程媒体下载经上下文中的实时代理发出，进程代理环境变量指向的代理收不到连接
func TestRemoteMediaUsesConfiguredProxy(t *testing.T) {
	proxy := func() (*httptest.Server, *atomic.Int32) {
		var connects atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodConnect {
				connects.Add(1)
			}
			http.Error(w, "test proxy", http.StatusBadGateway)
		}))
		t.Cleanup(server.Close)
		return server, &connects
	}
	configured, configuredConnects := proxy()
	environment, environmentConnects := proxy()
	t.Setenv("HTTPS_PROXY", environment.URL)
	t.Setenv("NO_PROXY", "")
	live, err := url.Parse(configured.URL)
	if err != nil {
		t.Fatal(err)
	}
	handler := withRemoteMediaProxy(func(*http.Request) (*url.URL, error) { return live, nil }, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, "https://93.184.215.14/a.png", nil)
		if response, err := (remoteMediaRoundTripper{direct: remoteMediaTransport()}).RoundTrip(request); err == nil {
			response.Body.Close()
		}
	}))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "http://localhost/test", nil))
	if configuredConnects.Load() != 1 || environmentConnects.Load() != 0 {
		t.Fatalf("实时代理收到 %d 次 CONNECT、环境变量代理收到 %d 次，期望 1 与 0", configuredConnects.Load(), environmentConnects.Load())
	}
}
