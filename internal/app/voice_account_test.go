package app

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/Mag1cFall/Antigravity2API/internal/antigravity"
	"github.com/Mag1cFall/Antigravity2API/internal/requestdb"
)

type voiceStubService struct {
	lastGenerate antigravity.GenerateRequest
}

func (s *voiceStubService) Models(context.Context) ([]antigravity.Model, error) { return nil, nil }
func (s *voiceStubService) CountTokens(context.Context, antigravity.GenerateRequest) (int64, error) {
	return 1, nil
}
func (s *voiceStubService) Generate(_ context.Context, request antigravity.GenerateRequest) (<-chan antigravity.Event, error) {
	s.lastGenerate = request
	ch := make(chan antigravity.Event, 1)
	ch <- antigravity.Event{Kind: antigravity.EventFinish, FinishReason: "STOP"}
	close(ch)
	return ch, nil
}

// TestRecordingGeneratePreservesVoiceAccount 验证 Live 语音子请求指定的账户不被公开包装器覆盖，同时仍受 API key 绑定账户限制
func TestRecordingGeneratePreservesVoiceAccount(t *testing.T) {
	stub := &voiceStubService{}
	srv := &server{events: newHub()}
	rec := recordingService{Service: stub, server: srv}

	trace := requestdb.NewTrace(time.Now(), requestdb.Row{ID: "req_voice"})
	active := &activeRequest{trace: trace, accounts: []string{"acc-a", "acc-b"}, account: ""}
	ctx := requestdb.WithTrace(context.WithValue(context.Background(), activeKey{}, active), trace)

	events, err := rec.Generate(ctx, antigravity.GenerateRequest{ID: "live-1", Model: "gemini-3-flash", AccountID: "acc-a"})
	if err != nil {
		t.Fatal(err)
	}
	for range events {
	}
	if stub.lastGenerate.AccountID != "acc-a" {
		t.Fatalf("AccountID = %q, want acc-a", stub.lastGenerate.AccountID)
	}
	if !slices.Equal(stub.lastGenerate.Accounts, []string{"acc-a", "acc-b"}) {
		t.Fatalf("Accounts = %v, want [acc-a acc-b]", stub.lastGenerate.Accounts)
	}

	activeWithHeader := &activeRequest{trace: trace, accounts: []string{"acc-a", "acc-b"}, account: "acc-b"}
	ctx2 := requestdb.WithTrace(context.WithValue(context.Background(), activeKey{}, activeWithHeader), trace)
	events2, err := rec.Generate(ctx2, antigravity.GenerateRequest{ID: "chat-1", Model: "gemini-3-flash"})
	if err != nil {
		t.Fatal(err)
	}
	for range events2 {
	}
	if stub.lastGenerate.AccountID != "acc-b" {
		t.Fatalf("header AccountID = %q, want acc-b", stub.lastGenerate.AccountID)
	}
}
