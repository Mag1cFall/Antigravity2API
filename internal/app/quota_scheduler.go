package app

import "time"

// quotaPollCap 为定时额度刷新等待配置变更的最长休眠时长，使运行期调小或关闭 QUOTA_REFRESH_INTERVAL 在 1 分钟内生效
const quotaPollCap = time.Minute

// quotaScheduler 在一个 QUOTA_REFRESH_INTERVAL 周期内按账户数均匀错峰调度定时额度刷新，每次返回最久未刷新的 1 个账户
type quotaScheduler struct {
	lastRun       map[string]time.Time
	lastTick      time.Time
	lastHousekeep time.Time
}

// newQuotaScheduler 创建空的定时额度错峰调度器
func newQuotaScheduler() *quotaScheduler {
	return &quotaScheduler{lastRun: make(map[string]time.Time)}
}

// next 返回当前时刻应刷新的唯一账户 ID；尚未到达下次调度时刻时返回空 ID 与建议休眠时长
func (q *quotaScheduler) next(now time.Time, interval time.Duration, accounts []string) (string, time.Duration) {
	if interval <= 0 || len(accounts) == 0 {
		return "", quotaPollCap
	}
	present := make(map[string]struct{}, len(accounts))
	for _, id := range accounts {
		present[id] = struct{}{}
	}
	for id := range q.lastRun {
		if _, ok := present[id]; !ok {
			delete(q.lastRun, id)
		}
	}

	step := interval / time.Duration(len(accounts))
	if step < time.Second {
		step = time.Second
	}
	if !q.lastTick.IsZero() {
		if remain := step - now.Sub(q.lastTick); remain > 0 {
			return "", min(remain, quotaPollCap)
		}
	}

	chosen := ""
	var oldest time.Time
	for _, id := range accounts {
		t := q.lastRun[id]
		if chosen == "" || t.Before(oldest) {
			chosen = id
			oldest = t
		}
	}
	if !oldest.IsZero() {
		if remain := interval - now.Sub(oldest); remain > 0 {
			return "", min(remain, quotaPollCap)
		}
	}
	return chosen, 0
}

// markRefreshed 记录该账户已发出本次定时额度读取，并推进全局步长计时
func (q *quotaScheduler) markRefreshed(id string, now time.Time) {
	q.lastRun[id] = now
	q.lastTick = now
}

// markSkipped 记录该账户本轮无需外联读取，推进该账户周期计时而不占用全局步长
func (q *quotaScheduler) markSkipped(id string, now time.Time) {
	q.lastRun[id] = now
}

// shouldHousekeep 判断是否应执行每周期一次的异常账户重试与周额度唤醒
func (q *quotaScheduler) shouldHousekeep(now time.Time, interval time.Duration, accounts []string) bool {
	if interval <= 0 || len(accounts) == 0 {
		return false
	}
	if q.lastHousekeep.IsZero() {
		for _, id := range accounts {
			if q.lastRun[id].IsZero() {
				return false
			}
		}
		q.lastHousekeep = now
		return true
	}
	if now.Sub(q.lastHousekeep) >= interval {
		q.lastHousekeep = now
		return true
	}
	return false
}
