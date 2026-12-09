package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/Mag1cFall/Antigravity2API/internal/antigravity"
	"github.com/Mag1cFall/Antigravity2API/internal/api"
	"github.com/Mag1cFall/Antigravity2API/internal/config"
)

type scopeStubService struct {
	modelsByAccount map[string][]antigravity.Model
}

func (s *scopeStubService) Models(context.Context) ([]antigravity.Model, error) {
	var all []antigravity.Model
	for _, list := range s.modelsByAccount {
		all = append(all, list...)
	}
	return all, nil
}

func (s *scopeStubService) ModelsFor(_ context.Context, accountID string, accounts []string) ([]antigravity.Model, error) {
	var out []antigravity.Model
	for id, list := range s.modelsByAccount {
		if len(accounts) > 0 && !slices.Contains(accounts, id) {
			continue
		}
		if accountID != "" && id != accountID {
			continue
		}
		out = append(out, list...)
	}
	return out, nil
}

func (s *scopeStubService) Generate(context.Context, antigravity.GenerateRequest) (<-chan antigravity.Event, error) {
	ch := make(chan antigravity.Event, 1)
	ch <- antigravity.Event{Kind: antigravity.EventFinish, FinishReason: "STOP"}
	close(ch)
	return ch, nil
}

func (s *scopeStubService) CountTokens(context.Context, antigravity.GenerateRequest) (int64, error) {
	return 1, nil
}

// TestPublicModelsScopedByAPIKey 验证 GET /v1/models、/v1beta/models 与单模型查询都按 API key 绑定账户与指定账户头过滤
func TestPublicModelsScopedByAPIKey(t *testing.T) {
	stub := &scopeStubService{
		modelsByAccount: map[string][]antigravity.Model{
			"acc-a": {{ID: "model-a", Name: "Model A", OutputTokenLimit: 8192}},
			"acc-b": {{ID: "model-b", Name: "Model B", OutputTokenLimit: 8192}},
		},
	}
	cfg := config.Default()
	cfg.APIKeys = []string{"sk-a"}
	cfg.APIKeyAccounts = map[string][]string{"sk-a": {"acc-a"}}
	srv := &server{
		boot:   config.Config{RuntimeDir: t.TempDir()},
		live:   new(atomic.Pointer[config.Config]),
		events: newHub(),
	}
	srv.live.Store(&cfg)
	handler := srv.recordPublic(api.NewHandler(recordingService{Service: stub, server: srv}, api.Options{
		APIKeys: func() []string { return srv.live.Load().APIKeys },
	}))

	// 1. GET /v1/models 只返回 acc-a 的模型
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer sk-a")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/models status=%d body=%s", rec.Code, rec.Body.String())
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 1 || list.Data[0].ID != "model-a" {
		t.Fatalf("GET /v1/models data = %+v, want [model-a]", list.Data)
	}

	// 2. GET /v1/models/model-b 对只绑 acc-a 的 key 返回 404
	reqSingle := httptest.NewRequest(http.MethodGet, "/v1/models/model-b", nil)
	reqSingle.Header.Set("Authorization", "Bearer sk-a")
	recSingle := httptest.NewRecorder()
	handler.ServeHTTP(recSingle, reqSingle)
	if recSingle.Code != http.StatusNotFound {
		t.Fatalf("GET /v1/models/model-b status=%d, want 404 (body=%s)", recSingle.Code, recSingle.Body.String())
	}

	// 3. GET /v1beta/models 只返回 acc-a 的模型
	reqGemini := httptest.NewRequest(http.MethodGet, "/v1beta/models", nil)
	reqGemini.Header.Set("x-goog-api-key", "sk-a")
	recGemini := httptest.NewRecorder()
	handler.ServeHTTP(recGemini, reqGemini)
	if recGemini.Code != http.StatusOK {
		t.Fatalf("GET /v1beta/models status=%d body=%s", recGemini.Code, recGemini.Body.String())
	}
	var gList struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(recGemini.Body.Bytes(), &gList); err != nil {
		t.Fatal(err)
	}
	if len(gList.Models) != 1 || gList.Models[0].Name != "models/model-a" {
		t.Fatalf("GET /v1beta/models = %+v, want [models/model-a]", gList.Models)
	}

	// 4. GET /v1beta/models/model-b 对只绑 acc-a 的 key 返回 404
	reqGeminiSingle := httptest.NewRequest(http.MethodGet, "/v1beta/models/model-b", nil)
	reqGeminiSingle.Header.Set("x-goog-api-key", "sk-a")
	recGeminiSingle := httptest.NewRecorder()
	handler.ServeHTTP(recGeminiSingle, reqGeminiSingle)
	if recGeminiSingle.Code != http.StatusNotFound {
		t.Fatalf("GET /v1beta/models/model-b status=%d, want 404", recGeminiSingle.Code)
	}

	// 5. 指定账户头与 key 绑定取交集：sk-a 指定 acc-b 应得到空目录
	reqCross := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	reqCross.Header.Set("Authorization", "Bearer sk-a")
	reqCross.Header.Set(accountHeader, "acc-b")
	recCross := httptest.NewRecorder()
	handler.ServeHTTP(recCross, reqCross)
	if recCross.Code != http.StatusOK {
		t.Fatalf("GET /v1/models cross status=%d body=%s", recCross.Code, recCross.Body.String())
	}
	var crossList struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recCross.Body.Bytes(), &crossList); err != nil {
		t.Fatal(err)
	}
	if len(crossList.Data) != 0 {
		t.Fatalf("GET /v1/models cross data = %+v, want empty", crossList.Data)
	}
}
