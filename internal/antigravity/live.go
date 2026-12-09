package antigravity

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

const (
	// voiceMethod 为官方语音模式打开的双向流方法
	voiceMethod = "/google.gca.aicode.v1alpha.JetskiRemoteAgentProxyService/StreamVoice"
	// voiceMaxMsgSize 为官方语音模式 gRPC 连接的单条消息收发上限（128 MiB）
	voiceMaxMsgSize = 128 << 20
	// voiceIdleTimeout 为官方语音模式缓存 gRPC 连接的空闲超时
	voiceIdleTimeout = 5 * time.Minute
	// VoiceBackendLocal 为官方语音模式 Setup.backend 的本地后端枚举值（BACKEND_TYPE_LOCAL）
	VoiceBackendLocal = 1
)

// voiceKeepalive 为官方语音模式 gRPC 连接的保活参数（30 s 探测、10 s 等待应答）
var voiceKeepalive = keepalive.ClientParameters{
	Time:    30 * time.Second,
	Timeout: 10 * time.Second,
}

// voicePool 保存单个账户复用的 StreamVoice gRPC 连接，由 Client.mu 保护
type voicePool struct {
	conn *grpc.ClientConn
	key  string
}

// liveDescriptors 为 language_server 内嵌的 aicode BidiGenerateContent 消息描述符
//
//go:embed live.desc.gz
var liveDescriptors []byte

// liveTypes 为 BidiGenerateContent 客户端与服务端消息的描述符
var liveTypes = sync.OnceValues(func() ([2]protoreflect.MessageDescriptor, error) {
	reader, err := gzip.NewReader(bytes.NewReader(liveDescriptors))
	if err != nil {
		return [2]protoreflect.MessageDescriptor{}, err
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return [2]protoreflect.MessageDescriptor{}, err
	}
	var set descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(data, &set); err != nil {
		return [2]protoreflect.MessageDescriptor{}, err
	}
	files, err := protodesc.NewFiles(&set)
	if err != nil {
		return [2]protoreflect.MessageDescriptor{}, err
	}
	var types [2]protoreflect.MessageDescriptor
	for index, name := range []protoreflect.FullName{"google.gca.aicode.v1main.BidiGenerateContentClientMessage", "google.gca.aicode.v1main.BidiGenerateContentServerMessage"} {
		descriptor, err := files.FindDescriptorByName(name)
		if err != nil {
			return types, err
		}
		types[index] = descriptor.(protoreflect.MessageDescriptor)
	}
	return types, nil
})

// LiveClientMessage 把 Gemini Live API 的客户端 JSON 消息编码为 aicode BidiGenerateContentClientMessage，字段按编号顺序写出，字段名可用 camelCase 或 snake_case，上游消息没有的字段返回错误
func LiveClientMessage(data []byte) ([]byte, error) {
	types, err := liveTypes()
	if err != nil {
		return nil, err
	}
	message := dynamicpb.NewMessage(types[0])
	if err := protojson.Unmarshal(data, message); err != nil {
		return nil, err
	}
	return proto.MarshalOptions{Deterministic: true}.Marshal(message)
}

// LiveServerMessage 把 aicode BidiGenerateContentServerMessage 解码为 Gemini Live API 的服务端 JSON 消息，去掉公开协议没有的 serverContent.undecidedInputTranscription
func LiveServerMessage(raw []byte) ([]byte, error) {
	types, err := liveTypes()
	if err != nil {
		return nil, err
	}
	message := dynamicpb.NewMessage(types[1])
	if err := proto.Unmarshal(raw, message); err != nil {
		return nil, err
	}
	if content := types[1].Fields().ByName("server_content"); message.Has(content) {
		inner := message.Mutable(content).Message()
		inner.Clear(inner.Descriptor().Fields().ByName("undecided_input_transcription"))
	}
	return protojson.Marshal(message)
}

// LiveStream 表示一条 aicode gRPC 双向流，收发已编码的 protobuf 消息
type LiveStream struct {
	conn   *grpc.ClientConn
	stream grpc.ClientStream
	cancel context.CancelFunc
	detach func() bool
	send   sync.Mutex
	shared bool
}

// Send 发送一条消息，可并发调用
func (s *LiveStream) Send(message []byte) error {
	s.send.Lock()
	defer s.send.Unlock()
	return s.stream.SendMsg(&message)
}

// CloseSend 结束发送并解除请求取消对流的联动，待上游读完已发送的消息后正常结束流
func (s *LiveStream) CloseSend() error {
	if s.detach != nil {
		s.detach()
	}
	s.send.Lock()
	defer s.send.Unlock()
	return s.stream.CloseSend()
}

// Recv 读取下一条消息，流正常结束时返回 io.EOF，上游以错误状态结束时返回 grpcError 换成的 UpstreamError
func (s *LiveStream) Recv() ([]byte, error) {
	var raw []byte
	if err := s.stream.RecvMsg(&raw); err != nil {
		return nil, grpcError(err)
	}
	return raw, nil
}

// grpcHTTP 为 gRPC 状态码对应的 HTTP 状态码（google.rpc.Code 的标准映射）
var grpcHTTP = map[codes.Code]int{
	codes.Canceled: 499, codes.Unknown: http.StatusInternalServerError, codes.InvalidArgument: http.StatusBadRequest,
	codes.DeadlineExceeded: http.StatusGatewayTimeout, codes.NotFound: http.StatusNotFound, codes.AlreadyExists: http.StatusConflict,
	codes.PermissionDenied: http.StatusForbidden, codes.ResourceExhausted: http.StatusTooManyRequests, codes.FailedPrecondition: http.StatusBadRequest,
	codes.Aborted: http.StatusConflict, codes.OutOfRange: http.StatusBadRequest, codes.Unimplemented: http.StatusNotImplemented,
	codes.Internal: http.StatusInternalServerError, codes.Unavailable: http.StatusServiceUnavailable, codes.DataLoss: http.StatusInternalServerError,
	codes.Unauthenticated: http.StatusUnauthorized,
}

// grpcError 把上游返回的 gRPC 状态换成与 cloudcode 错误同形的 UpstreamError：HTTP 状态取标准映射，正文为 {"error":{code,message,status,details}}，details 保留 ErrorInfo 的 reason 与 metadata 和 RetryInfo 的 retryDelay；连接错误与 io.EOF 原样返回
func grpcError(err error) error {
	if errors.Is(err, io.EOF) {
		return err
	}
	st, ok := status.FromError(err)
	if !ok {
		return err
	}
	httpStatus, known := grpcHTTP[st.Code()]
	if !known || st.Code() == codes.Canceled {
		return err
	}
	type detail struct {
		Type       string            `json:"@type"`
		Reason     string            `json:"reason,omitempty"`
		Domain     string            `json:"domain,omitempty"`
		Metadata   map[string]string `json:"metadata,omitempty"`
		RetryDelay string            `json:"retryDelay,omitempty"`
	}
	var details []detail
	for _, item := range st.Details() {
		switch info := item.(type) {
		case *errdetails.ErrorInfo:
			details = append(details, detail{Type: "type.googleapis.com/google.rpc.ErrorInfo", Reason: info.Reason, Domain: info.Domain, Metadata: info.Metadata})
		case *errdetails.RetryInfo:
			details = append(details, detail{Type: "type.googleapis.com/google.rpc.RetryInfo", RetryDelay: strconv.FormatFloat(info.RetryDelay.AsDuration().Seconds(), 'f', -1, 64) + "s"})
		}
	}
	body, _ := json.Marshal(map[string]any{"error": map[string]any{"code": httpStatus, "message": st.Message(), "status": code.Code(st.Code()).String(), "details": details}})
	return &UpstreamError{Status: httpStatus, Body: body}
}

// Close 取消流并关闭独享连接，阻塞中的 Send 随之返回；复用的语音连接留待空闲超时回收
func (s *LiveStream) Close() {
	s.cancel()
	if !s.shared {
		s.conn.Close()
	}
}

// accountTrack 返回 gRPC 元数据 x-aicode-account-track 的值，个人消费账户不发送该头
func (c *Client) accountTrack() string {
	if c.base != EndpointDaily {
		return "business"
	}
	return ""
}

// openStream 以 grpc-go 向 aicode 打开一条独享的双向流，用于语音转写 BidiGenerateContent
func (c *Client) openStream(ctx context.Context, method, userAgent string) (*LiveStream, error) {
	options := []grpc.DialOption{
		grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{})),
		grpc.WithPerRPCCredentials(bearer{source: c.source, accountTrack: c.accountTrack()}),
		grpc.WithContextDialer(func(ctx context.Context, address string) (net.Conn, error) {
			return c.dialAICode(ctx, address, connectAgent(userAgent))
		}),
	}
	if userAgent != "" {
		options = append(options, grpc.WithUserAgent(userAgent))
	}
	connection, err := grpc.NewClient("passthrough:///"+aicodeTarget, options...)
	if err != nil {
		return nil, err
	}
	streamCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, cancel)
	stream, err := connection.NewStream(streamCtx, &grpc.StreamDesc{ServerStreams: true, ClientStreams: true}, method, grpc.ForceCodecV2(rawCodec{}))
	if err != nil {
		stop()
		cancel()
		connection.Close()
		return nil, fmt.Errorf("aicode %s: %w", path.Base(method), grpcError(err))
	}
	return &LiveStream{conn: connection, stream: stream, cancel: func() { stop(); cancel() }, detach: stop}, nil
}

// voiceClientConn 返回官方 2.39.0 语音模式复用的 gRPC 连接（保活 30 s / 10 s、收发 128 MiB、空闲 5 分钟）
func (c *Client) voiceClientConn(userAgent string) (*grpc.ClientConn, error) {
	key := aicodeTarget + "|" + userAgent
	c.mu.Lock()
	if c.voice.conn != nil && c.voice.key == key {
		conn := c.voice.conn
		c.mu.Unlock()
		return conn, nil
	}
	old := c.voice.conn
	c.voice.conn, c.voice.key = nil, ""
	c.mu.Unlock()
	if old != nil {
		old.Close()
	}
	options := []grpc.DialOption{
		grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{})),
		grpc.WithPerRPCCredentials(bearer{source: c.source, accountTrack: c.accountTrack()}),
		grpc.WithIdleTimeout(voiceIdleTimeout),
		grpc.WithKeepaliveParams(voiceKeepalive),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(voiceMaxMsgSize), grpc.MaxCallSendMsgSize(voiceMaxMsgSize)),
		grpc.WithContextDialer(func(ctx context.Context, address string) (net.Conn, error) {
			return c.dialAICode(ctx, address, connectAgent(userAgent))
		}),
	}
	if userAgent != "" {
		options = append(options, grpc.WithUserAgent(userAgent))
	}
	conn, err := grpc.NewClient("passthrough:///"+aicodeTarget, options...)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.voice.conn != nil && c.voice.key == key {
		existing := c.voice.conn
		c.mu.Unlock()
		conn.Close()
		return existing, nil
	}
	c.voice.conn, c.voice.key = conn, key
	c.mu.Unlock()
	return conn, nil
}

// dropVoiceConn 关闭并移除缓存的语音连接，供 Unavailable 重拨使用
func (c *Client) dropVoiceConn(conn *grpc.ClientConn) {
	c.mu.Lock()
	if c.voice.conn == conn {
		c.voice.conn, c.voice.key = nil, ""
	}
	c.mu.Unlock()
	conn.Close()
}

// connectAgent 返回代理 CONNECT 的 User-Agent：与 grpc-go 写出的 User-Agent 相同
func connectAgent(userAgent string) string {
	if userAgent == "" {
		return grpcUserAgent
	}
	return userAgent + " " + grpcUserAgent
}

// OpenLive 按官方语音转写打开 BidiGenerateContent 双向流，User-Agent 为 grpc-go 默认值
func (c *Client) OpenLive(ctx context.Context) (*LiveStream, error) {
	return c.openStream(ctx, bidiMethod, "")
}

// OpenVoice 按官方 2.39.0 语音模式在缓存连接上打开 StreamVoice 双向流，建流遇 Unavailable 时重建连接重拨一次
func (c *Client) OpenVoice(ctx context.Context) (*LiveStream, error) {
	userAgent := c.device.UserAgent()
	for attempt := range 2 {
		conn, err := c.voiceClientConn(userAgent)
		if err != nil {
			return nil, err
		}
		streamCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		stop := context.AfterFunc(ctx, cancel)
		stream, err := conn.NewStream(streamCtx, &grpc.StreamDesc{ServerStreams: true, ClientStreams: true}, voiceMethod, grpc.ForceCodecV2(rawCodec{}))
		if err == nil {
			return &LiveStream{conn: conn, stream: stream, cancel: func() { stop(); cancel() }, detach: stop, shared: true}, nil
		}
		stop()
		cancel()
		if attempt == 0 && status.Code(err) == codes.Unavailable && ctx.Err() == nil {
			c.dropVoiceConn(conn)
			continue
		}
		return nil, fmt.Errorf("aicode %s: %w", path.Base(voiceMethod), grpcError(err))
	}
	return nil, fmt.Errorf("aicode %s: unreachable", path.Base(voiceMethod))
}

// VoiceSetup 表示 StreamVoice 的 setup（含官方 2.39.0 的 client_version、language_server_version、call_id 等字段）；零值可选字段省略
type VoiceSetup struct {
	Cascade               string
	Voice                 string
	Rate                  int
	PlanModel             int
	PlaybackSpeed         float64
	RuntimeEnvironment    []byte
	ClientVersion         string
	LanguageServerVersion string
	Backend               int
	Variant               string
	SpeakProgress         bool
	Languages             []string
	DropGapMs             int
	CallID                string
	HostedOnProxy         bool
}

// VoiceRuntimeEnvironment 返回与官方 2.39.0 一致的 StreamVoice Setup.runtime_environment 编码
func VoiceRuntimeEnvironment(device Device) []byte {
	osName := strings.ToLower(device.OS)
	if osName == "" {
		osName = "windows"
	}
	env := appendBytes(nil, 1, []byte("electron"))
	env = appendBytes(env, 5, []byte(osName))
	return appendBytes(env, 6, nil)
}

// VoiceMicRate 为官方语音模式麦克风音频的采样率
const VoiceMicRate = 16000

// VoiceOutputRate 为 StreamVoice 语音输出的采样率
const VoiceOutputRate = 24000

// VoiceMicFrame 为官方每 40 ms 发送的麦克风音频字节数
const VoiceMicFrame = 1280

// voiceClient 把 VoiceClientMessage 包成 StreamVoiceRequest
func voiceClient(field int, value []byte) []byte {
	return appendBytes(nil, 1, appendBytes(nil, field, value))
}

// VoiceSetupMessage 编码官方 setup：会话、音色、采样率、计划模型、发送客户端转写、版本与通话标识等
func VoiceSetupMessage(setup VoiceSetup) []byte {
	b := appendString(nil, 1, setup.Cascade)
	b = appendString(b, 2, setup.Voice)
	b = appendVarint(b, 3, uint64(setup.Rate))
	b = appendVarint(b, 4, uint64(setup.PlanModel))
	if setup.PlaybackSpeed > 0 {
		b = appendDouble(b, 5, setup.PlaybackSpeed)
	}
	b = appendVarint(b, 6, 1)
	if len(setup.RuntimeEnvironment) > 0 {
		b = appendBytes(b, 7, setup.RuntimeEnvironment)
	}
	if setup.ClientVersion != "" {
		b = appendString(b, 8, setup.ClientVersion)
	}
	if setup.LanguageServerVersion != "" {
		b = appendString(b, 9, setup.LanguageServerVersion)
	}
	if setup.Backend != 0 {
		b = appendVarint(b, 10, uint64(setup.Backend))
	}
	if setup.Variant != "" {
		b = appendString(b, 11, setup.Variant)
	}
	if setup.SpeakProgress {
		b = appendVarint(b, 12, 1)
	}
	if len(setup.Languages) > 0 {
		hint := appendVarint(nil, 1, 3)
		hint = appendVarint(hint, 2, 1)
		for _, language := range setup.Languages {
			hint = appendString(hint, 5, language)
		}
		b = appendBytes(b, 13, hint)
	}
	if setup.DropGapMs > 0 {
		b = appendBytes(b, 14, appendVarint(nil, 1, uint64(setup.DropGapMs)))
	}
	if setup.CallID != "" {
		b = appendString(b, 15, setup.CallID)
	}
	if setup.HostedOnProxy {
		b = appendVarint(b, 16, 1)
	}
	return voiceClient(1, b)
}

// VoiceSettingsMessage 编码 setup 之后官方发送的 settings_update
func VoiceSettingsMessage(planModel int) []byte {
	return voiceClient(3, appendVarint(nil, 1, uint64(planModel)))
}

// VoiceMicMessage 编码一段麦克风音频
func VoiceMicMessage(pcm []byte) []byte {
	return voiceClient(2, pcm)
}

// VoiceMicMessageSeq 编码带单调序号 mic_seq（字段 7）的一段麦克风音频，字段顺序对齐官方 [7, 2]
func VoiceMicMessageSeq(pcm []byte, seq int64) []byte {
	var msg []byte
	if seq > 0 {
		msg = appendVarint(msg, 7, uint64(seq))
	}
	msg = appendBytes(msg, 2, pcm)
	return appendBytes(nil, 1, msg)
}

// VoiceTranscriptMessage 编码转写模型对用户语音的识别结果，final 为该段识别结束
func VoiceTranscriptMessage(text string, final bool) []byte {
	b := appendString(nil, 1, text)
	if final {
		b = appendVarint(b, 2, 1)
	}
	return voiceClient(5, b)
}

// ObserverSetupMessage 编码官方语音模式中转写模型双向流的 setup：模型、自动语音活动检测（结束灵敏度高、静默 500 ms）与输入转写
func ObserverSetupMessage(model string) []byte {
	detection := appendVarint(nil, 1, 0)
	detection = appendVarint(detection, 4, 1)
	detection = appendVarint(detection, 5, 500)
	setup := appendString(nil, 1, model)
	setup = appendBytes(setup, 5, appendBytes(nil, 6, detection))
	setup = appendBytes(setup, 8, nil)
	return appendBytes(nil, 1, setup)
}

// ObserverAudioMessage 编码发给转写模型的一段 16 kHz 麦克风音频
func ObserverAudioMessage(pcm []byte) []byte {
	return realtimeInput(1, audioBlob(pcm))
}

// ParseObserverMessage 返回转写模型消息中的识别文本：识别中的临时文本 final 为 false，识别结束的文本 final 为 true；setup 为 setupComplete
func ParseObserverMessage(raw []byte) (text string, final, setup bool, err error) {
	err = walkWire(raw, func(field int, value []byte, number uint64) error {
		switch field {
		case 1:
			setup = true
		case 2:
			return walkWire(value, func(field int, value []byte, number uint64) error {
				if field != 6 && field != 11 {
					return nil
				}
				final = field == 6
				return walkWire(value, func(field int, value []byte, number uint64) error {
					if field == 1 {
						text = string(value)
					}
					return nil
				})
			})
		}
		return nil
	})
	return text, final, setup, err
}

// VoiceReplyMessage 编码对 language_server_call 的一个回复，end 为 true 时以空状态结束该调用
func VoiceReplyMessage(call int64, response []byte, end bool) []byte {
	b := appendVarint(nil, 1, uint64(call))
	if end {
		b = appendBytes(b, 3, nil)
	} else {
		b = appendBytes(b, 2, response)
	}
	return voiceClient(4, b)
}

// 语音模式中服务端调用 language_server 的方法
const (
	// VoiceStreamState 为订阅会话状态的流式调用
	VoiceStreamState = 1
	// VoiceSendMessage 为把用户请求交给智能体的调用
	VoiceSendMessage = 2
	// VoiceCancel 为取消智能体当前回合的调用
	VoiceCancel = 3
	// VoiceModelConfigs 为服务端读取本地模型配置列表的调用（GET_CASCADE_MODEL_CONFIG_DATA）
	VoiceModelConfigs = 5
)

// voiceLanguageTagRe 匹配官方 2.39.0 voice.normalizeLanguageTag 使用的 BCP-47/POSIX 语言标签
var voiceLanguageTagRe = regexp.MustCompile(`^(?i)([a-z]{2,3})(?:-([a-z]{3}))?(?:-([a-z]{4}))?(?:-([a-z]{2}|[0-9]{3}))?(?:-(?:[a-z0-9]{5,8}|[0-9][a-z0-9]{3}))*(?:-[a-wy-z0-9](?:-[a-z0-9]{2,8})+)*(?:-x(?:-[a-z0-9]{1,8})+)?(?:\.[a-z0-9-]+)?(?:@[a-z0-9=;-]+)?$`)

// VoiceLanguageHint 按官方 2.39.0 voice.normalizeLanguageTag 把机器档案语言规范化为 StreamVoice Setup.asr_hints 语言代码
func VoiceLanguageHint(raw string) string {
	tag := strings.ReplaceAll(strings.TrimSpace(raw), "_", "-")
	m := voiceLanguageTagRe.FindStringSubmatch(tag)
	if m == nil {
		return ""
	}
	lang := strings.ToLower(m[1])
	extlang := strings.ToLower(m[2])
	script := m[3]
	if script != "" {
		script = strings.ToUpper(script[:1]) + strings.ToLower(script[1:])
	}
	region := strings.ToUpper(m[4])
	if lang == "und" || lang == "mul" || lang == "zxx" {
		return ""
	}
	if lang == "yue" || (lang == "zh" && (extlang == "yue" || region == "HK" || region == "MO")) {
		return "yue-Hant-HK"
	}
	if lang == "zh" || lang == "cmn" {
		if script == "Hant" || region == "TW" {
			return "cmn-Hant-TW"
		}
		return "cmn-Hans-CN"
	}
	out := lang
	if script != "" {
		out += "-" + script
	}
	if region != "" {
		out += "-" + region
	}
	return out
}

// voiceAllowedTiers 为官方 2.39.0 modelDetailsToClientModelConfig 写入 ClientModelConfig.allowed_tiers 的固定档位枚举序列
var voiceAllowedTiers = []uint64{2, 1, 5, 3, 4, 8}

// voiceRawCatalog 为 fetchAvailableModels 响应中构造 CascadeModelConfigData 所需的字段
type voiceRawCatalog struct {
	Models               map[string]voiceRawModel       `json:"models"`
	DefaultAgentModelID  string                         `json:"defaultAgentModelId"`
	AgentModelSorts      []voiceRawSort                 `json:"agentModelSorts"`
	BattleModeModelSorts []voiceRawSort                 `json:"battleModeModelSorts"`
	GroupedModels        map[string]voiceRawVariantList `json:"groupedModels"`
}

type voiceRawModel struct {
	DisplayName                string          `json:"displayName"`
	Model                      string          `json:"model"`
	Disabled                   bool            `json:"disabled"`
	SupportsImages             bool            `json:"supportsImages"`
	BetaWarningMessage         string          `json:"betaWarningMessage"`
	Beta                       bool            `json:"beta"`
	Description                string          `json:"description"`
	QuotaInfo                  *QuotaInfo      `json:"quotaInfo"`
	TagTitle                   string          `json:"tagTitle"`
	TagDescription             string          `json:"tagDescription"`
	SupportedMimeTypes         map[string]bool `json:"supportedMimeTypes"`
	SupportsThoughtCirculation bool            `json:"supportsThoughtCirculation"`
	ModelURL                   string          `json:"modelUrl"`
	IconDetails                *voiceRawIcon   `json:"iconDetails"`
}

type voiceRawIcon struct {
	URI     string `json:"uri"`
	DarkURI string `json:"darkUri"`
}

type voiceRawSort struct {
	DisplayName string          `json:"displayName"`
	Groups      []voiceRawGroup `json:"groups"`
}

type voiceRawGroup struct {
	DisplayName string   `json:"displayName"`
	ModelIDs    []string `json:"modelIds"`
}

type voiceRawVariantList struct {
	DisplayName             string                  `json:"displayName"`
	SupportedThinkingLevels []voiceRawThinkingLevel `json:"supportedThinkingLevels"`
	DefaultThinkingSuffix   string                  `json:"defaultThinkingSuffix"`
}

type voiceRawThinkingLevel struct {
	ThinkingSuffix      string `json:"thinkingSuffix"`
	ThinkingDisplayName string `json:"thinkingDisplayName"`
}

// VoiceModelConfigData 按官方 2.39.0 codeassistclient.BuildCascadeModelConfigData 由 fetchAvailableModels 原始 JSON 编码 CascadeModelConfigData
func VoiceModelConfigData(catalogRaw []byte) []byte {
	if len(catalogRaw) == 0 {
		return []byte{}
	}
	var catalog voiceRawCatalog
	if err := json.Unmarshal(catalogRaw, &catalog); err != nil {
		return []byte{}
	}
	enums := activeSession().Models
	var out []byte
	appendConfigs := func(field int, sorts []voiceRawSort) {
		seen := make(map[string]bool)
		for _, sort := range sorts {
			for _, group := range sort.Groups {
				for _, id := range group.ModelIDs {
					model, ok := catalog.Models[id]
					if !ok || seen[id] {
						continue
					}
					seen[id] = true
					out = appendBytes(out, field, encodeClientModelConfig(id, model, enums))
				}
			}
		}
	}
	appendSorts := func(field int, sorts []voiceRawSort) {
		for _, sort := range sorts {
			out = appendBytes(out, field, encodeClientModelSort(sort, catalog.Models))
		}
	}
	appendConfigs(1, catalog.AgentModelSorts)
	appendSorts(2, catalog.AgentModelSorts)
	if defaultID := effectiveVoiceDefaultModel(catalog); defaultID != "" {
		if model, ok := catalog.Models[defaultID]; ok {
			out = appendBytes(out, 3, appendBytes(nil, 1, encodeModelOrAlias(enums[model.Model])))
		}
	}
	appendConfigs(4, catalog.BattleModeModelSorts)
	appendSorts(5, catalog.BattleModeModelSorts)
	if len(catalog.GroupedModels) > 0 {
		keys := make([]string, 0, len(catalog.GroupedModels))
		for key := range catalog.GroupedModels {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		for _, key := range keys {
			entry := appendString(nil, 1, key)
			entry = appendBytes(entry, 2, encodeVariantList(catalog.GroupedModels[key]))
			out = appendBytes(out, 7, entry)
		}
	}
	if out == nil {
		return []byte{}
	}
	return out
}

// effectiveVoiceDefaultModel 按官方 effectiveDefaultAgentModelID 确定默认 Agent 模型 ID
func effectiveVoiceDefaultModel(catalog voiceRawCatalog) string {
	if catalog.DefaultAgentModelID != "" {
		return catalog.DefaultAgentModelID
	}
	if len(catalog.AgentModelSorts) == 0 || len(catalog.AgentModelSorts[0].Groups) == 0 {
		return ""
	}
	ids := catalog.AgentModelSorts[0].Groups[0].ModelIDs
	for _, id := range ids {
		if model, ok := catalog.Models[id]; ok && !model.Disabled {
			return id
		}
	}
	if len(ids) > 0 {
		return ids[0]
	}
	return ""
}

// encodeModelOrAlias 编码 ModelOrAlias{model: enum}
func encodeModelOrAlias(enum int) []byte {
	if enum == 0 {
		return nil
	}
	return appendVarint(nil, 1, uint64(enum))
}

// encodeClientModelConfig 按官方 modelDetailsToClientModelConfig 编码单个 ClientModelConfig
func encodeClientModelConfig(id string, model voiceRawModel, enums map[string]int) []byte {
	var b []byte
	if model.DisplayName != "" {
		b = appendString(b, 1, model.DisplayName)
	}
	b = appendBytes(b, 2, encodeModelOrAlias(enums[model.Model]))
	if model.Disabled {
		b = appendVarint(b, 4, 1)
	}
	if model.SupportsImages {
		b = appendVarint(b, 5, 1)
	}
	if model.BetaWarningMessage != "" {
		b = appendString(b, 8, model.BetaWarningMessage)
	}
	if model.Beta {
		b = appendVarint(b, 9, 1)
	}
	var tiers []byte
	for _, tier := range voiceAllowedTiers {
		tiers = binary.AppendUvarint(tiers, tier)
	}
	b = appendBytes(b, 12, tiers)
	if model.Description != "" {
		b = appendString(b, 14, model.Description)
	}
	b = appendBytes(b, 15, encodeVoiceQuotaInfo(model.QuotaInfo))
	if model.TagTitle != "" {
		b = appendString(b, 16, model.TagTitle)
	}
	if model.TagDescription != "" {
		b = appendString(b, 17, model.TagDescription)
	}
	if normalized := normalizeSupportedMIMEs(model.SupportedMimeTypes); len(normalized) > 0 {
		keys := make([]string, 0, len(normalized))
		for key := range normalized {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		for _, key := range keys {
			entry := appendString(nil, 1, key)
			if normalized[key] {
				entry = appendVarint(entry, 2, 1)
			}
			b = appendBytes(b, 18, entry)
		}
	}
	if model.SupportsThoughtCirculation {
		b = appendVarint(b, 19, 1)
	}
	if model.ModelURL != "" {
		b = appendString(b, 20, model.ModelURL)
	}
	if id != "" {
		b = appendString(b, 21, id)
	}
	if model.IconDetails != nil {
		var icon []byte
		if model.IconDetails.URI != "" {
			icon = appendString(icon, 1, model.IconDetails.URI)
		}
		if model.IconDetails.DarkURI != "" {
			icon = appendString(icon, 2, model.IconDetails.DarkURI)
		}
		b = appendBytes(b, 23, icon)
	}
	return b
}

// encodeVoiceQuotaInfo 编码 ClientModelConfig.quota_info（float32 剩余比例与 Timestamp 重置时刻）
func encodeVoiceQuotaInfo(quota *QuotaInfo) []byte {
	if quota == nil {
		return nil
	}
	var b []byte
	if frac := float32(quota.RemainingFraction); frac != 0 {
		b = appendFloat(b, 1, frac)
	}
	if quota.ResetTime != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, quota.ResetTime); err == nil {
			var ts []byte
			if sec := parsed.Unix(); sec != 0 {
				ts = appendVarint(ts, 1, uint64(sec))
			}
			if nanos := parsed.Nanosecond(); nanos != 0 {
				ts = appendVarint(ts, 2, uint64(nanos))
			}
			b = appendBytes(b, 2, ts)
		}
	}
	return b
}

// appendFloat 追加 float32 字段
func appendFloat(b []byte, field int, value float32) []byte {
	return binary.LittleEndian.AppendUint32(appendTag(b, field, 5), math.Float32bits(value))
}

// normalizeSupportedMIMEs 按官方 model_config.NormalizeSupportedMimeTypes 规范化 MIME 键并合并重复项
func normalizeSupportedMIMEs(raw map[string]bool) map[string]bool {
	if len(raw) == 0 {
		return nil
	}
	out := make(map[string]bool, len(raw))
	for key, allowed := range raw {
		normalized := normalizeMIMEKey(key)
		if normalized == "" {
			continue
		}
		if existing, ok := out[normalized]; ok {
			out[normalized] = existing && allowed
		} else {
			out[normalized] = allowed
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// normalizeMIMEKey 按官方 model_config.NormalizeMimeKey 去除分号参数空白并转小写
func normalizeMIMEKey(key string) string {
	trimmed := strings.TrimSpace(key)
	base, rest, hasParam := strings.Cut(trimmed, ";")
	base = strings.TrimSpace(base)
	if !hasParam || base == "" {
		return strings.ToLower(base)
	}
	var b strings.Builder
	b.WriteString(base)
	for rest != "" {
		part, tail, ok := strings.Cut(rest, ";")
		if p := strings.TrimSpace(part); p != "" {
			b.WriteByte(';')
			b.WriteString(p)
		}
		if !ok {
			break
		}
		rest = tail
	}
	return strings.ToLower(b.String())
}

// encodeClientModelSort 按官方 modelSortToClientModelSort 编码排序组
func encodeClientModelSort(sort voiceRawSort, models map[string]voiceRawModel) []byte {
	var b []byte
	if sort.DisplayName != "" {
		b = appendString(b, 1, sort.DisplayName)
	}
	for _, group := range sort.Groups {
		var gb []byte
		if group.DisplayName != "" {
			gb = appendString(gb, 1, group.DisplayName)
		}
		for _, id := range group.ModelIDs {
			model, ok := models[id]
			if !ok {
				continue
			}
			gb = appendString(gb, 2, model.DisplayName)
		}
		b = appendBytes(b, 2, gb)
	}
	return b
}

// encodeVariantList 按官方 convertGroupedModels 编码 ModelVariantList
func encodeVariantList(list voiceRawVariantList) []byte {
	var b []byte
	if list.DisplayName != "" {
		b = appendString(b, 1, list.DisplayName)
	}
	for _, level := range list.SupportedThinkingLevels {
		var lb []byte
		if level.ThinkingSuffix != "" {
			lb = appendString(lb, 1, level.ThinkingSuffix)
		}
		if level.ThinkingDisplayName != "" {
			lb = appendString(lb, 2, level.ThinkingDisplayName)
		}
		b = appendBytes(b, 2, lb)
	}
	if list.DefaultThinkingSuffix != "" {
		b = appendString(b, 3, list.DefaultThinkingSuffix)
	}
	return b
}

// VoiceMessage 表示一条 StreamVoiceResponse 中客户端用到的内容
type VoiceMessage struct {
	// Audio 为 24 kHz 单声道 16 位小端 PCM 语音
	Audio []byte
	// State 为会话状态：1 启动中、2 聆听中、3 重试中、4 停止中、5 失败
	State int
	// Failure 为失败状态的说明
	Failure string
	// Call 不为空时为服务端对 language_server 的调用
	Call *VoiceCall
	// Event 为事件名
	Event string
	// Speech 为语音的转写片段，Seq 为语音回合序号
	Speech string
	// User 为用户语音的识别结果，UserFinal 表示识别结束
	User      string
	UserFinal bool
	Seq       int
	// Clear 表示用户插话，客户端应停止播放已收到的语音
	Clear bool
	// AckMicSeq 为服务端确认收到的麦克风音频序号（字段 12）
	AckMicSeq int64
}

// VoiceCall 表示服务端对 language_server 的一次调用，Cancel 为取消该调用
type VoiceCall struct {
	ID      int64
	Method  int
	Request []byte
	Cancel  bool
}

// ParseVoiceMessage 解码 StreamVoiceResponse
func ParseVoiceMessage(raw []byte) (VoiceMessage, error) {
	var message VoiceMessage
	err := walkWire(raw, func(field int, value []byte, number uint64) error {
		if field != 1 {
			return nil
		}
		return walkWire(value, func(field int, value []byte, number uint64) error {
			switch field {
			case 1:
				message.Audio = value
			case 2:
				return walkWire(value, func(field int, value []byte, number uint64) error {
					switch field {
					case 1:
						message.State = int(number)
					case 3:
						message.Failure = string(value)
					}
					return nil
				})
			case 3:
				call := &VoiceCall{}
				message.Call = call
				return walkWire(value, func(field int, value []byte, number uint64) error {
					switch field {
					case 1:
						call.ID = int64(number)
					case 2:
						return walkWire(value, func(field int, value []byte, number uint64) error {
							switch field {
							case 1:
								call.Method = int(number)
							case 2:
								call.Request = value
							}
							return nil
						})
					case 3:
						call.Cancel = true
					}
					return nil
				})
			case 4:
				return walkWire(value, func(field int, value []byte, number uint64) error {
					if field == 1 {
						message.Event = string(value)
					}
					return nil
				})
			case 7:
				return walkWire(value, func(field int, value []byte, number uint64) error {
					switch field {
					case 1:
						message.Speech = string(value)
					case 2:
						message.Seq = int(number)
					}
					return nil
				})
			case 8:
				message.UserFinal = true
				return walkWire(value, func(field int, value []byte, number uint64) error {
					switch field {
					case 1:
						message.User = string(value)
					case 2:
						message.Seq = int(number)
					case 3:
						message.UserFinal = number == 0
					}
					return nil
				})
			case 9:
				message.Clear = true
			case 12:
				message.AckMicSeq = int64(number)
			}
			return nil
		})
	})
	return message, err
}

// VoiceHandoff 表示语音模式交给智能体的一次请求：文字（含官方语音说明与对话记录）与附带的语音片段
type VoiceHandoff struct {
	Text  []string
	Media []Blob
}

// ParseVoiceHandoff 解码 SendUserCascadeMessageRequest 中的文字项（字段 2）与媒体（字段 14）
func ParseVoiceHandoff(raw []byte) (VoiceHandoff, error) {
	var handoff VoiceHandoff
	err := walkWire(raw, func(field int, value []byte, number uint64) error {
		switch field {
		case 2:
			return walkWire(value, func(field int, value []byte, number uint64) error {
				if field == 1 {
					handoff.Text = append(handoff.Text, string(value))
				}
				return nil
			})
		case 14:
			var blob Blob
			err := walkWire(value, func(field int, value []byte, number uint64) error {
				switch field {
				case 1:
					blob.MIME = string(value)
				case 2:
					blob.Data = value
				}
				return nil
			})
			if blob.Data != nil {
				handoff.Media = append(handoff.Media, blob)
			}
			return err
		}
		return nil
	})
	return handoff, err
}

// 智能体状态更新中的会话运行状态
const (
	voiceIdle    = 1
	voiceRunning = 2
)

// stepGenerating 为智能体步骤生成中的状态，完成为 stepDone
const stepGenerating = 8

// agentUpdate 编码 StreamAgentStateUpdatesResponse：轨迹、运行状态、可选的主轨迹步骤更新与结束原因
func agentUpdate(trajectory string, status int, steps []byte, finished bool) []byte {
	update := appendString(nil, 2, trajectory)
	update = appendVarint(update, 3, uint64(status))
	if finished {
		update = appendBytes(update, 6, appendVarint(nil, 1, 4))
	}
	if steps != nil {
		update = appendBytes(update, 7, appendBytes(nil, 1, steps))
	}
	return appendBytes(nil, 1, update)
}

// stepsUpdate 编码一个步骤的更新：下标、步骤与轨迹总步数
func stepsUpdate(index int, step []byte) []byte {
	b := appendBytes(nil, 1, binary.AppendUvarint(nil, uint64(index)))
	b = appendBytes(b, 2, step)
	return appendVarint(b, 3, uint64(index+1))
}

// VoiceIdleState 返回订阅建立时官方回复的空闲状态
func VoiceIdleState(trajectory string) []byte {
	return agentUpdate(trajectory, voiceIdle, []byte{}, false)
}

// VoiceRunningState 返回智能体开始处理时的运行状态
func VoiceRunningState(trajectory string) []byte {
	return agentUpdate(trajectory, voiceRunning, nil, false)
}

// VoiceGeneratingState 返回回复步骤生成中的状态，index 为回复步骤的下标
func VoiceGeneratingState(trajectory string, index int) []byte {
	return agentUpdate(trajectory, voiceRunning, stepsUpdate(index, appendVarint(nil, 4, stepGenerating)), false)
}

// VoiceReplyState 返回回复步骤完成的状态，语音模式朗读 text
func VoiceReplyState(trajectory string, index int, text string) []byte {
	step := appendVarint(nil, 4, stepDone)
	step = appendBytes(step, 20, appendString(nil, 1, text))
	return agentUpdate(trajectory, voiceRunning, stepsUpdate(index, step), false)
}

// VoiceFinishedState 返回回合结束、智能体回到空闲的状态
func VoiceFinishedState(trajectory string) []byte {
	return agentUpdate(trajectory, voiceIdle, nil, true)
}

// ModelEnum 返回目录条目在 language_server 模型枚举中的值
func ModelEnum(model CatalogModel) (int, bool) {
	value, ok := activeSession().Models[model.Model]
	return value, ok
}
