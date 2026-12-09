package antigravity

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/proxy"
	"golang.org/x/oauth2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/mem"
)

const (
	// aicodeTarget 为语音转写 gRPC 连接的目标
	aicodeTarget = "aicode.googleapis.com:443"
	// bidiMethod 为官方语音转写打开的双向流方法
	bidiMethod = "/google.gca.aicode.v1alpha.PredictionService/BidiGenerateContent"
	// transcriptionMIME 为音频块的 MIME，16 kHz 单声道 16 位小端 PCM
	transcriptionMIME = "audio/pcm;rate=16000"
	// grpcUserAgent 为 grpc-go 写出的 User-Agent，也是经 HTTP 代理时 CONNECT 的 User-Agent
	grpcUserAgent = "grpc-go/" + grpc.Version
)

var (
	// transcriptionInterval 为相邻音频块的发送间隔
	transcriptionInterval = 40 * time.Millisecond
	// transcriptionMaxDuration 为官方听写会话的单条流最长持续时间
	transcriptionMaxDuration = 4 * time.Minute
	// transcriptionSegmentDuration 为单段音频的最大时长，留出建连与收尾余量以确保不触达 transcriptionMaxDuration
	transcriptionSegmentDuration = 3*time.Minute + 45*time.Second
	// openTranscribe 为打开转写双向流的入口，供单测替换为本地替身流
	openTranscribe = func(c *Client, ctx context.Context) (transcribeStream, error) { return c.OpenLive(ctx) }
)

// transcribeStream 为转写所需的双向流接口，由 LiveStream 实现
type transcribeStream interface {
	Send([]byte) error
	Recv() ([]byte, error)
	CloseSend() error
	Close()
}

// rawCodec 原样收发已编码的 protobuf 字节，名称为空使请求的 content-type 为 application/grpc
type rawCodec struct{}

// Marshal 返回已编码的消息
func (rawCodec) Marshal(v any) (mem.BufferSlice, error) {
	return mem.BufferSlice{mem.SliceBuffer(*v.(*[]byte))}, nil
}

// Unmarshal 复制收到的消息
func (rawCodec) Unmarshal(data mem.BufferSlice, v any) error {
	*v.(*[]byte) = data.Materialize()
	return nil
}

// Name 返回空的 content-subtype
func (rawCodec) Name() string { return "" }

// bearer 以账户 token 为每次 gRPC 调用写入 authorization 与可选的 x-aicode-account-track 元数据
type bearer struct {
	source       oauth2.TokenSource
	accountTrack string
}

// GetRequestMetadata 以调用方的 ctx 取得 access token，返回 Bearer 授权头与账户轨道元数据
func (b bearer) GetRequestMetadata(ctx context.Context, _ ...string) (map[string]string, error) {
	token, err := tokenContext(ctx, b.source)
	if err != nil {
		return nil, err
	}
	md := map[string]string{"authorization": token.Type() + " " + token.AccessToken}
	if b.accountTrack != "" {
		md["x-aicode-account-track"] = b.accountTrack
	}
	return md, nil
}

// RequireTransportSecurity 要求 TLS
func (bearer) RequireTransportSecurity() bool { return true }

// Transcription 表示一次语音转写的最终文本与流中各消息
type Transcription struct {
	Text     string
	Messages []string
}

// transcriptionSegmentBytes 返回单段转写会话的最大 PCM 字节数，按 VoiceMicFrame 对齐
func transcriptionSegmentBytes() int {
	frames := max(int(transcriptionSegmentDuration/transcriptionInterval), 1)
	return frames * VoiceMicFrame
}

// Transcribe 经 BidiGenerateContent 双向流按实时节奏转写 16 kHz 单声道 PCM；超过单段上限的音频分段发送并按顺序合并，每段独立受 transcriptionMaxDuration 限制；收到上游消息与每段完成时调用 progress
// 帧格式与发送节奏见 docs/protocol.md“语音转写双向流”
func (c *Client) Transcribe(ctx context.Context, model string, pcm []byte, progress func()) (Transcription, error) {
	limit := transcriptionSegmentBytes()
	if len(pcm) <= limit {
		seg, err := c.transcribeSegment(ctx, model, pcm, progress)
		if err == nil && progress != nil {
			progress()
		}
		return seg, err
	}
	var merged Transcription
	var texts []string
	for offset := 0; offset < len(pcm); offset += limit {
		chunk := pcm[offset:min(offset+limit, len(pcm))]
		seg, err := c.transcribeSegment(ctx, model, chunk, progress)
		merged.Messages = append(merged.Messages, seg.Messages...)
		if err != nil {
			return merged, err
		}
		if progress != nil {
			progress()
		}
		if seg.Text != "" {
			texts = append(texts, seg.Text)
		}
	}
	merged.Text = strings.Join(texts, " ")
	return merged, nil
}

// transcribeSegment 在单条 BidiGenerateContent 双向流内按实时节奏转写一段不超过上限的 PCM，单流最长不超过 transcriptionMaxDuration
func (c *Client) transcribeSegment(ctx context.Context, model string, pcm []byte, progress func()) (Transcription, error) {
	ctx, cancel := context.WithTimeout(ctx, transcriptionMaxDuration)
	defer cancel()
	started := time.Now()
	stream, err := openTranscribe(c, ctx)
	if err != nil {
		return Transcription{}, transcriptionError(ctx, err)
	}
	defer stream.Close()
	if err := stream.Send(setupMessage(model)); err != nil {
		return Transcription{}, transcriptionError(ctx, err)
	}
	var result Transcription
	var texts []string
	receive := func() (serverMessage, error) {
		raw, err := stream.Recv()
		if err != nil {
			return serverMessage{}, err
		}
		if progress != nil {
			progress()
		}
		result.Messages = append(result.Messages, base64.StdEncoding.EncodeToString(raw))
		return parseServerMessage(raw)
	}
	first, err := receive()
	if err != nil {
		return result, transcriptionError(ctx, err)
	}
	if !first.setupComplete {
		return result, fmt.Errorf("aicode BidiGenerateContent: first message is not setupComplete")
	}
	received := make(chan error, 1)
	go func() {
		for {
			message, err := receive()
			if err != nil {
				received <- err
				return
			}
			if message.inputTranscription != "" {
				texts = append(texts, message.inputTranscription)
			}
		}
	}()
	recvJoined := false
	var recvErr error
	waitRecv := func() error {
		if !recvJoined {
			recvJoined = true
			recvErr = <-received
		}
		return recvErr
	}
	defer func() {
		stream.Close()
		waitRecv()
	}()
	if err := stream.Send(realtimeInput(5, nil)); err != nil {
		return Transcription{}, transcriptionError(ctx, err)
	}
	ticker := time.NewTicker(transcriptionInterval)
	defer ticker.Stop()
	for offset := 0; offset < len(pcm); {
		due := min(len(pcm), (int(time.Since(started)/transcriptionInterval)+1)*VoiceMicFrame)
		for ; offset < due; offset += VoiceMicFrame {
			if err := stream.Send(realtimeInput(1, audioBlob(pcm[offset:min(offset+VoiceMicFrame, len(pcm))]))); err != nil {
				return Transcription{}, transcriptionError(ctx, err)
			}
		}
		if offset < len(pcm) {
			select {
			case <-ticker.C:
			case <-ctx.Done():
				return Transcription{}, ctx.Err()
			}
		}
	}
	if err := stream.Send(realtimeInput(6, nil)); err != nil {
		return Transcription{}, transcriptionError(ctx, err)
	}
	if err := stream.CloseSend(); err != nil {
		return Transcription{}, transcriptionError(ctx, err)
	}
	if err := waitRecv(); !errors.Is(err, io.EOF) {
		return Transcription{}, transcriptionError(ctx, err)
	}
	result.Text = strings.Join(texts, " ")
	return result, nil
}

// transcriptionError 在调用方取消时返回取消原因，否则返回带方法名的 gRPC 错误
func transcriptionError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if strings.HasPrefix(err.Error(), "aicode ") {
		return err
	}
	return fmt.Errorf("aicode BidiGenerateContent: %w", err)
}

// setupMessage 编码 setup：模型、关闭自动语音活动检测与输入转写
func setupMessage(model string) []byte {
	setup := appendString(nil, 1, model)
	setup = appendBytes(setup, 5, appendBytes(nil, 6, appendVarint(nil, 1, 1)))
	setup = appendBytes(setup, 8, nil)
	return appendBytes(nil, 1, setup)
}

// realtimeInput 编码 realtimeInput 的一个字段：1 为音频，5 为 activity start，6 为 activity end
func realtimeInput(field int, value []byte) []byte {
	return appendBytes(nil, 3, appendBytes(nil, field, value))
}

// audioBlob 编码一个音频块
func audioBlob(data []byte) []byte {
	return appendBytes(appendString(nil, 1, transcriptionMIME), 2, data)
}

// serverMessage 表示服务端消息中转写所需的字段
type serverMessage struct {
	setupComplete      bool
	inputTranscription string
}

// parseServerMessage 解码 setupComplete 与 serverContent 中的 inputTranscription
func parseServerMessage(raw []byte) (serverMessage, error) {
	var message serverMessage
	err := walkWire(raw, func(field int, value []byte, _ uint64) error {
		switch field {
		case 1:
			message.setupComplete = true
		case 2:
			return walkWire(value, func(field int, value []byte, _ uint64) error {
				if field != 6 {
					return nil
				}
				return walkWire(value, func(field int, value []byte, _ uint64) error {
					if field == 1 {
						message.inputTranscription = string(value)
					}
					return nil
				})
			})
		}
		return nil
	})
	return message, err
}

// dialAICode 按账户代理建立到 aicode 的 TCP 连接：http 与 https 代理以 User-Agent 为 agent 的 CONNECT 请求建立隧道，socks5 代理经 SOCKS5，没有代理时直连
func (c *Client) dialAICode(ctx context.Context, address, agent string) (net.Conn, error) {
	var target *url.URL
	if c.proxy != nil {
		var err error
		if target, err = c.proxy(&http.Request{URL: &url.URL{Scheme: "https", Host: address}}); err != nil {
			return nil, err
		}
	}
	dialer := upstreamDialer()
	if target == nil {
		return dialer.DialContext(ctx, "tcp", address)
	}
	switch target.Scheme {
	case "socks5", "socks5h":
		via, err := proxy.FromURL(target, dialer)
		if err != nil {
			return nil, err
		}
		return via.(proxy.ContextDialer).DialContext(ctx, "tcp", address)
	case "http", "https":
	default:
		return nil, fmt.Errorf("proxy scheme %q is not supported for aicode gRPC", target.Scheme)
	}
	port := target.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[target.Scheme]
	}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(target.Hostname(), port))
	if err != nil {
		return nil, err
	}
	if target.Scheme == "https" {
		conn = tls.Client(conn, &tls.Config{ServerName: target.Hostname()})
	}
	request := &http.Request{Method: http.MethodConnect, URL: &url.URL{Host: address}, Header: http.Header{"User-Agent": {agent}}}
	if user := target.User; user != nil {
		password, _ := user.Password()
		request.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user.Username()+":"+password)))
	}
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
		defer conn.SetDeadline(time.Time{})
	}
	if err := request.Write(conn); err != nil {
		conn.Close()
		return nil, err
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, request)
	if err != nil {
		conn.Close()
		return nil, err
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		conn.Close()
		return nil, fmt.Errorf("proxy CONNECT %s: %s", address, response.Status)
	}
	if reader.Buffered() != 0 {
		conn.Close()
		return nil, fmt.Errorf("proxy CONNECT %s: unexpected data after response", address)
	}
	return conn, nil
}
