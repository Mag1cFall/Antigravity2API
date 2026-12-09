package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Mag1cFall/Antigravity2API/internal/antigravity"
	"github.com/Mag1cFall/Antigravity2API/internal/api"
	"github.com/Mag1cFall/Antigravity2API/internal/logging"
	"github.com/Mag1cFall/Antigravity2API/internal/requestdb"
)

// stallThreshold 是排队、等待模型输出与流中沉默多久后写第一条进度日志
var stallThreshold = 15 * time.Second

// progressInterval 是等待超过 stallThreshold 后重复写进度日志的间隔
var progressInterval = 30 * time.Second

// accountHeader 是公开请求指定处理账户的请求头，值为账户 ID
const accountHeader = "X-Antigravity-Account-Id"

// activeKey 是 activeRequest 在 context 中的键
type activeKey struct{}

// scopeKey 是公开请求账户范围在 context 中的键，GET 与 POST 共用
type scopeKey struct{}

// accountScope 保存公开请求经 API key 绑定与请求头确定的账户范围
type accountScope struct {
	accounts []string
	account  string
}

// recordingService 在公开协议调用生成时把响应 ID、公开模型与生成事件写入请求的 Trace
type recordingService struct {
	antigravity.Service
	server *server
}

// Models 在请求带 API key 绑定账户或指定账户时返回这些可用账户合并后的模型目录
func (service recordingService) Models(ctx context.Context) ([]antigravity.Model, error) {
	scope, ok := ctx.Value(scopeKey{}).(accountScope)
	if !ok {
		if active, hasActive := ctx.Value(activeKey{}).(*activeRequest); hasActive {
			scope, ok = accountScope{accounts: active.accounts, account: active.account}, true
		}
	}
	if ok && (scope.account != "" || len(scope.accounts) > 0) {
		if scoped, ok := service.Service.(interface {
			ModelsFor(context.Context, string, []string) ([]antigravity.Model, error)
		}); ok {
			return scoped.ModelsFor(ctx, scope.account, scope.accounts)
		}
	}
	return service.Service.Models(ctx)
}

// OpenLive 以请求 API key 绑定的账户与指定账户打开 Live 会话并记录会话开始
func (service recordingService) OpenLive(ctx context.Context, request antigravity.LiveRequest) (*antigravity.LiveSession, error) {
	live, ok := service.Service.(antigravity.LiveService)
	if !ok {
		return nil, errors.New("Live sessions are not available")
	}
	active := ctx.Value(activeKey{}).(*activeRequest)
	request.Accounts = active.accounts
	if request.AccountID == "" {
		request.AccountID = active.account
	}
	trace := requestdb.TraceFrom(ctx)
	if trace.Begin("", request.Model) {
		row := trace.Snapshot()
		service.server.events.begin(row)
		slog.InfoContext(ctx, fmt.Sprintf("Live 会话开始 | 模型=%s | 协议=%s", row.Model, row.Protocol), "event", "request.started", "source", "request", "request", row)
	}
	session, err := live.OpenLive(ctx, request)
	trace.Fail(err)
	return session, err
}

// CountTokens 以请求 API key 绑定的账户与指定账户计数
func (service recordingService) CountTokens(ctx context.Context, request antigravity.GenerateRequest) (int64, error) {
	active := ctx.Value(activeKey{}).(*activeRequest)
	request.Accounts = active.accounts
	if request.AccountID == "" {
		request.AccountID = active.account
	}
	return service.Service.CountTokens(ctx, request)
}

// Generate 记录首次生成，等待生成开始期间写进度日志，记下本次生成未能开始的错误或清除先前的错误，并经 relay 转发事件
func (service recordingService) Generate(ctx context.Context, request antigravity.GenerateRequest) (<-chan antigravity.Event, error) {
	trace := requestdb.TraceFrom(ctx)
	active := ctx.Value(activeKey{}).(*activeRequest)
	request.Accounts = active.accounts
	if request.AccountID == "" {
		request.AccountID = active.account
	}
	if trace.Begin(request.ID, request.Model) {
		row := trace.Snapshot()
		service.server.events.begin(row)
		slog.InfoContext(ctx, fmt.Sprintf("请求开始 | 模型=%s | 协议=%s | 流式=%t | 档位=%s | %s",
			row.Model, row.Protocol, row.Stream, row.PromptTier, parameters(request.Config)),
			"event", "request.started", "source", "request", "request", row)
	}
	events, err := waitGenerate(ctx, trace, request.Model, func() (<-chan antigravity.Event, error) {
		return service.Service.Generate(ctx, request)
	})
	trace.Fail(err)
	if err != nil {
		return nil, err
	}
	observed := make(chan antigravity.Event)
	active.relays.Go(func() {
		defer close(observed)
		relay(ctx, trace, request.Model, events, observed)
	})
	return observed, nil
}

// waitGenerate 调用 generate，等待达到 stallThreshold 时与之后每隔 progressInterval 写一条进度日志：尚未选定账户时以 WARN 记排队等待，已选定时按正常思考等待以 INFO 记等待模型输出；写过进度日志且生成已开始时再写请求准备结束
func waitGenerate(ctx context.Context, trace *requestdb.Trace, model string, generate func() (<-chan antigravity.Event, error)) (<-chan antigravity.Event, error) {
	started := time.Now()
	done := make(chan struct{})
	reported := make(chan bool, 1)
	go func() {
		timer := time.NewTimer(stallThreshold)
		defer timer.Stop()
		logged := false
		for {
			select {
			case <-done:
				reported <- logged
				return
			case <-timer.C:
				logged = true
				waited := time.Since(started).Round(time.Second)
				if account := trace.Snapshot().Account; account == "" {
					progress(ctx, trace, slog.LevelWarn, fmt.Sprintf("排队等待 | 已等待=%s | 模型=%s", waited, model))
				} else {
					progress(ctx, trace, slog.LevelInfo, fmt.Sprintf("等待模型输出 | 已等待=%s | 账户=%s | 模型=%s", waited, account, model))
				}
				timer.Reset(progressInterval)
			}
		}
	}()
	events, err := generate()
	close(done)
	if <-reported && err == nil {
		progress(ctx, trace, slog.LevelInfo, fmt.Sprintf("请求准备结束 | 等待=%s | 模型=%s", time.Since(started).Round(time.Millisecond), model))
	}
	return events, err
}

// relay 记录并转发生成事件，首个事件前与相邻两个事件之间无事件达到 stallThreshold 时按正常思考沉默以 INFO 写进度日志，之后每隔 progressInterval 再写一条，恢复输出后写继续输出日志；客户端断开后继续排空上游事件以记下已知用量
func relay(ctx context.Context, trace *requestdb.Trace, model string, events <-chan antigravity.Event, observed chan<- antigravity.Event) {
	started := time.Now()
	timer := time.NewTimer(stallThreshold)
	defer timer.Stop()
	first, forward, stalled, last := true, true, false, "-"
	lastAt := started
	// produced 是已交给客户端的内容种类，内容策略结束的公开错误写明它们
	var produced []string
	for {
		select {
		case event, ok := <-events:
			if !ok {
				return
			}
			trace.Observe(event)
			if kind := producedKind(event); kind != "" && !slices.Contains(produced, kind) {
				produced = append(produced, kind)
			}
			var policy *antigravity.ContentPolicyError
			if event.Kind == antigravity.EventError && errors.As(event.Err, &policy) {
				event.Err = &api.FilteredError{Err: event.Err, After: time.Duration(trace.Snapshot().DurationMS) * time.Millisecond, Produced: produced}
			}
			now := time.Now()
			if stalled {
				progress(ctx, trace, slog.LevelInfo, fmt.Sprintf("模型继续输出 | 模型=%s | 等待=%s | 当前事件=%s", model, now.Sub(lastAt).Round(time.Millisecond), event.Kind))
				stalled = false
			} else if first {
				progress(ctx, trace, slog.LevelDebug, fmt.Sprintf("上游首事件到达 | 模型=%s | 等待=%s | 事件=%s", model, now.Sub(started).Round(time.Millisecond), event.Kind))
			}
			first, last, lastAt = false, string(event.Kind), now
			timer.Reset(stallThreshold)
			if forward {
				select {
				case observed <- event:
				case <-ctx.Done():
					forward = false
				}
			}
		case <-timer.C:
			if ctx.Err() != nil {
				continue
			}
			stalled = true
			waited := time.Since(lastAt).Round(time.Second)
			message := fmt.Sprintf("等待模型继续输出 | 模型=%s | 已等待=%s | 最近事件=%s", model, waited, last)
			if first {
				message = fmt.Sprintf("上游首事件等待 | 模型=%s | 已等待=%s", model, waited)
			}
			progress(ctx, trace, slog.LevelInfo, message)
			timer.Reset(progressInterval)
		}
	}
}

// producedKind 返回事件在内容策略结束的公开错误中的内容种类，不是正文、思考、函数调用或媒体时返回空
func producedKind(event antigravity.Event) string {
	switch {
	case event.Kind == antigravity.EventReasoning && event.Text != "":
		return "thinking"
	case event.Kind == antigravity.EventText && event.Text != "":
		return "text"
	case event.Kind == antigravity.EventToolCall:
		return "function calls"
	case event.Kind == antigravity.EventMedia:
		return "media"
	}
	return ""
}

// progress 写一条以请求账户为来源的 request.progress 日志
func progress(ctx context.Context, trace *requestdb.Trace, level slog.Level, message string) {
	slog.Log(ctx, level, message, "event", "request.progress", "source", cmp.Or(trace.Snapshot().Account, "request"))
}

// parameters 返回请求的采样与思考参数文本，未设置的项写 -
func parameters(config antigravity.GenerationConfig) string {
	text := func(value *float64) string {
		if value == nil {
			return "-"
		}
		return strconv.FormatFloat(*value, 'f', -1, 64)
	}
	integer := func(value *int64) string {
		if value == nil {
			return "-"
		}
		return strconv.FormatInt(*value, 10)
	}
	return fmt.Sprintf("温度=%s | TopP=%s | 思考=%s | 思考预算=%s | 最大输出=%s",
		text(config.Temperature), text(config.TopP), cmp.Or(config.ReasoningEffort, "-"), integer(config.ThinkingBudget), integer(config.MaxOutputTokens))
}

// recordPublic 为通过 API key 校验的公开 POST 与 WebSocket 请求建立 Trace 与停止入口，结束后写入账本并推送事件与日志
// 请求体先经 api.DecodeBody 解压；multipart 由处理函数边读边记，其余先读完以取得流式、模型与后台标记；后台请求的 context 不随客户端断开而取消
func (s *server) recordPublic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg := s.live.Load()
		key, authorized := "", true
		if len(cfg.APIKeys) > 0 {
			key, authorized = api.MatchedAPIKey(r, cfg.APIKeys)
		}
		if !authorized {
			next.ServeHTTP(w, r)
			return
		}
		scope := accountScope{accounts: cfg.APIKeyAccounts[key], account: strings.TrimSpace(r.Header.Get(accountHeader))}
		r = r.WithContext(context.WithValue(r.Context(), scopeKey{}, scope))
		if r.Method != http.MethodPost && !strings.HasPrefix(r.URL.Path, "/ws/") {
			next.ServeHTTP(w, r)
			return
		}
		started := time.Now()
		id := logging.RequestID(r.Context())
		trace := requestdb.NewTrace(started, requestdb.Row{
			ID: id, ClientRequestID: r.Header.Get("X-Request-ID"), Protocol: protocolOf(r.URL.Path), Path: r.URL.Path,
			APIKey: maskKey(key), ClientIP: clientIP(r), UserAgent: r.UserAgent(), PromptTier: cfg.SystemPrompt,
		})
		trace.Watch(s.events.begin)
		api.DecodeBody(w, r)
		request := &recordReader{ReadCloser: r.Body}
		r.Body = request
		background := false
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
			body, _ := io.ReadAll(request)
			request.Close()
			r.Body = io.NopCloser(bytes.NewReader(body))
			var stream bool
			var model string
			stream, model, background = probe(r.URL.Path, body)
			trace.SetRequest(stream, model)
		}
		base := r.Context()
		if background {
			base = context.WithoutCancel(base)
		}
		ctx, cancel := context.WithCancelCause(base)
		defer cancel(nil)
		active := &activeRequest{trace: trace, cancel: cancel, accounts: cfg.APIKeyAccounts[key], account: strings.TrimSpace(r.Header.Get(accountHeader))}
		s.events.track(id, active)
		capture := s.ledger.BodyCapture()
		writer := &recordWriter{ResponseWriter: w, keep: capture}
		ctx = requestdb.WithTrace(context.WithValue(ctx, activeKey{}, active), trace)
		next.ServeHTTP(writer, r.WithContext(ctx))
		active.relays.Wait()
		status := cmp.Or(writer.status, http.StatusOK)
		var cause error
		if ctx.Err() != nil {
			cause = context.Cause(ctx)
		}
		entry := trace.Finish(time.Now(), status, cause, errorMessage(writer.data, status), capture)
		if capture {
			entry.Body = &requestdb.Body{
				Request: requestdb.TrimBody(request.data, request.size), RequestSize: request.size,
				Response: requestdb.TrimBody(writer.data, writer.size), ResponseSize: writer.size,
			}
		}
		s.ledger.Record(entry)
		markRecorded(r.Context())
		s.events.end(id, entry.Row)
		row := entry.Row
		level, message := outcome(row.State)
		text := fmt.Sprintf("%s | 状态=%d | 耗时=%s | 账户=%s | 模型=%s | 上游模型=%s | 输入=%d | 缓存=%d | 思考=%d | 回复=%d",
			message, row.Status, (time.Duration(row.DurationMS) * time.Millisecond).String(), cmp.Or(row.Account, "-"), row.Model,
			cmp.Or(row.UpstreamModel, "-"), row.InputTokens, row.CachedTokens, row.ReasoningTokens, row.ReplyTokens)
		if row.Error != "" {
			text += " | 错误=" + row.Error
		}
		slog.Log(r.Context(), level, text, "event", "request.finished", "source", cmp.Or(row.Account, "request"), "request", row)
	})
}

// maskKey 保留 key 的前后各不超过四分之一，前缀最多 3 个字符、后缀最多 4 个字符
func maskKey(key string) string {
	if key == "" {
		return ""
	}
	head, tail := min(3, len(key)/4), min(4, len(key)/4)
	return key[:head] + "…" + key[len(key)-tail:]
}

// protocolOf 按公开 API 路径归类协议
func protocolOf(path string) string {
	switch {
	case path == "/v1/chat/completions":
		return "openai-chat"
	case strings.HasPrefix(path, "/v1/responses"):
		return "openai-responses"
	case strings.HasPrefix(path, "/v1/messages"):
		return "anthropic"
	case strings.HasPrefix(path, "/v1beta/"), strings.HasPrefix(path, "/ws/"), strings.HasPrefix(path, "/v1/models/"), strings.HasPrefix(path, "/v1/cachedContents"), strings.HasPrefix(path, "/v1/interactions"):
		return "gemini"
	}
	return "other"
}

// probe 从路径或请求体读取客户端是否请求流式、请求的模型与是否为 Responses 或 Interactions 后台请求，后台请求的生成不随客户端断开而取消
func probe(path string, body []byte) (stream bool, model string, background bool) {
	for _, prefix := range []string{"/v1beta/models/", "/v1/models/"} {
		if rest, ok := strings.CutPrefix(path, prefix); ok {
			model, action, _ := strings.Cut(rest, ":")
			return action == "streamGenerateContent", model, false
		}
	}
	var request struct {
		Stream     bool   `json:"stream"`
		Model      string `json:"model"`
		Background bool   `json:"background"`
	}
	json.Unmarshal(body, &request)
	return request.Stream, request.Model, (path == "/v1/responses" || strings.HasSuffix(path, "/interactions")) && request.Background
}

// errorMessage 返回错误响应体中 error.message 的文本，四个公开协议的错误体都有该字段
func errorMessage(body []byte, status int) string {
	if status < http.StatusBadRequest {
		return ""
	}
	var payload struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	json.Unmarshal(body, &payload)
	return payload.Error.Message
}

// outcome 返回请求结果对应的日志级别与摘要
func outcome(state string) (slog.Level, string) {
	switch state {
	case requestdb.StateToolCalls:
		return slog.LevelInfo, "工具调用完成"
	case requestdb.StateLimited:
		return slog.LevelWarn, "达到输出上限"
	case requestdb.StateBlocked:
		return slog.LevelWarn, "上游终止生成"
	case requestdb.StateFailed:
		return slog.LevelError, "请求失败"
	case requestdb.StateCancelled:
		return slog.LevelWarn, "请求已取消"
	}
	return slog.LevelInfo, "请求完成"
}

// recordReader 统计读出的请求体字节数并复制前 64 KiB
type recordReader struct {
	io.ReadCloser
	data []byte
	size int64
}

// Read 读取请求体并复制
func (reader *recordReader) Read(data []byte) (int, error) {
	count, err := reader.ReadCloser.Read(data)
	reader.size += int64(count)
	reader.data = append(reader.data, data[:min(count, max(requestdb.BodyLimit-len(reader.data), 0))]...)
	return count, err
}

// recordWriter 记录响应状态码，并在保存正文或响应为错误时复制前 64 KiB
type recordWriter struct {
	http.ResponseWriter
	status int
	keep   bool
	data   []byte
	size   int64
}

// WriteHeader 记录首个状态码
func (writer *recordWriter) WriteHeader(status int) {
	if writer.status == 0 {
		writer.status = status
	}
	writer.ResponseWriter.WriteHeader(status)
}

// Write 写出并复制响应体
func (writer *recordWriter) Write(data []byte) (int, error) {
	if writer.status == 0 {
		writer.status = http.StatusOK
	}
	count, err := writer.ResponseWriter.Write(data)
	writer.size += int64(count)
	if writer.keep || writer.status >= http.StatusBadRequest {
		writer.data = append(writer.data, data[:min(count, max(requestdb.BodyLimit-len(writer.data), 0))]...)
	}
	return count, err
}

// FlushError 刷新底层响应并返回错误，未写状态码时记为 200
func (writer *recordWriter) FlushError() error {
	if writer.status == 0 {
		writer.status = http.StatusOK
	}
	return http.NewResponseController(writer.ResponseWriter).Flush()
}

// Flush 刷新底层响应，供经 http.Flusher 刷新的 gzip 写出器使用
func (writer *recordWriter) Flush() {
	_ = writer.FlushError()
}

// Unwrap 返回底层响应供 http.ResponseController 使用
func (writer *recordWriter) Unwrap() http.ResponseWriter {
	return writer.ResponseWriter
}
