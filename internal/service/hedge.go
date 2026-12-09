package service

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/Mag1cFall/Antigravity2API/internal/antigravity"
	"github.com/Mag1cFall/Antigravity2API/internal/balancer"
	"github.com/Mag1cFall/Antigravity2API/internal/config"
	"github.com/Mag1cFall/Antigravity2API/internal/prompt"
	"github.com/Mag1cFall/Antigravity2API/internal/requestdb"
)

const (
	// firstEventSampleLimit 是每个模型保留的近期原请求首字样本数
	firstEventSampleLimit = 200
	// firstEventSampleAge 是首字样本参与统计的最长时间
	firstEventSampleAge = 24 * time.Hour
	// firstEventMinSamples 是 auto 阈值需要的最少样本数，不足时不发起备用请求
	firstEventMinSamples = 20
	// hedgeLimit 是同时进行的备用请求数上限
	hedgeLimit = 4
	// hedgeRecheck 是没有空闲账户或备用请求已达上限时再次尝试发起的间隔
	hedgeRecheck = time.Second
)

// firstEventSample 是一次原请求从发出到首个上游事件或被备用请求取代的时长与上游请求正文字节数
type firstEventSample struct {
	at    time.Time
	wait  time.Duration
	bytes int
}

// firstEventStats 按目录模型 ID 保存近期原请求的首字等待，备用请求不计入
type firstEventStats struct {
	mu      sync.Mutex
	samples map[string][]firstEventSample
}

// observe 记录一个原请求样本，每个模型只保留最近 firstEventSampleLimit 个
func (stats *firstEventStats) observe(model string, at time.Time, wait time.Duration, bytes int) {
	stats.mu.Lock()
	defer stats.mu.Unlock()
	samples := append(stats.samples[model], firstEventSample{at: at, wait: wait, bytes: bytes})
	stats.samples[model] = samples[max(0, len(samples)-firstEventSampleLimit):]
}

// nearestRank 按最近秩法返回模型 firstEventSampleAge 内样本的 95 百分位与样本数，没有样本时为零值
func nearestRank[T cmp.Ordered](stats *firstEventStats, model string, now time.Time, pick func(firstEventSample) T) (T, int) {
	stats.mu.Lock()
	var values []T
	for _, sample := range stats.samples[model] {
		if now.Sub(sample.at) <= firstEventSampleAge {
			values = append(values, pick(sample))
		}
	}
	stats.mu.Unlock()
	if len(values) == 0 {
		var zero T
		return zero, 0
	}
	slices.Sort(values)
	return values[(len(values)*95+99)/100-1], len(values)
}

// p95 返回模型 firstEventSampleAge 内首字等待样本的 p95 与样本数
func (stats *firstEventStats) p95(model string, now time.Time) (time.Duration, int) {
	return nearestRank(stats, model, now, func(sample firstEventSample) time.Duration { return sample.wait })
}

// size 返回模型 firstEventSampleAge 内样本上游请求正文字节数的 p95
func (stats *firstEventStats) size(model string, now time.Time) int {
	limit, _ := nearestRank(stats, model, now, func(sample firstEventSample) int { return sample.bytes })
	return limit
}

// seed 按时间顺序从请求账本记录补入原请求样本：被备用请求取代的原请求取其已等时长与正文字节数，其余有首字的记录取首字耗时减排队与最后一次尝试的正文字节数（没有尝试时为 0）
func (stats *firstEventStats) seed(rows []requestdb.Row) {
	slices.SortFunc(rows, func(a, b requestdb.Row) int { return a.Time.Compare(b.Time) })
	for _, row := range rows {
		superseded := slices.IndexFunc(row.Attempts, func(attempt requestdb.Attempt) bool { return attempt.Superseded && !attempt.Hedge })
		switch {
		case superseded >= 0:
			stats.observe(row.UpstreamModel, row.Time, time.Duration(row.Attempts[superseded].DurationMS)*time.Millisecond, row.Attempts[superseded].RequestBytes)
		case row.FirstEventMS > 0 && row.UpstreamModel != "":
			bytes := 0
			if len(row.Attempts) > 0 {
				bytes = row.Attempts[len(row.Attempts)-1].RequestBytes
			}
			stats.observe(row.UpstreamModel, row.Time, time.Duration(row.FirstEventMS-row.QueueMS)*time.Millisecond, bytes)
		}
	}
}

// seedFirstEvents 从请求账本读取 firstEventSampleAge 内的全部记录补入首字样本，并按各账户最近一次请求的时刻恢复 round-robin 的轮换顺序
func (s *Service) seedFirstEvents() error {
	now := time.Now()
	rows, _, err := s.ledger.Records(context.Background(), requestdb.RecordQuery{From: now.Add(-firstEventSampleAge), To: now, Limit: 1 << 20})
	if err != nil {
		return err
	}
	s.firstEvents.seed(rows)
	last := make(map[string]time.Time)
	for _, row := range rows {
		if row.Account != "" && row.Time.After(last[row.Account]) {
			last[row.Account] = row.Time
		}
	}
	s.pool.SeedRotation(last)
	return nil
}

// FirstEventLatency 是一个目录模型近期原请求首字等待的 p95 与样本数
type FirstEventLatency struct {
	Model   string `json:"model"`
	Samples int    `json:"samples"`
	P95MS   int64  `json:"p95_ms"`
}

// FirstEventLatencies 返回各目录模型 firstEventSampleAge 内原请求首字等待的 p95 与样本数，按模型 ID 排序，没有近期样本的模型不列出
func (s *Service) FirstEventLatencies() []FirstEventLatency {
	s.firstEvents.mu.Lock()
	models := slices.Sorted(maps.Keys(s.firstEvents.samples))
	s.firstEvents.mu.Unlock()
	now := time.Now()
	latencies := []FirstEventLatency{}
	for _, model := range models {
		if p95, samples := s.firstEvents.p95(model, now); samples > 0 {
			latencies = append(latencies, FirstEventLatency{Model: model, Samples: samples, P95MS: p95.Milliseconds()})
		}
	}
	return latencies
}

// hedgeDelay 返回上游正文为 bytes 字节的原请求发起备用请求前的首字等待阈值
// 后台响应、关闭或未命中配置、样本不足或正文超限时返回 false，规则见 docs/development.md“失败与换号”
func (s *Service) hedgeDelay(cfg *config.Config, request antigravity.GenerateRequest, model antigravity.CatalogModel, bytes int) (time.Duration, bool) {
	if request.Background || !listed(cfg.FirstEventHedgeModels, model) {
		return 0, false
	}
	auto, after, _ := config.ParseFirstEventHedge(cfg.FirstEventHedge)
	if !auto {
		return after, after > 0
	}
	now := time.Now()
	p95, samples := s.firstEvents.p95(model.ID, now)
	return p95, samples >= firstEventMinSamples && bytes <= s.firstEvents.size(model.ID, now)
}

// hedgeLease 不等待槽位，立即为备用请求取得租约：只用请求可用、尚未尝试且没有进行中请求的其他账户，没有时返回 nil；官方客户端不会在同一账户上并发同一会话的生成
func (s *Service) hedgeLease(request antigravity.GenerateRequest, tried map[string]bool, model antigravity.CatalogModel) *balancer.Lease {
	now, cancel := context.WithCancel(context.Background())
	cancel()
	s.mu.Lock()
	ids := slices.Collect(maps.Keys(s.accounts))
	s.mu.Unlock()
	idle := make(map[string]bool, len(ids))
	for _, id := range ids {
		if state, ok := s.pool.Status(id); ok && state.Active == 0 {
			idle[id] = true
		}
	}
	excluded := skip(request, tried, s.store.Enabled)
	lowerTier := s.lowerTier(model)
	if lease, err := s.pool.Acquire(now, model.ID, "", func(id string) bool { return excluded(id) || !idle[id] }, lowerTier); err == nil {
		return lease
	}
	return nil
}

// hedgePlan 是原请求可以发起的备用请求：等待首字的阈值与发起备用请求的函数，没有空闲账户时 start 返回 nil
type hedgePlan struct {
	delay time.Duration
	start func() *upstreamStream
}

// await 等待原请求的首个上游事件，达到阈值时发起备用请求并返回胜出的一方
// 另一方仍在等待时挂为 standby，计数由 relay 在处理 standby 后减去；规则见 docs/development.md“失败与换号”
func (s *Service) await(ctx context.Context, primary *upstreamStream, plan *hedgePlan, failed func(*upstreamStream)) *upstreamStream {
	model := primary.lease.Model.ID
	var check <-chan time.Time
	if plan != nil {
		timer := time.NewTimer(plan.delay - time.Since(primary.begun))
		defer timer.Stop()
		check = timer.C
	}
	var hedge *upstreamStream
	paired := false
	defer func() {
		if hedge != nil && !paired {
			s.hedges.Add(-1)
		}
	}()
	primaryDone := primary.done
	var hedgeDone chan struct{}
	// reject 取消首个上游事件为错误的一方，排空事件后以该错误交给失败处理，账户按原因处理（如账户受限时停用）
	reject := func(stream *upstreamStream) {
		stream.cancel()
		if stream.events != nil {
			for range stream.events {
			}
		}
		stream.err = stream.first.Err
		failed(stream)
	}
	for {
		select {
		case <-primaryDone:
			primaryDone, check = nil, nil
			if primary.err != nil && hedgeDone != nil {
				failed(primary)
				continue
			}
			if primary.first.Kind == antigravity.EventError && hedgeDone != nil {
				reject(primary)
				continue
			}
			if primary.err == nil && primary.first.Kind != antigravity.EventError {
				s.firstEvents.observe(model, primary.firstAt, primary.firstAt.Sub(primary.begun), primary.bytes)
			}
			if primary.err == nil && hedgeDone != nil {
				primary.standby, paired = hedge, true
				slog.InfoContext(ctx, fmt.Sprintf("原请求胜出，备用请求留作后备 | 备用账户=%s | 模型=%s", hedge.lease.ID, model), "source", primary.lease.ID)
			}
			return primary
		case <-hedgeDone:
			hedgeDone = nil
			if hedge.err != nil && primaryDone != nil {
				failed(hedge)
				continue
			}
			if hedge.first.Kind == antigravity.EventError && primaryDone != nil {
				reject(hedge)
				continue
			}
			hedge.applyTrace(requestdb.TraceFrom(ctx))
			if hedge.err != nil {
				return hedge
			}
			waited := time.Since(primary.begun)
			if primaryDone != nil {
				s.firstEvents.observe(model, time.Now(), waited, primary.bytes)
				hedge.standby, paired = primary, true
			}
			slog.InfoContext(ctx, fmt.Sprintf("备用请求胜出 | 原请求已等待=%s | 模型=%s", waited.Round(time.Millisecond), model), "source", hedge.lease.ID)
			return hedge
		case <-check:
			check = nil
			if s.hedges.Add(1) > hedgeLimit {
				s.hedges.Add(-1)
				check = time.After(hedgeRecheck)
				continue
			}
			if hedge = plan.start(); hedge == nil {
				s.hedges.Add(-1)
				check = time.After(hedgeRecheck)
				continue
			}
			hedgeDone = hedge.done
			slog.WarnContext(ctx, fmt.Sprintf("备用请求发起 | 原请求账户=%s | 原请求已等待=%s | 阈值=%s | 模型=%s",
				primary.lease.ID, time.Since(primary.begun).Round(time.Millisecond), plan.delay.Round(time.Millisecond), model), "source", hedge.lease.ID)
		}
	}
}

// takeover 等待后备一方的首个上游事件，首个事件正常时返回真；流开始前失败或首个事件为错误时把它记入账本、按失败原因处理账户并归还槽位
func (s *Service) takeover(ctx context.Context, standby *upstreamStream, tier prompt.Tier) bool {
	<-standby.done
	if standby.err == nil && standby.first.Kind != antigravity.EventError {
		return true
	}
	if standby.events != nil {
		for range standby.events {
		}
	}
	err := cmp.Or(standby.err, standby.first.Err)
	requestdb.TraceFrom(ctx).AddAttempt(standby.record(err, antigravity.Event{}))
	s.fail(ctx, standby.current, standby.lease.Model, err, tier)
	standby.lease.Release()
	return false
}

// supersede 取消落败的一方，排空它的事件后记为被取代的尝试并归还槽位
func supersede(ctx context.Context, loser *upstreamStream, reason string) {
	loser.cancel()
	<-loser.done
	if loser.events != nil {
		for range loser.events {
		}
	}
	record := loser.record(loser.err, antigravity.Event{})
	record.Error, record.Superseded = reason, true
	requestdb.TraceFrom(ctx).AddAttempt(record)
	loser.lease.Release()
}
