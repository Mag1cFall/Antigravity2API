package api

import (
	"cmp"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/Mag1cFall/Antigravity2API/internal/antigravity"
	"golang.org/x/net/http/httpproxy"
)

const (
	// remoteMediaUserAgent 是下载外部媒体时声明的客户端标识
	remoteMediaUserAgent = "Antigravity2API (+https://github.com/Mag1cFall/Antigravity2API)"
	// remoteMediaMaxBytes 是单个外部媒体的大小上限
	remoteMediaMaxBytes int64 = 512 << 20
	// remoteMediaHeaderTimeout 是下载外部媒体等待响应头的超时
	remoteMediaHeaderTimeout = 30 * time.Second
	// geminiFilesURIPrefix 为 Gemini Files API 文件 URI 的前缀
	geminiFilesURIPrefix = "https://generativelanguage.googleapis.com/v1beta/files/"
)

// remoteMediaProxyKey 用于在请求上下文中传递实时代理选择函数
type remoteMediaProxyKey struct{}

// withRemoteMediaProxy 把实时代理选择函数挂到请求上下文，供外部媒体下载使用
func withRemoteMediaProxy(proxy antigravity.Proxy, next http.Handler) http.Handler {
	if proxy == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), remoteMediaProxyKey{}, proxy)))
	})
}

// remoteMediaProxyFrom 从请求上下文取出实时代理选择函数
func remoteMediaProxyFrom(ctx context.Context) antigravity.Proxy {
	proxy, _ := ctx.Value(remoteMediaProxyKey{}).(antigravity.Proxy)
	return proxy
}

// remoteMediaClient 是下载外部媒体的 HTTP 客户端
var remoteMediaClient = &http.Client{Transport: remoteMediaRoundTripper{direct: remoteMediaTransport()}}

// remoteMediaTransport 返回直连的 Transport，在建立连接时拒绝实际连接的非公网地址并限制响应头等待
func remoteMediaTransport() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.ResponseHeaderTimeout = remoteMediaHeaderTimeout
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		return checkRemoteMediaAddress(netip.MustParseAddrPort(address).Addr())
	}}
	transport.DialContext = dialer.DialContext
	return transport
}

// remoteMediaRoundTripper 没有代理时交给 direct；实时配置或系统代理为请求指定代理时解析并检查目标主机，经代理连接检查过的地址，TLS 仍按原主机名校验
type remoteMediaRoundTripper struct {
	direct *http.Transport
}

// RoundTrip 按实时代理配置或进程代理环境变量发出请求
func (t remoteMediaRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	var proxy *url.URL
	var err error
	if selectProxy := remoteMediaProxyFrom(request.Context()); selectProxy != nil {
		proxy, err = selectProxy(request)
	} else {
		proxy, err = httpproxy.FromEnvironment().ProxyFunc()(request.URL)
	}
	if err != nil {
		return nil, err
	}
	if proxy == nil {
		return t.direct.RoundTrip(request)
	}
	host := request.URL.Hostname()
	addresses, err := checkRemoteMediaHost(request.Context(), host)
	if err != nil {
		return nil, err
	}
	pinned := request.Clone(request.Context())
	pinned.URL.Host = net.JoinHostPort(addresses[0].Unmap().String(), cmp.Or(request.URL.Port(), map[string]string{"http": "80", "https": "443"}[request.URL.Scheme]))
	pinned.Host = cmp.Or(request.Host, request.URL.Host)
	transport := t.direct.Clone()
	transport.Proxy, transport.DisableKeepAlives = http.ProxyURL(proxy), true
	transport.DialContext = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	transport.TLSClientConfig = &tls.Config{ServerName: host}
	return transport.RoundTrip(pinned)
}

// inlineRemoteMedia 把内容与函数结果中的文件引用换成内联媒体：Files API 文件 ID 读取已上传的内容，http(s) URL 下载，YouTube 视频保留为远程引用，同一 URL 只下载一次
func inlineRemoteMedia(ctx context.Context, contents []antigravity.Content) error {
	downloaded := make(map[string]*antigravity.Blob)
	for contentIndex := range contents {
		if err := inlineRemoteParts(ctx, contents[contentIndex].Parts, downloaded); err != nil {
			return err
		}
	}
	return nil
}

// inlineRemoteParts 下载一组 part 中的文件引用
func inlineRemoteParts(ctx context.Context, parts []antigravity.Part, downloaded map[string]*antigravity.Blob) error {
	for partIndex := range parts {
		part := &parts[partIndex]
		if part.FunctionResult != nil {
			if err := inlineRemoteParts(ctx, part.FunctionResult.Parts, downloaded); err != nil {
				return err
			}
		}
		if part.File == nil {
			continue
		}
		if _, ok := youtubeURL(part.File.ID); ok {
			continue
		}
		if !remoteMediaURL(part.File.ID) {
			file, data, err := filesFrom(ctx).read(part.File.ID)
			if err != nil {
				return fmt.Errorf("file %s: %w", part.File.ID, err)
			}
			part.File, part.InlineData = nil, &antigravity.Blob{MIME: file.MIME, Data: data}
			continue
		}
		blob, ok := downloaded[part.File.ID]
		if !ok {
			var err error
			if blob, err = downloadRemoteMedia(ctx, part.File.ID, part.File.MIME); err != nil {
				return fmt.Errorf("Error while downloading %s: %w", part.File.ID, err)
			}
			downloaded[part.File.ID] = blob
		}
		part.File, part.InlineData = nil, blob
	}
	return nil
}

// remoteMediaURL 返回值是否为 http 或 https URL
func remoteMediaURL(value string) bool {
	lower := strings.ToLower(value)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

// checkRemoteMediaHost 解析主机并返回它的地址，拒绝解析到本机、私网、链路本地、组播或未指定地址的主机
func checkRemoteMediaHost(ctx context.Context, host string) ([]netip.Addr, error) {
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	for _, address := range addresses {
		if err := checkRemoteMediaAddress(address); err != nil {
			return nil, fmt.Errorf("host %s resolves to %w", host, err)
		}
	}
	return addresses, nil
}

// checkRemoteMediaAddress 拒绝本机、私网、链路本地、组播与未指定地址
func checkRemoteMediaAddress(address netip.Addr) error {
	address = address.Unmap()
	if address.IsLoopback() || address.IsPrivate() || address.IsLinkLocalUnicast() || address.IsMulticast() || address.IsUnspecified() {
		return fmt.Errorf("non-public address %s", address)
	}
	return nil
}

// downloadRemoteMedia 在请求 context 内下载外部媒体，MIME 依次取响应 Content-Type、声明值与内容判断，八位字节流与通配类型（image/*）跳到下一项
func downloadRemoteMedia(ctx context.Context, url string, declared string) (*antigravity.Blob, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", remoteMediaUserAgent)
	response, err := remoteMediaClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("HTTP %s", response.Status)
	}
	if response.ContentLength > remoteMediaMaxBytes {
		return nil, fmt.Errorf("content exceeds %d bytes", remoteMediaMaxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, remoteMediaMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > remoteMediaMaxBytes {
		return nil, fmt.Errorf("content exceeds %d bytes", remoteMediaMaxBytes)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("response body is empty")
	}
	mimeType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || mimeType == "application/octet-stream" || mimeType == "binary/octet-stream" || strings.HasSuffix(mimeType, "/*") {
		mimeType = declared
		if mimeType == "" || strings.HasSuffix(mimeType, "/*") {
			mimeType = detectMediaType("", data)
		}
	}
	mimeType, data = normalizeImagePayload(mimeType, data)
	return &antigravity.Blob{MIME: mimeType, Data: data}, nil
}
