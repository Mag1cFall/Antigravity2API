package antigravity

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
)

const (
	// successURL 为浏览器登录完成后官方客户端跳转的页面
	successURL = "https://antigravity.google/auth-success?app=antigravity"
	// terminalRedirectURL 为终端登录的回调页，页面显示授权码供用户复制
	terminalRedirectURL = "https://antigravity.google/oauth-callback"
)

// OAuthConfig 为官方客户端个人账户登录使用的 OAuth 客户端
var OAuthConfig = oauth2.Config{
	ClientID:     "1071006060591-tmhssin2h21lcre235vtolojh4g403ep.apps.googleusercontent.com",
	ClientSecret: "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",
	Endpoint: oauth2.Endpoint{
		AuthURL:   "https://accounts.google.com/o/oauth2/auth",
		TokenURL:  "https://oauth2.googleapis.com/token",
		AuthStyle: oauth2.AuthStyleInParams,
	},
	Scopes: []string{
		"https://www.googleapis.com/auth/cloud-platform",
		"https://www.googleapis.com/auth/userinfo.email",
		"https://www.googleapis.com/auth/userinfo.profile",
		"https://www.googleapis.com/auth/cclog",
		"https://www.googleapis.com/auth/experimentsandconfigs",
		"https://www.googleapis.com/auth/aicode",
	},
}

// OAuthConfigCloud 为官方客户端“Continue with Google Cloud”以 Google 账户登录使用的 OAuth 客户端
var OAuthConfigCloud = oauth2.Config{
	ClientID:     "884354919052-36trc1jjb3tguiac32ov6cod268c5blh.apps.googleusercontent.com",
	ClientSecret: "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",
	Endpoint:     OAuthConfig.Endpoint,
	Scopes: []string{
		"https://www.googleapis.com/auth/cloud-platform",
		"https://www.googleapis.com/auth/userinfo.email",
		"https://www.googleapis.com/auth/userinfo.profile",
		"https://www.googleapis.com/auth/cclog",
		"https://www.googleapis.com/auth/experimentsandconfigs",
	},
}

// exchangeContext 返回换取 token 的上下文，请求经 http1Transport 与代理发出，没有收到响应时重发
func exchangeContext(ctx context.Context, proxy Proxy) context.Context {
	return context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Transport: retryTransport{newProxyTransport(proxy, http1Transport)}})
}

// tokenAttempts 为一次换取或刷新 token 在没有收到响应时最多发出的请求数
const tokenAttempts = 3

// retryTransport 在没有收到响应（代理关闭了空闲连接、连接被重置）时重发 token 请求，第 n 次重发前等待 n × 250 ms；收到任何响应即返回
type retryTransport struct{ base http.RoundTripper }

// RoundTrip 发出请求，没有收到响应时以重新取得的请求正文重发，最多 tokenAttempts 次
func (t retryTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	for attempt := 1; ; attempt++ {
		response, err := t.base.RoundTrip(request)
		if err == nil || attempt == tokenAttempts || request.GetBody == nil {
			return response, err
		}
		select {
		case <-request.Context().Done():
			return nil, err
		case <-time.After(time.Duration(attempt) * 250 * time.Millisecond):
		}
		body, bodyErr := request.GetBody()
		if bodyErr != nil {
			return nil, err
		}
		request = request.Clone(request.Context())
		request.Body = body
	}
}

// LoginBrowser 在本机回环端口等待授权回调，open 负责打开授权链接，授权码经 proxy 换取 token
func LoginBrowser(ctx context.Context, proxy Proxy, open func(url string) error) (*oauth2.Token, error) {
	return loginLoopback(ctx, OAuthConfig, proxy, open, nil, oauth2.SetAuthURLParam("prompt", "consent"))
}

// LoginBrowserOrPaste 与 LoginBrowser 相同，另从 pasted 接收用户粘贴的回调地址或授权码，回调与粘贴先到的生效
func LoginBrowserOrPaste(ctx context.Context, proxy Proxy, open func(url string) error, pasted <-chan string) (*oauth2.Token, error) {
	return loginLoopback(ctx, OAuthConfig, proxy, open, pasted, oauth2.SetAuthURLParam("prompt", "consent"))
}

// ReadPasted 从 input 读到第一个非空行并送入 pasted，输入结束时返回
func ReadPasted(input io.Reader, pasted chan<- string) {
	reader := bufio.NewReader(input)
	for {
		line, err := reader.ReadString('\n')
		if strings.TrimSpace(line) != "" {
			pasted <- line
			return
		}
		if err != nil {
			return
		}
	}
}

// loginLoopback 在本机回环端口等待授权回调并换取 token，pasted 不为 nil 时同时接收粘贴的回调地址或授权码，此时 open 失败不结束登录；extra 附加到授权链接参数
func loginLoopback(ctx context.Context, config oauth2.Config, proxy Proxy, open func(url string) error, pasted <-chan string, extra ...oauth2.AuthCodeOption) (*oauth2.Token, error) {
	listener, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		return nil, err
	}
	defer listener.Close()
	config.RedirectURL = fmt.Sprintf("http://localhost:%d/auth/callback", listener.Addr().(*net.TCPAddr).Port)
	verifier := oauth2.GenerateVerifier()
	state := randomState()
	callbacks := make(chan callback, 1)
	server := &http.Server{Handler: callbackHandler(state, callbacks)}
	go server.Serve(listener)
	defer server.Close()
	options := append([]oauth2.AuthCodeOption{oauth2.AccessTypeOffline, oauth2.S256ChallengeOption(verifier)}, extra...)
	if err := open(config.AuthCodeURL(state, options...)); err != nil && pasted == nil {
		return nil, err
	}
	select {
	case result := <-callbacks:
		if result.err != nil {
			return nil, result.err
		}
		return config.Exchange(exchangeContext(ctx, proxy), result.code, oauth2.VerifierOption(verifier))
	case value := <-pasted:
		code := pastedCode(value)
		if code == "" {
			return nil, errors.New("授权码为空")
		}
		return config.Exchange(exchangeContext(ctx, proxy), code, oauth2.VerifierOption(verifier))
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// callback 为回环回调的结果：授权码或授权页返回的错误
type callback struct {
	code string
	err  error
}

// callbackHandler 返回回环监听的 /auth/callback 处理器：state 不符时返回 400 并继续等待，带 error 时返回 400 并以该错误结束登录，否则交出授权码并 302 到成功页
func callbackHandler(state string, callbacks chan<- callback) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/auth/callback", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("state") != state {
			http.Error(w, "state mismatch", http.StatusBadRequest)
			return
		}
		if reason := query.Get("error"); reason != "" {
			message := "OAuth error: " + reason
			http.Error(w, message, http.StatusBadRequest)
			callbacks <- callback{err: errors.New(message)}
			return
		}
		callbacks <- callback{code: query.Get("code")}
		http.Redirect(w, r, successURL, http.StatusFound)
	})
	return mux
}

// LoginTerminal 打印授权链接并从 prompt 取回用户粘贴的授权码（见 pastedCode），授权码经 proxy 换取 token
func LoginTerminal(ctx context.Context, proxy Proxy, prompt func(url string) (string, error)) (*oauth2.Token, error) {
	config := OAuthConfig
	config.RedirectURL = terminalRedirectURL
	verifier := oauth2.GenerateVerifier()
	pasted, err := prompt(config.AuthCodeURL(randomState(), oauth2.AccessTypeOffline, oauth2.SetAuthURLParam("prompt", "consent"), oauth2.S256ChallengeOption(verifier)))
	if err != nil {
		return nil, err
	}
	code := pastedCode(pasted)
	if code == "" {
		return nil, errors.New("授权码为空")
	}
	return config.Exchange(exchangeContext(ctx, proxy), code, oauth2.VerifierOption(verifier))
}

// pastedCode 从用户粘贴的内容中取出授权码：带 code 参数的回调地址取该参数，从地址栏复制的 URL 编码授权码（4%2F…）解码
func pastedCode(value string) string {
	value = strings.TrimSpace(value)
	if parsed, err := url.Parse(value); err == nil && parsed.Query().Get("code") != "" {
		return parsed.Query().Get("code")
	}
	if decoded, err := url.PathUnescape(value); err == nil {
		return decoded
	}
	return value
}

// refreshAhead 为官方客户端刷新 access token 时的剩余有效期阈值
const refreshAhead = 300 * time.Second

// TokenSource 是自动刷新的 token 源，access token 距到期不足 refreshAhead 时由下一次请求触发刷新，变化时调用 save 写回，可并发使用
// 同一时刻需要刷新的调用方共用一次刷新（flight），调用方的 ctx 取消时立即返回，最后一个等待者离开时刷新随之取消
type TokenSource struct {
	ctx     context.Context
	config  oauth2.Config
	save    func(*oauth2.Token) error
	mu      sync.Mutex
	token   *oauth2.Token
	expired bool
	flight  *tokenFlight
}

// tokenFlight 是一次进行中的刷新，waiters 为仍在等待它的调用方数
type tokenFlight struct {
	done    chan struct{}
	token   *oauth2.Token
	err     error
	waiters int
	cancel  context.CancelFunc
}

// NewTokenSource 以已保存的 token 创建自动刷新的 token 源
// OAuth 客户端按 method 与 provider 选择，规则见 docs/protocol.md“token 刷新”
func NewTokenSource(token *oauth2.Token, method, provider string, proxy Proxy, save func(*oauth2.Token) error) *TokenSource {
	config := OAuthConfig
	switch {
	case provider != "":
		config = OAuthConfigWIF
	case method == AuthMethodEnterprise:
		config = OAuthConfigCloud
	}
	return &TokenSource{ctx: exchangeContext(context.Background(), proxy), config: config, save: save, token: token}
}

// contextTokenSource 表示支持随调用方 ctx 取消的 token 源
type contextTokenSource interface {
	TokenContext(context.Context) (*oauth2.Token, error)
}

// tokenContext 以调用方的 ctx 取得 access token，支持 TokenContext 时随 ctx 取消，否则调用 Token
func tokenContext(ctx context.Context, source oauth2.TokenSource) (*oauth2.Token, error) {
	if aware, ok := source.(contextTokenSource); ok {
		return aware.TokenContext(ctx)
	}
	return source.Token()
}

// Token 返回有效的 access token，过期时刷新并写回
func (s *TokenSource) Token() (*oauth2.Token, error) {
	return s.TokenContext(context.Background())
}

// TokenContext 返回有效的 access token，需要刷新时加入进行中的刷新或发起一次，ctx 取消时立即返回 ctx 的错误
func (s *TokenSource) TokenContext(ctx context.Context) (*oauth2.Token, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if token := s.token; !s.expired && token.AccessToken != "" && (token.Expiry.IsZero() || time.Until(token.Expiry) >= refreshAhead) {
		s.mu.Unlock()
		return token, nil
	}
	return s.join(ctx)
}

// Stale 判断 access token 是否已到刷新时机
func (s *TokenSource) Stale() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token.AccessToken == "" || time.Until(s.token.Expiry) < refreshAhead
}

// Expire 丢弃当前 access token，下一次获取以创建时选定的 OAuth 客户端用 refresh token 换新
func (s *TokenSource) Expire() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expired = true
}

// join 在持有 s.mu 时调用并释放它：加入进行中的刷新，没有时发起一次，等到刷新结束或 ctx 取消
func (s *TokenSource) join(ctx context.Context) (*oauth2.Token, error) {
	flight := s.flight
	if flight == nil {
		refresh, cancel := context.WithCancel(s.ctx)
		flight = &tokenFlight{done: make(chan struct{}), cancel: cancel}
		s.flight = flight
		go s.run(refresh, flight, s.token.RefreshToken)
	}
	flight.waiters++
	s.mu.Unlock()
	select {
	case <-flight.done:
		return flight.token, flight.err
	case <-ctx.Done():
		s.mu.Lock()
		flight.waiters--
		if flight.waiters == 0 {
			flight.cancel()
		}
		s.mu.Unlock()
		return nil, ctx.Err()
	}
}

// run 以 refresh token 换新 access token，成功时写回并替换当前 token，结束后唤醒全部等待者
func (s *TokenSource) run(ctx context.Context, flight *tokenFlight, refresh string) {
	token, err := s.config.TokenSource(ctx, &oauth2.Token{RefreshToken: refresh}).Token()
	s.mu.Lock()
	if err == nil {
		err = s.save(token)
	}
	if err == nil {
		s.token, s.expired = token, false
	} else {
		token = nil
	}
	if s.flight == flight {
		s.flight = nil
	}
	flight.token, flight.err = token, err
	s.mu.Unlock()
	flight.cancel()
	close(flight.done)
}

// randomState 生成 32 字节的 state 参数，与官方 generateState 一致
func randomState() string {
	var buffer [32]byte
	rand.Read(buffer[:])
	return base64.RawURLEncoding.EncodeToString(buffer[:])
}
