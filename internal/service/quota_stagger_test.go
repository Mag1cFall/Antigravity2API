package service

import (
	"context"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mag1cFall/Antigravity2API/internal/auth"
	"github.com/Mag1cFall/Antigravity2API/internal/balancer"
	"github.com/Mag1cFall/Antigravity2API/internal/config"
)

// TestScheduledQuotaAccountsAndRefreshActiveQuotaSkipPausedAndIdle 验证错峰定时调度列表与单账户后台读取均跳过停用、待验证、缺少产品许可、invalid_grant 与空闲账户
func TestScheduledQuotaAccountsAndRefreshActiveQuotaSkipPausedAndIdle(t *testing.T) {
	dir := t.TempDir()
	store, err := auth.Open(filepath.Join(dir, "auth"), nil)
	if err != nil {
		t.Fatal(err)
	}
	for idx, item := range []struct {
		id      string
		enabled bool
	}{
		{"active", true},
		{"idle", true},
		{"disabled", false},
		{"verify", true},
		{"unlicensed", true},
		{"badgrant", true},
		{"transient", true},
	} {
		if err := store.Save(&auth.Account{
			ID:      item.id,
			Email:   item.id + "@example.com",
			Enabled: item.enabled,
			AddedAt: time.Now().Add(time.Duration(idx) * time.Second),
		}); err != nil {
			t.Fatal(err)
		}
	}

	cfg := config.Default()
	cfg.RuntimeDir = dir
	cfg.WeeklyQuotaWarmup = false
	svc := &Service{
		store: store,
		pool:  balancer.New(2),
		live:  new(atomic.Pointer[config.Config]),
		accounts: map[string]*account{
			"active": {id: "active"},
			"idle":   {id: "idle"},
		},
		failures: map[string]string{
			"verify":     verifyReason(nil) + "https://accounts.google.com/verify",
			"unlicensed": licenseReason("no subscription"),
			"badgrant":   `oauth2: "invalid_grant"`,
			"transient":  "dial tcp timeout",
		},
		quotas: map[string]quotaRead{
			"active": {at: time.Now().Add(-2 * time.Minute)},
			"idle":   {at: time.Now().Add(-time.Minute)},
		},
		lastUsed: map[string]time.Time{
			"active": time.Now(),
		},
	}
	svc.live.Store(&cfg)

	got := svc.ScheduledQuotaAccounts()
	want := []string{"active", "idle", "transient"}
	if !slices.Equal(got, want) {
		t.Fatalf("ScheduledQuotaAccounts = %v, want %v", got, want)
	}

	for _, id := range []string{"idle", "disabled", "verify", "unlicensed", "badgrant", "transient", "missing"} {
		polled, err := svc.RefreshActiveQuota(context.Background(), id)
		if polled || err != nil {
			t.Fatalf("RefreshActiveQuota(%q) = (%v, %v), want (false, nil)", id, polled, err)
		}
	}
}
