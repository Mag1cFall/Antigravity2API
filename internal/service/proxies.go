package service

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/Mag1cFall/Antigravity2API/internal/proxypool"
)

// proxyRecheck 是有请求经代理池选代理时复查不可用代理的最短间隔
const proxyRecheck = time.Minute

// proxyConnectTarget 为手动检测 HTTP 代理隧道与认证时 CONNECT 的目标主机，不发任何 HTTP 或 TLS 数据
const proxyConnectTarget = "daily-cloudcode-pa.googleapis.com:443"

// SetProxies 替换代理池的代理列表，列表变化时触发一次代理层可达性检测，已删除或不可用代理上的账户在下一次请求时改绑
func (s *Service) SetProxies(proxies []string) {
	if s.proxies.SetProxies(proxies) {
		s.requestProxyCheck()
	}
}

// ProxyStatus 返回代理池中每个代理的状态与绑定的账户
func (s *Service) ProxyStatus() []proxypool.Status {
	return s.proxies.Status()
}

// CheckProxies 主动检测代理池并返回检测后的状态，不可用代理上的账户在下一次请求时改绑到可用代理
func (s *Service) CheckProxies(ctx context.Context) []proxypool.Status {
	return s.runProxyCheck(func() { s.proxies.Verify(ctx, probeProxy) })
}

// WatchProxies 启动时检测代理可达性，之后在代理列表变化、请求失败或有请求选代理时不可用代理距上次检测超过 proxyRecheck 时检测，空闲期间不向外发探测请求
// 有协议层失败的代理以协议探测复查，其余代理只探测端口
func (s *Service) WatchProxies(ctx context.Context) {
	check := func() { s.proxies.Check(ctx, probeTCP, probeProxy) }
	s.runProxyCheck(check)
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.proxyCheck:
			s.runProxyCheck(check)
		}
	}
}

// runProxyCheck 执行一轮代理检测 check 并把不可用代理写入警告日志
func (s *Service) runProxyCheck(check func()) []proxypool.Status {
	check()
	statuses := s.proxies.Status()
	for _, status := range statuses {
		if !status.Healthy {
			slog.Warn("代理不可用 | 代理="+status.URL+" | 原因="+status.Error, "source", "service")
		}
	}
	return statuses
}

// requestProxyCheck 请求立即检测代理池，已有待处理的请求时忽略
func (s *Service) requestProxyCheck() {
	select {
	case s.proxyCheck <- struct{}{}:
	default:
	}
}

// proxyAddress 返回代理的 host:port，缺省端口按协议补齐
func proxyAddress(target *url.URL) (string, error) {
	if target.Hostname() == "" {
		return "", fmt.Errorf("代理缺少主机名")
	}
	port := target.Port()
	if port == "" {
		switch target.Scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		case "socks5", "socks5h":
			port = "1080"
		default:
			return "", fmt.Errorf("不支持的代理协议 %q", target.Scheme)
		}
	}
	return net.JoinHostPort(target.Hostname(), port), nil
}

// probeTCP 只检查代理自身端口是否可建立 TCP 连接并立即关闭，不向外部发任何请求
func probeTCP(ctx context.Context, proxy string) (time.Duration, error) {
	target, err := url.Parse(proxy)
	if err != nil {
		return 0, err
	}
	address, err := proxyAddress(target)
	if err != nil {
		return 0, err
	}
	started := time.Now()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return 0, err
	}
	_ = conn.Close()
	return time.Since(started), nil
}

// probeProxy 在代理协议层检测可用性与凭据：SOCKS5 完成握手认证与到目标的 CONNECT，HTTP/HTTPS 代理完成 CONNECT 隧道，建成即关闭
func probeProxy(ctx context.Context, proxy string) (time.Duration, error) {
	target, err := url.Parse(proxy)
	if err != nil {
		return 0, err
	}
	address, err := proxyAddress(target)
	if err != nil {
		return 0, err
	}
	started := time.Now()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()

	switch target.Scheme {
	case "socks5", "socks5h":
		if err := handshakeSOCKS5(conn, target.User); err != nil {
			return 0, err
		}
		if err := connectSOCKS5(conn); err != nil {
			return 0, err
		}
		return time.Since(started), nil
	case "https":
		tlsConn := tls.Client(conn, &tls.Config{ServerName: target.Hostname()})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return 0, err
		}
		conn = tlsConn
	case "http":
	default:
		return 0, fmt.Errorf("不支持的代理协议 %q", target.Scheme)
	}
	if err := probeHTTPConnect(conn, target.User); err != nil {
		return 0, err
	}
	return time.Since(started), nil
}

// handshakeSOCKS5 执行 SOCKS5 方法协商与用户名密码认证，不发起对外 CONNECT
func handshakeSOCKS5(conn net.Conn, user *url.Userinfo) error {
	methods := []byte{0x05, 0x01, 0x00}
	if user != nil {
		methods = []byte{0x05, 0x02, 0x00, 0x02}
	}
	if _, err := conn.Write(methods); err != nil {
		return err
	}
	var reply [2]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return err
	}
	if reply[0] != 0x05 {
		return fmt.Errorf("SOCKS5 版本异常: %d", reply[0])
	}
	switch reply[1] {
	case 0x00:
		return nil
	case 0x02:
		if user == nil {
			return fmt.Errorf("SOCKS5 代理需要认证")
		}
		name := user.Username()
		pass, _ := user.Password()
		if len(name) > 255 || len(pass) > 255 {
			return fmt.Errorf("SOCKS5 用户名或密码过长")
		}
		auth := make([]byte, 0, 3+len(name)+len(pass))
		auth = append(auth, 0x01, byte(len(name)))
		auth = append(auth, name...)
		auth = append(auth, byte(len(pass)))
		auth = append(auth, pass...)
		if _, err := conn.Write(auth); err != nil {
			return err
		}
		var authReply [2]byte
		if _, err := io.ReadFull(conn, authReply[:]); err != nil {
			return err
		}
		if authReply[1] != 0x00 {
			return fmt.Errorf("SOCKS5 代理认证失败")
		}
		return nil
	default:
		return fmt.Errorf("SOCKS5 代理拒绝协商认证方式: %d", reply[1])
	}
}

// connectSOCKS5 在已认证的连接上向 proxyConnectTarget 发起 SOCKS5 CONNECT 并检查应答，不向目标发任何应用数据
func connectSOCKS5(conn net.Conn) error {
	host, port, _ := net.SplitHostPort(proxyConnectTarget)
	number, _ := net.LookupPort("tcp", port)
	request := append([]byte{0x05, 0x01, 0x00, 0x03, byte(len(host))}, host...)
	if _, err := conn.Write(append(request, byte(number>>8), byte(number))); err != nil {
		return err
	}
	var reply [4]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return err
	}
	if reply[1] != 0x00 {
		return fmt.Errorf("SOCKS5 代理连接目标失败: %d", reply[1])
	}
	return nil
}

// probeHTTPConnect 向 HTTP/HTTPS 代理发送 CONNECT 并检查 2xx 响应，建立隧道后立即关闭，不向目标发任何应用数据
func probeHTTPConnect(conn net.Conn, user *url.Userinfo) error {
	req := "CONNECT " + proxyConnectTarget + " HTTP/1.1\r\nHost: " + proxyConnectTarget + "\r\n"
	if user != nil {
		pass, _ := user.Password()
		req += "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(user.Username()+":"+pass)) + "\r\n"
	}
	if _, err := io.WriteString(conn, req+"\r\n"); err != nil {
		return err
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("代理拒绝 CONNECT: %s", resp.Status)
	}
	return nil
}
