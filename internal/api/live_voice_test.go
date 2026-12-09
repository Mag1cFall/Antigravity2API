package api

import (
	"bytes"
	"context"
	"encoding/hex"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/encoding/protowire"

	"github.com/Mag1cFall/Antigravity2API/internal/antigravity"
)

type voiceStubConn struct {
	in   chan []byte
	out  chan []byte
	done chan struct{}
	once sync.Once
}

func newVoiceStubConn() *voiceStubConn {
	return &voiceStubConn{in: make(chan []byte, 16), out: make(chan []byte, 32), done: make(chan struct{})}
}

func (c *voiceStubConn) Send(message []byte) error {
	select {
	case c.out <- bytes.Clone(message):
		return nil
	case <-c.done:
		return io.EOF
	}
}

func (c *voiceStubConn) Recv() ([]byte, error) {
	select {
	case msg := <-c.in:
		return msg, nil
	case <-c.done:
		return nil, io.EOF
	}
}

func (c *voiceStubConn) Close() { c.once.Do(func() { close(c.done) }) }

type voiceStubService struct {
	model        antigravity.CatalogModel
	device       antigravity.Device
	modelConfigs []byte
	upstream     *voiceStubConn
	observer     *voiceStubConn
	setup        [][]byte
}

func (s *voiceStubService) Models(context.Context) ([]antigravity.Model, error) { return nil, nil }
func (s *voiceStubService) Generate(context.Context, antigravity.GenerateRequest) (<-chan antigravity.Event, error) {
	return nil, nil
}
func (s *voiceStubService) CountTokens(context.Context, antigravity.GenerateRequest) (int64, error) {
	return 0, nil
}

func (s *voiceStubService) OpenLive(_ context.Context, request antigravity.LiveRequest) (*antigravity.LiveSession, error) {
	messages, err := request.Setup(s.model, s.device)
	if err != nil {
		return nil, err
	}
	s.setup = messages
	first := <-s.upstream.in
	return &antigravity.LiveSession{
		Model:          s.model,
		Voice:          true,
		Stream:         s.upstream,
		First:          first,
		Account:        "voice-test",
		ModelConfigs:   s.modelConfigs,
		ObserverStream: s.observer,
		OpenObserver:   func(context.Context) (antigravity.LiveConn, error) { return s.observer, nil },
		Close:          func(error) {},
	}, nil
}

func testWireField(num protowire.Number, val []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(nil, num, protowire.BytesType), val)
}

func testWireVarint(num protowire.Number, val uint64) []byte {
	return protowire.AppendVarint(protowire.AppendTag(nil, num, protowire.VarintType), val)
}

func testVoiceServerMsg(num protowire.Number, val []byte) []byte {
	return testWireField(1, testWireField(num, val))
}

func extractWireBytes(raw []byte, path ...protowire.Number) ([]byte, bool) {
	cur := raw
	for _, want := range path {
		found := false
		for len(cur) > 0 {
			num, typ, n := protowire.ConsumeTag(cur)
			if n < 0 {
				return nil, false
			}
			cur = cur[n:]
			switch typ {
			case protowire.BytesType:
				val, m := protowire.ConsumeBytes(cur)
				if m < 0 {
					return nil, false
				}
				cur = cur[m:]
				if num == want {
					cur = val
					found = true
				}
			default:
				m := protowire.ConsumeFieldValue(num, typ, cur)
				if m < 0 {
					return nil, false
				}
				cur = cur[m:]
			}
			if found {
				break
			}
		}
		if !found {
			return nil, false
		}
	}
	return cur, true
}

// TestVoiceSetupUsesDeviceLanguageHint 验证客户端未传 speechConfig.languageCode 时，Setup 字段 13 仍按账户机器档案语言编码与官方 2.39.0 一致的语音语言提示；客户端显式传入时以客户端为准
func TestVoiceSetupUsesDeviceLanguageHint(t *testing.T) {
	model := antigravity.CatalogModel{ID: "gemini-4-neon-high", Model: "MODEL_PLACEHOLDER_M532", Agent: true}
	device := antigravity.Device{OS: "windows", Arch: "amd64", Profile: &antigravity.MachineProfile{Version: 1, Locale: "zh-CN"}}
	messages, err := voiceSetup(liveSetup{Model: model.ID}, model, device, "18f8309c-98c2-475a-ba3f-8042fab0c58e")
	if err != nil {
		t.Fatalf("voiceSetup: %v", err)
	}
	hint, ok := extractWireBytes(messages[0], 1, 1, 13)
	if !ok {
		t.Fatalf("Setup field 13 (asr_hints) missing when client omits languageCode; setup=%x", messages[0])
	}
	want, _ := hex.DecodeString("080310012a0b636d6e2d48616e732d434e")
	if !bytes.Equal(hint, want) {
		t.Fatalf("Setup.13 = %x, want %x", hint, want)
	}
	explicit, err := voiceSetup(liveSetup{Model: model.ID, GenerationConfig: geminiGenerationConfig{SpeechConfig: []byte(`{"languageCode":"ja-JP"}`)}}, model, device, "18f8309c-98c2-475a-ba3f-8042fab0c58e")
	if err != nil {
		t.Fatalf("voiceSetup explicit: %v", err)
	}
	explicitHint, ok := extractWireBytes(explicit[0], 1, 1, 13, 5)
	if !ok || string(explicitHint) != "ja-JP" {
		t.Fatalf("explicit Setup.13.5 = %q (%v), want ja-JP", explicitHint, ok)
	}
}

// TestVoiceMethod5RepliesWithModelConfigData 验证服务端发起 method=5 (GET_CASCADE_MODEL_CONFIG_DATA) 时回复本地目录编码的 CascadeModelConfigData 并正常结束调用
func TestVoiceMethod5RepliesWithModelConfigData(t *testing.T) {
	catalogRaw := []byte(`{
		"models": {
			"gemini-4-neon-high": {
				"displayName": "Gemini 4 Neon (High)",
				"model": "MODEL_PLACEHOLDER_M532",
				"supportsImages": true,
				"tagTitle": "New",
				"tagDescription": "For most deep reasoning and complex problems"
			}
		},
		"defaultAgentModelId": "gemini-4-neon-high",
		"agentModelSorts": [{"displayName": "Recommended", "groups": [{"modelIds": ["gemini-4-neon-high"]}]}]
	}`)
	wantPayload := antigravity.VoiceModelConfigData(catalogRaw)
	upstream, observer := newVoiceStubConn(), newVoiceStubConn()
	svc := &voiceStubService{
		model:        antigravity.CatalogModel{ID: "gemini-4-neon-high", Model: "MODEL_PLACEHOLDER_M532", Agent: true},
		device:       antigravity.Device{OS: "windows", Arch: "amd64", Profile: &antigravity.MachineProfile{Version: 1, Locale: "zh-CN"}},
		modelConfigs: wantPayload,
		upstream:     upstream,
		observer:     observer,
	}
	upstream.in <- testVoiceServerMsg(2, testWireVarint(1, 2))
	srv := httptest.NewServer(NewHandler(svc, Options{APIKeys: func() []string { return nil }, FilesDir: t.TempDir()}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()

	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"setup":{"model":"models/gemini-4-neon-high"}}`)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := conn.Read(ctx); err != nil {
		t.Fatal(err)
	}

	// 服务端发 LanguageServerCall{id: 2, start: {method: 5}}
	upstream.in <- testVoiceServerMsg(3, append(testWireVarint(1, 2), testWireField(2, testWireVarint(1, 5))...))

	var payload []byte
	var ended bool
	deadline := time.After(3 * time.Second)
	for !ended {
		select {
		case msg := <-upstream.out:
			reply, ok := extractWireBytes(msg, 1, 4)
			if !ok {
				continue
			}
			if resp, ok := extractWireBytes(reply, 2); ok {
				payload = resp
			}
			if _, ok := extractWireBytes(reply, 3); ok {
				ended = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for method=5 reply")
		}
	}
	if !bytes.Equal(payload, wantPayload) {
		t.Fatalf("method=5 reply payload = %x, want %x", payload, wantPayload)
	}
}
