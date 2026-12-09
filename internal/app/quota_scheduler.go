package app

import "time"

// quotaPollCap 是定时额度刷新检查配置变更的最长休眠间隔，确保运行期调小或关闭 QUOTA_REFRESH_INTERVAL 在 1 分钟内生效
const quotaPollCap = time.Minute

// quotaScheduler 在一个 QUOTA_REFRESH_INTERVAL 周期内将全部账户的定时额度刷新均匀错峰，每次只调度最久未刷新的 1 个账户
type quotaScheduler struct {
	lastRun       map[string]time.Time
	lastTick      time.Time
	lastHousekeep time.Time
}

func newQuotaScheduler() *quotaScheduler {
	return &quotaScheduler{lastRun: make(map[string]time.Time)}
}

// next 返回当前时刻应刷新的唯一账户 ID；若尚未到下次调度时刻，返回空 ID 与建议休眠时长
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

	// 挑选最久未刷新的账户（从未刷新过的零值最优先，并列时按账户列表顺序）
	chosen := ""
	var oldest time.Time
	for _, id := range accounts {
		t := q.lastRun[id]
		if chosen == "" || t.Before(oldest) {
			chosen = id
			oldest = t
		}
	}
	if chosen == "" {
		return "", quotaPollCap
	}
	if !oldest.IsZero() {
		if remain := interval - now.Sub(oldest); remain > 0 {
			return "", min(remain, quotaPollCap)
		}
	}
	return chosen, 0
}

// markRefreshed 记录该账户已完成本次定时额度刷新
func (q *quotaScheduler) markRefreshed(id string, now time.Time) {
	q.lastRun[id] = now
	q.lastTick = now
}

// shouldHousekeep 判断是否应执行每周期一次的异常账户重试与周额度唤醒
func (q *quotaScheduler) shouldHousekeep(now time.Time, interval time.Duration, accounts []string) bool {
	if interval <= 0 || len(accounts) == 0 {
		return false
	}
	if q.lastHousekeep.IsZero() {
		// 首轮等全部账户至少刷新过一次后再执行，避免在启动 1 分钟时与首轮刷新叠加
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
