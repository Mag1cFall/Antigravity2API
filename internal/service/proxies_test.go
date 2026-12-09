package service

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mag1cFall/Antigravity2API/internal/proxypool"
)

// TestProbeProxyNoGenerate204 验证代理检测覆盖可达性、HTTP 407 与 SOCKS5 认证，且从不向 gstatic/generate_204 发请求
func TestProbeProxyNoGenerate204(t *testing.T) {
	// 1. 不可达端口检测失败
	deadListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := deadListener.Addr().String()
	_ = deadListener.Close()
	if _, err := probeTCP(context.Background(), "http://"+deadAddr); err == nil {
		t.Fatal("probeTCP on closed port should fail")
	}

	// 2. 本地 HTTP CONNECT 模拟代理：校验密码并记录收到的首行，断言不含 generate_204
	httpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer httpLn.Close()
	var mu sync.Mutex
	var firstLines []string
	go func() {
		for {
			conn, err := httpLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				line, err := br.ReadString('\n')
				if err != nil {
					return
				}
				mu.Lock()
				firstLines = append(firstLines, strings.TrimSpace(line))
				mu.Unlock()
				var auth string
				for {
					h, err := br.ReadString('\n')
					if err != nil || strings.TrimSpace(h) == "" {
						break
					}
					if strings.HasPrefix(strings.ToLower(h), "proxy-authorization:") {
						auth = strings.TrimSpace(strings.SplitN(h, ":", 2)[1])
					}
				}
				if auth == "Basic bGFiOnNlY3JldA==" {
					_, _ = io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
				} else {
					_, _ = io.WriteString(c, "HTTP/1.1 407 Proxy Authentication Required\r\nContent-Length: 0\r\n\r\n")
				}
			}(conn)
		}
	}()

	if _, err := probeProxy(context.Background(), "http://lab:wrong@"+httpLn.Addr().String()); err == nil {
		t.Fatal("probeProxy with wrong HTTP proxy password should fail")
	}
	if _, err := probeProxy(context.Background(), "http://lab:secret@"+httpLn.Addr().String()); err != nil {
		t.Fatalf("probeProxy with valid HTTP proxy password failed: %v", err)
	}
	mu.Lock()
	for _, line := range firstLines {
		if strings.Contains(line, "generate_204") || strings.Contains(line, "gstatic") {
			t.Fatalf("probe sent unexpected gstatic/generate_204 request: %q", line)
		}
	}
	mu.Unlock()

	// 3. 本地 SOCKS5 模拟代理：校验密码并记录 CONNECT 的目标主机，用户名为 unreachable 时回复目标不可达
	var socksTargets []string
	socksLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer socksLn.Close()
	go func() {
		for {
			conn, err := socksLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				var head [2]byte
				if _, err := io.ReadFull(c, head[:]); err != nil {
					return
				}
				methods := make([]byte, head[1])
				if _, err := io.ReadFull(c, methods); err != nil {
					return
				}
				_, _ = c.Write([]byte{0x05, 0x02})
				var ah [2]byte
				if _, err := io.ReadFull(c, ah[:]); err != nil {
					return
				}
				u := make([]byte, ah[1])
				_, _ = io.ReadFull(c, u)
				var pl [1]byte
				_, _ = io.ReadFull(c, pl[:])
				p := make([]byte, pl[0])
				_, _ = io.ReadFull(c, p)
				if string(p) != "secret" {
					_, _ = c.Write([]byte{0x01, 0x01})
					return
				}
				_, _ = c.Write([]byte{0x01, 0x00})
				var request [5]byte
				if _, err := io.ReadFull(c, request[:]); err != nil || request[1] != 0x01 || request[3] != 0x03 {
					return
				}
				host := make([]byte, int(request[4])+2)
				if _, err := io.ReadFull(c, host); err != nil {
					return
				}
				mu.Lock()
				socksTargets = append(socksTargets, string(host[:request[4]]))
				mu.Unlock()
				reply := byte(0x00)
				if string(u) == "unreachable" {
					reply = 0x04
				}
				_, _ = c.Write([]byte{0x05, reply, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
			}(conn)
		}
	}()

	if _, err := probeProxy(context.Background(), "socks5://lab:wrong@"+socksLn.Addr().String()); err == nil {
		t.Fatal("probeProxy with wrong SOCKS5 password should fail")
	}
	if _, err := probeProxy(context.Background(), "socks5://lab:secret@"+socksLn.Addr().String()); err != nil {
		t.Fatalf("probeProxy with valid SOCKS5 password failed: %v", err)
	}
	if _, err := probeProxy(context.Background(), "socks5://unreachable:secret@"+socksLn.Addr().String()); err == nil {
		t.Fatal("probeProxy should fail when the SOCKS5 proxy authenticates but cannot reach the upstream host")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(socksTargets) != 2 || socksTargets[0] != "daily-cloudcode-pa.googleapis.com" {
		t.Fatalf("SOCKS5 CONNECT targets = %q", socksTargets)
	}
}

// TestProxyPoolReportUpdatesHealth 验证真实上游请求通过 proxypool.Report 即可把坏代理标为不可用并恢复可用代理
func TestProxyPoolReportUpdatesHealth(t *testing.T) {
	pool := proxypool.New([]string{"http://127.0.0.1:18001", "http://127.0.0.1:18002"})
	pool.Report("http://127.0.0.1:18001", 0, errors.New("407 Proxy Authentication Required"))
	statuses := pool.Status()
	if statuses[0].Healthy || statuses[0].Error == "" {
		t.Fatalf("expected proxy 0 unhealthy, got %+v", statuses[0])
	}
	if !statuses[1].Healthy {
		t.Fatalf("expected proxy 1 healthy, got %+v", statuses[1])
	}
	pool.Report("http://127.0.0.1:18001", 25*time.Millisecond, nil)
	statuses = pool.Status()
	if !statuses[0].Healthy || statuses[0].Error != "" || statuses[0].LatencyMS != 25 {
		t.Fatalf("expected proxy 0 recovered, got %+v", statuses[0])
	}
}
