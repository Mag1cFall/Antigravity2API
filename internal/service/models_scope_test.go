package service

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/Mag1cFall/Antigravity2API/internal/antigravity"
	"github.com/Mag1cFall/Antigravity2API/internal/auth"
	"github.com/Mag1cFall/Antigravity2API/internal/balancer"
	"github.com/Mag1cFall/Antigravity2API/internal/config"
)

// TestModelsForIntersectsAccountAndKeyBinding 验证显式指定账户时仍与 API key 绑定的账户列表取交集
func TestModelsForIntersectsAccountAndKeyBinding(t *testing.T) {
	store, err := auth.Open(filepath.Join(t.TempDir(), "auth"), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"acc-a", "acc-b"} {
		if err := store.Save(&auth.Account{ID: id, Email: id + "@example.com", Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	pool := balancer.New(2)
	catA := []antigravity.CatalogModel{{ID: "model-a", Model: "M_A", Agent: true, MaxOutputTokens: 8192}}
	catB := []antigravity.CatalogModel{{ID: "model-b", Model: "M_B", Agent: true, MaxOutputTokens: 8192}}
	pool.Set("acc-a", catA)
	pool.Set("acc-b", catB)

	cfg := config.Default()
	svc := &Service{
		store: store,
		pool:  pool,
		live:  new(atomic.Pointer[config.Config]),
		catalogs: map[string][]antigravity.CatalogModel{
			"acc-a": catA,
			"acc-b": catB,
		},
	}
	svc.live.Store(&cfg)

	// key 绑定 acc-a、请求头指定 acc-b：交集为空，不得返回 acc-b 的 model-b
	models, err := svc.ModelsFor(context.Background(), "acc-b", []string{"acc-a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 0 {
		t.Fatalf("ModelsFor(acc-b, [acc-a]) = %+v, want empty", models)
	}
	// key 绑定 acc-a、请求头指定 acc-a：交集为 acc-a，返回 model-a
	modelsA, err := svc.ModelsFor(context.Background(), "acc-a", []string{"acc-a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(modelsA) != 1 || modelsA[0].ID != "model-a" {
		t.Fatalf("ModelsFor(acc-a, [acc-a]) = %+v, want [model-a]", modelsA)
	}
}

// TestModelsForFiltersAliasesByAccountScope 验证 MODEL_MAPPING 别名只在目标解析到的条目位于本次已过滤目录中时列出，且别名字段取自目标模型
func TestModelsForFiltersAliasesByAccountScope(t *testing.T) {
	store, err := auth.Open(filepath.Join(t.TempDir(), "auth"), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"free-a", "paid-b"} {
		if err := store.Save(&auth.Account{ID: id, Email: id + "@example.com", Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	pool := balancer.New(2)
	catA := []antigravity.CatalogModel{{ID: "model-free", Model: "M_FREE", DisplayName: "Model Free", Agent: true, MaxOutputTokens: 4096}}
	catB := []antigravity.CatalogModel{{ID: "model-paid", Model: "M_PAID", DisplayName: "Model Paid", Agent: true, MaxOutputTokens: 16384}}
	pool.Set("free-a", catA)
	pool.Set("paid-b", catB)

	cfg := config.Default()
	cfg.ModelMapping = []config.ModelAlias{
		{Alias: "alias-free", Model: "model-free"},
		{Alias: "alias-paid", Model: "model-paid"},
	}
	svc := &Service{
		store: store,
		pool:  pool,
		live:  new(atomic.Pointer[config.Config]),
		catalogs: map[string][]antigravity.CatalogModel{
			"free-a": catA,
			"paid-b": catB,
		},
	}
	svc.live.Store(&cfg)

	byID := func(list []antigravity.Model) map[string]antigravity.Model {
		out := make(map[string]antigravity.Model, len(list))
		for _, m := range list {
			out[m.ID] = m
		}
		return out
	}

	// key 仅绑定 free-a：范围内有 model-free -> 列出 alias-free（字段取自 model-free），不列范围外的 alias-paid
	gotA, err := svc.ModelsFor(context.Background(), "", []string{"free-a"})
	if err != nil {
		t.Fatal(err)
	}
	mapA := byID(gotA)
	if _, ok := mapA["alias-paid"]; ok {
		t.Fatalf("ModelsFor(free-a) leaked out-of-scope alias-paid: %+v", gotA)
	}
	if freeAlias, ok := mapA["alias-free"]; !ok || freeAlias.Name != "Model Free" || freeAlias.OutputTokenLimit != 4096 {
		t.Fatalf("ModelsFor(free-a) alias-free = %+v (ok=%v), want Name=Model Free OutputTokenLimit=4096", freeAlias, ok)
	}

	// key 仅绑定 paid-b：范围内有 model-paid -> 列出 alias-paid（字段取自 model-paid），不列范围外的 alias-free
	gotB, err := svc.ModelsFor(context.Background(), "", []string{"paid-b"})
	if err != nil {
		t.Fatal(err)
	}
	mapB := byID(gotB)
	if _, ok := mapB["alias-free"]; ok {
		t.Fatalf("ModelsFor(paid-b) leaked out-of-scope alias-free: %+v", gotB)
	}
	if paidAlias, ok := mapB["alias-paid"]; !ok || paidAlias.Name != "Model Paid" || paidAlias.OutputTokenLimit != 16384 {
		t.Fatalf("ModelsFor(paid-b) alias-paid = %+v (ok=%v), want Name=Model Paid OutputTokenLimit=16384", paidAlias, ok)
	}

	// 交集为空时也不得列出任何别名
	gotEmpty, err := svc.ModelsFor(context.Background(), "paid-b", []string{"free-a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(gotEmpty) != 0 {
		t.Fatalf("ModelsFor(paid-b, [free-a]) = %+v, want empty", gotEmpty)
	}
}
