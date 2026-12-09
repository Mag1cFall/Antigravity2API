package proxypool

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestPoolRecoverySeparatesPortAndProtocolFailures 验证代理池区分端口不可达与协议层失败：
// 1. 真实请求遇连接被拒后，端口恢复并经端口探测即重新可用
// 2. 真实请求遇 407 协议层失败后，自动复查的协议探测仍被拒绝认证时保持不可用，直到协议检测或真实请求成功才清除
func TestPoolRecoverySeparatesPortAndProtocolFailures(t *testing.T) {
	const proxyB = "http://127.0.0.1:18999"
	okProbe := func(context.Context, string) (time.Duration, error) { return 5 * time.Millisecond, nil }
	failProbe := func(context.Context, string) (time.Duration, error) {
		return 0, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	}

	t.Run("connection-refused-recovers-after-port-probe", func(t *testing.T) {
		// 监听后立即关闭以获得确定的拒绝连接端口，通过真实 http.Transport 产生代理拨号失败错误
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()
		proxyA := "http://" + addr

		transport := &http.Transport{Proxy: Fixed(proxyA)}
		defer transport.CloseIdleConnections()
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.invalid/", nil)
		if err != nil {
			t.Fatal(err)
		}
		_, reqErr := transport.RoundTrip(req)
		if reqErr == nil {
			t.Fatal("expected dial error against closed proxy port")
		}

		pool := New([]string{proxyA, proxyB})
		pool.Report(proxyA, 0, reqErr)
		if st := pool.Status()[0]; st.Healthy {
			t.Fatalf("expected %s unhealthy after refused dial, got %+v", proxyA, st)
		}
		if got := pool.Assign("acc-1"); got != proxyB {
			t.Fatalf("Assign(acc-1) = %s, want %s while %s is unreachable", got, proxyB, proxyA)
		}

		// 端口恢复后仅执行端口探测（Check）即可恢复可用并重新参与分配
		pool.Check(context.Background(), okProbe, okProbe)
		if st := pool.Status()[0]; !st.Healthy || st.Error != "" {
			t.Fatalf("after port probe recovery: status = %+v, want Healthy=true Error=\"\"", st)
		}
		if got := pool.Assign("acc-2"); got != proxyA {
			t.Fatalf("Assign(acc-2) = %s, want recovered %s", got, proxyA)
		}

		// 拨号超时同样属于端口不可达，经端口探测即可恢复
		timeoutErr := &net.OpError{Op: "proxyconnect", Net: "tcp", Err: &net.OpError{Op: "dial", Net: "tcp", Err: context.DeadlineExceeded}}
		pool.Report(proxyA, 0, timeoutErr)
		if st := pool.Status()[0]; st.Healthy {
			t.Fatalf("expected %s unhealthy after dial timeout, got %+v", proxyA, st)
		}
		pool.Check(context.Background(), okProbe, okProbe)
		if st := pool.Status()[0]; !st.Healthy || st.Error != "" {
			t.Fatalf("after dial timeout -> port probe ok: status = %+v, want Healthy=true", st)
		}
	})

	t.Run("protocol-407-stays-unhealthy-across-port-probe-flap", func(t *testing.T) {
		// 启动返回 407 的本地 HTTP 代理，通过真实 http.Transport 产生协议层失败错误
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				go func(c net.Conn) {
					defer c.Close()
					br := bufio.NewReader(c)
					if _, err := http.ReadRequest(br); err != nil {
						return
					}
					_, _ = io.WriteString(c, "HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"test\"\r\nContent-Length: 0\r\n\r\n")
				}(conn)
			}
		}()
		proxyA := "http://" + ln.Addr().String()

		transport := &http.Transport{Proxy: Fixed(proxyA)}
		defer transport.CloseIdleConnections()
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.invalid/", nil)
		if err != nil {
			t.Fatal(err)
		}
		_, reqErr := transport.RoundTrip(req)
		if reqErr == nil {
			t.Fatal("expected 407 proxy auth error")
		}

		pool := New([]string{proxyA, proxyB})
		pool.Report(proxyA, 0, reqErr)
		if st := pool.Status()[0]; st.Healthy {
			t.Fatalf("expected %s unhealthy after 407, got %+v", proxyA, st)
		}

		// 自动复查以协议探测检测有协议层失败的代理：认证持续失败时仍不可用
		authProbe := func(ctx context.Context, u string) (time.Duration, error) {
			if u == proxyA {
				return 0, reqErr
			}
			return okProbe(ctx, u)
		}
		pool.Check(context.Background(), failProbe, authProbe)
		pool.Check(context.Background(), okProbe, authProbe)
		if st := pool.Status()[0]; st.Healthy || !strings.Contains(st.Error, "Proxy Authentication Required") {
			t.Fatalf("after 407 -> port fail -> port ok: status = %+v, want Healthy=false with 407 error", st)
		}
		if got := pool.Assign("acc-1"); got != proxyB {
			t.Fatalf("Assign(acc-1) = %s, want %s while %s still has protocol error", got, proxyB, proxyA)
		}

		// 协议检测成功后才恢复
		pool.Verify(context.Background(), okProbe)
		if st := pool.Status()[0]; !st.Healthy || st.Error != "" {
			t.Fatalf("after Verify ok: status = %+v, want Healthy=true", st)
		}

		// 再次 407 + 端口抖动后，真实请求成功同样可清除协议层失败
		pool.Report(proxyA, 0, reqErr)
		pool.Check(context.Background(), failProbe, authProbe)
		pool.Check(context.Background(), okProbe, authProbe)
		if st := pool.Status()[0]; st.Healthy {
			t.Fatalf("expected %s still unhealthy before real request succeeds, got %+v", proxyA, st)
		}
		pool.Report(proxyA, 12*time.Millisecond, nil)
		if st := pool.Status()[0]; !st.Healthy || st.Error != "" || st.LatencyMS != 12 {
			t.Fatalf("after real request ok: status = %+v, want Healthy=true LatencyMS=12", st)
		}
	})
}
