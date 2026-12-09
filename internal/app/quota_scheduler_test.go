package app

import (
	"testing"
	"time"
)

func TestQuotaSchedulerStaggeredAcrossInterval(t *testing.T) {
	q := newQuotaScheduler()
	accounts := []string{"a", "b", "c", "d", "e", "f"}
	interval := time.Hour
	base := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

	// 6 个账户在 1 小时周期内每 10 分钟错峰刷新 1 个，绝不同时触发
	for i, want := range accounts {
		now := base.Add(time.Duration(i) * 10 * time.Minute)
		id, wait := q.next(now, interval, accounts)
		if id != want || wait != 0 {
			t.Fatalf("slot %d: got (%q, %v), want (%q, 0)", i, id, wait, want)
		}
		q.markRefreshed(id, now)

		// 刚刷完 1 个后立刻再查，必须等待且不超过 quotaPollCap
		id2, wait2 := q.next(now.Add(time.Second), interval, accounts)
		if id2 != "" || wait2 != quotaPollCap {
			t.Fatalf("after slot %d: got (%q, %v), want (\"\", %v)", i, id2, wait2, quotaPollCap)
		}

		// 首轮只在最后一个账户刷完后触发一次 housekeep
		wantHK := i == len(accounts)-1
		if gotHK := q.shouldHousekeep(now, interval, accounts); gotHK != wantHK {
			t.Fatalf("slot %d shouldHousekeep = %v, want %v", i, gotHK, wantHK)
		}
	}

	// 第 2 轮从 t=60m 起按原顺序依次刷新
	t60 := base.Add(time.Hour)
	id, wait := q.next(t60, interval, accounts)
	if id != "a" || wait != 0 {
		t.Fatalf("round 2 first: got (%q, %v), want (\"a\", 0)", id, wait)
	}
}

func TestQuotaSchedulerDynamicAccountsAndInterval(t *testing.T) {
	q := newQuotaScheduler()
	interval := 30 * time.Minute
	base := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

	// 初始 2 个账户（步长 15m）
	id, _ := q.next(base, interval, []string{"a", "b"})
	if id != "a" {
		t.Fatalf("got %q, want a", id)
	}
	q.markRefreshed("a", base)

	// 10 分钟后新增账户 c（共 3 个账户，步长缩短为 10m）
	// 此时距上次刷新已满 10m，按顺序优先调度未刷新过的 b，再在下一个 10m 调度 c
	t10 := base.Add(10 * time.Minute)
	id, wait := q.next(t10, interval, []string{"a", "b", "c"})
	if id != "b" || wait != 0 {
		t.Fatalf("got (%q, %v), want (\"b\", 0)", id, wait)
	}
	q.markRefreshed("b", t10)

	// 移除账户 b 后剩余 2 个账户（步长恢复为 15m），10 分钟后尚不足步长不触发
	if id, wait := q.next(t10.Add(10*time.Minute), interval, []string{"a", "c"}); id != "" || wait != quotaPollCap {
		t.Fatalf("too early: got (%q, %v), want (\"\", %v)", id, wait, quotaPollCap)
	}
	// 15 分钟后满足步长，优先调度从未刷新过的 c，且已删除的 b 不再残留于 lastRun
	t25 := t10.Add(15 * time.Minute)
	if id, wait := q.next(t25, interval, []string{"a", "c"}); id != "c" || wait != 0 {
		t.Fatalf("got (%q, %v), want (\"c\", 0)", id, wait)
	}
	if _, ok := q.lastRun["b"]; ok {
		t.Fatalf("deleted account b should be pruned from lastRun")
	}
	q.markRefreshed("c", t25)

	// 关闭定时刷新（interval=0）时立即停止调度
	if id, wait := q.next(t25.Add(2*time.Hour), 0, []string{"a", "c"}); id != "" || wait != quotaPollCap {
		t.Fatalf("disabled: got (%q, %v), want (\"\", %v)", id, wait, quotaPollCap)
	}
}

func TestQuotaSchedulerShortIntervalSubMinuteStep(t *testing.T) {
	q := newQuotaScheduler()
	accounts := []string{"a", "b", "c", "d", "e", "f"}
	interval := time.Minute // 步长 = 10s
	base := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

	id, _ := q.next(base, interval, accounts)
	if id != "a" {
		t.Fatalf("got %q, want a", id)
	}
	q.markRefreshed("a", base)

	// 3 秒后还剩 7 秒
	id, wait := q.next(base.Add(3*time.Second), interval, accounts)
	if id != "" || wait != 7*time.Second {
		t.Fatalf("got (%q, %v), want (\"\", 7s)", id, wait)
	}

	// 10 秒后应调度 b
	id, wait = q.next(base.Add(10*time.Second), interval, accounts)
	if id != "b" || wait != 0 {
		t.Fatalf("got (%q, %v), want (\"b\", 0)", id, wait)
	}
}

func TestQuotaSchedulerSkippedIdleAccountsPreserveStepAndHousekeep(t *testing.T) {
	q := newQuotaScheduler()
	accounts := []string{"idle", "a", "b"}
	interval := 30 * time.Minute // 步长 10m
	base := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

	// idle 跳过不占用步长，同一时刻立即调度下一个活动账户 a
	id, wait := q.next(base, interval, accounts)
	if id != "idle" || wait != 0 {
		t.Fatalf("slot 0: got (%q, %v), want (\"idle\", 0)", id, wait)
	}
	q.markSkipped("idle", base)
	if q.shouldHousekeep(base, interval, accounts) {
		t.Fatalf("shouldHousekeep fired before all accounts visited")
	}

	id, wait = q.next(base, interval, accounts)
	if id != "a" || wait != 0 {
		t.Fatalf("after skip: got (%q, %v), want (\"a\", 0)", id, wait)
	}
	q.markRefreshed("a", base)

	// a 刷新后，b 必须等待一个完整步长（10m）
	if id, wait := q.next(base.Add(5*time.Minute), interval, accounts); id != "" || wait != quotaPollCap {
		t.Fatalf("mid-step: got (%q, %v), want (\"\", %v)", id, wait, quotaPollCap)
	}
	t10 := base.Add(10 * time.Minute)
	id, wait = q.next(t10, interval, accounts)
	if id != "b" || wait != 0 {
		t.Fatalf("at step: got (%q, %v), want (\"b\", 0)", id, wait)
	}
	q.markRefreshed("b", t10)
	if !q.shouldHousekeep(t10, interval, accounts) {
		t.Fatalf("shouldHousekeep did not fire after all accounts visited")
	}

	// 全部账户都空闲时，首轮跳过完所有账户仍触发一次 housekeep，之后按 interval 周期触发
	qIdle := newQuotaScheduler()
	for i, acc := range []string{"x", "y"} {
		got, _ := qIdle.next(base, interval, []string{"x", "y"})
		if got != acc {
			t.Fatalf("idle round %d: got %q, want %q", i, got, acc)
		}
		qIdle.markSkipped(got, base)
	}
	if !qIdle.shouldHousekeep(base, interval, []string{"x", "y"}) {
		t.Fatalf("all-idle round 1 should trigger housekeep")
	}
	if qIdle.shouldHousekeep(base.Add(29*time.Minute), interval, []string{"x", "y"}) {
		t.Fatalf("housekeep triggered before interval")
	}
	if !qIdle.shouldHousekeep(base.Add(30*time.Minute), interval, []string{"x", "y"}) {
		t.Fatalf("all-idle round 2 should trigger housekeep at interval")
	}
}
