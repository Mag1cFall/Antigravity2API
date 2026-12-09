package proxypool

import (
	"cmp"
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"
)

// Direct 是账户代理中表示直连的值
const Direct = "direct"

// checkTimeout 是检测单个代理的最长时间
const checkTimeout = 20 * time.Second

// Pool 是未设置账户代理的账户共用的代理池：每个账户绑定一个代理，代理不可用时改绑到可用代理中账户最少的一个，代理列表变化时在可用代理间均衡
type Pool struct {
	mu       sync.Mutex
	proxies  []*proxyState
	bindings map[string]*proxyState
}

// proxyState 是代理池中一个代理的检测结果，区分端口不可达与协议层失败：
// 端口探测只更新 portErr，协议层失败只由协议检测或真实请求成功清除
type proxyState struct {
	url         string
	portErr     string
	protocolErr string
	checked     time.Time
	latency     time.Duration
}

// healthy 返回代理当前是否同时通过端口可达性与协议层状态
func (s *proxyState) healthy() bool {
	return s.portErr == "" && s.protocolErr == ""
}

// errText 返回代理当前的错误说明，协议层失败优先保留
func (s *proxyState) errText() string {
	return cmp.Or(s.protocolErr, s.portErr)
}

// Status 是代理池中一个代理的当前状态与绑定的账户
type Status struct {
	URL       string    `json:"url"`
	Healthy   bool      `json:"healthy"`
	CheckedAt time.Time `json:"checked_at,omitzero"`
	LatencyMS int64     `json:"latency_ms"`
	Error     string    `json:"error,omitempty"`
	Accounts  []string  `json:"accounts"`
}

// New 创建代理池，代理在首次检测前视为可用
func New(urls []string) *Pool {
	pool := &Pool{bindings: make(map[string]*proxyState)}
	pool.SetProxies(urls)
	return pool
}

// SetProxies 替换代理列表，仍在列表中的代理保留检测结果与绑定，已删除代理上的账户改绑到账户最少的可用代理，再以最少的改绑使可用代理绑定的账户数相差不超过一个；返回代理列表是否发生变化
func (p *Pool) SetProxies(urls []string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	prevURLs := make([]string, len(p.proxies))
	previous := make(map[string]*proxyState, len(p.proxies))
	for i, state := range p.proxies {
		prevURLs[i] = state.url
		previous[state.url] = state
	}
	p.proxies = nil
	for _, value := range urls {
		state := previous[value]
		if state == nil {
			state = &proxyState{url: value}
		}
		if !slices.Contains(p.proxies, state) {
			p.proxies = append(p.proxies, state)
		}
	}
	changed := len(p.proxies) != len(prevURLs)
	if !changed {
		for i, state := range p.proxies {
			if state.url != prevURLs[i] {
				changed = true
				break
			}
		}
	}
	orphans := []string{}
	for id, state := range p.bindings {
		if !slices.Contains(p.proxies, state) {
			orphans = append(orphans, id)
		}
	}
	slices.Sort(orphans)
	for _, id := range orphans {
		if len(p.proxies) == 0 {
			delete(p.bindings, id)
			continue
		}
		p.bindings[id] = p.leastBound(id)
	}
	p.rebalance()
	return changed
}

// rebalance 每次把账户最多的可用代理上 ID 最大的账户改绑到账户最少的可用代理，直到两者相差不超过一个
func (p *Pool) rebalance() {
	anyHealthy := p.anyHealthy()
	accounts := make(map[*proxyState][]string, len(p.proxies))
	for _, state := range p.proxies {
		if !anyHealthy || state.healthy() {
			accounts[state] = []string{}
		}
	}
	for id, state := range p.bindings {
		if ids, ok := accounts[state]; ok {
			accounts[state] = append(ids, id)
		}
	}
	for {
		var most, least *proxyState
		for _, state := range p.proxies {
			ids, ok := accounts[state]
			if !ok {
				continue
			}
			if most == nil || len(ids) > len(accounts[most]) {
				most = state
			}
			if least == nil || len(ids) < len(accounts[least]) {
				least = state
			}
		}
		if most == nil || len(accounts[most])-len(accounts[least]) <= 1 {
			return
		}
		ids := accounts[most]
		slices.Sort(ids)
		id := ids[len(ids)-1]
		accounts[most], accounts[least] = ids[:len(ids)-1], append(accounts[least], id)
		p.bindings[id] = least
	}
}

// Assign 返回账户使用的代理：已绑定的代理可用时沿用，否则绑定可用代理中账户最少的一个；全部不可用时保持原绑定，代理池为空时返回空串
func (p *Pool) Assign(accountID string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.proxies) == 0 {
		delete(p.bindings, accountID)
		return ""
	}
	if current := p.bindings[accountID]; current != nil && (current.healthy() || !p.anyHealthy()) {
		return current.url
	}
	best := p.leastBound(accountID)
	p.bindings[accountID] = best
	return best.url
}

// anyHealthy 报告是否有可用代理
func (p *Pool) anyHealthy() bool {
	for _, state := range p.proxies {
		if state.healthy() {
			return true
		}
	}
	return false
}

// leastBound 返回除 accountID 外绑定账户最少的代理，有可用代理时只在可用代理中选，同数时取列表中靠前的一个
func (p *Pool) leastBound(accountID string) *proxyState {
	counts := make(map[*proxyState]int, len(p.proxies))
	for id, state := range p.bindings {
		if id != accountID {
			counts[state]++
		}
	}
	anyHealthy := p.anyHealthy()
	var best *proxyState
	for _, state := range p.proxies {
		if anyHealthy && !state.healthy() {
			continue
		}
		if best == nil || counts[state] < counts[best] {
			best = state
		}
	}
	return best
}

// Release 解除账户与代理的绑定
func (p *Pool) Release(accountID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.bindings, accountID)
}

// portUnreachable 判断错误是否属于代理端口不可达（TCP 拨号或域名解析失败），其余认证、隧道或握手失败属于协议层失败
func portUnreachable(err error) bool {
	for {
		var op *net.OpError
		if !errors.As(err, &op) {
			return false
		}
		if op.Op == "dial" {
			return true
		}
		err = op.Err
	}
}

// Report 记录一次真实上游请求经指定代理的传输层结果：成功清除全部失败，端口不可达记入端口状态，其余认证或隧道错误记入协议层状态
func (p *Pool) Report(rawURL string, latency time.Duration, err error) {
	if rawURL == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, state := range p.proxies {
		if state.url != rawURL {
			continue
		}
		state.checked = time.Now()
		switch {
		case err == nil:
			state.portErr, state.protocolErr, state.latency = "", "", latency
		case portUnreachable(err):
			state.portErr, state.latency = err.Error(), 0
		default:
			state.portErr, state.protocolErr, state.latency = "", err.Error(), 0
		}
		return
	}
}

// Check 并行检测全部代理：有协议层失败的代理以协议探测 verify 检测，成功时清除全部失败；其余代理以端口探测 probe 只更新端口不可达状态
func (p *Pool) Check(ctx context.Context, probe, verify func(context.Context, string) (time.Duration, error)) {
	p.check(ctx, probe, verify, false)
}

// Verify 以协议探测 verify 并行检测全部代理，探测成功时清除包括协议层在内的全部失败
func (p *Pool) Verify(ctx context.Context, verify func(context.Context, string) (time.Duration, error)) {
	p.check(ctx, verify, verify, true)
}

// Stale 报告是否有不可用代理距上次检测已过 after
func (p *Pool) Stale(after time.Duration) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, state := range p.proxies {
		if !state.healthy() && time.Since(state.checked) >= after {
			return true
		}
	}
	return false
}

// check 并行检测全部代理：all 为真或代理有协议层失败时以 verify 检测并更新协议层状态，其余以 probe 只更新端口不可达状态
func (p *Pool) check(ctx context.Context, probe, verify func(context.Context, string) (time.Duration, error), all bool) {
	p.mu.Lock()
	targets := slices.Clone(p.proxies)
	protocols := make([]bool, len(targets))
	for index, state := range targets {
		protocols[index] = all || state.protocolErr != ""
	}
	p.mu.Unlock()
	type result struct {
		latency time.Duration
		err     error
	}
	results := make([]result, len(targets))
	var wait sync.WaitGroup
	for index, state := range targets {
		wait.Go(func() {
			checkContext, cancel := context.WithTimeout(ctx, checkTimeout)
			defer cancel()
			run := probe
			if protocols[index] {
				run = verify
			}
			latency, err := run(checkContext, state.url)
			results[index] = result{latency, err}
		})
	}
	wait.Wait()

	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	for index, state := range targets {
		state.checked = now
		err := results[index].err
		switch {
		case err == nil:
			state.portErr = ""
			if protocols[index] {
				state.protocolErr = ""
			}
			if state.healthy() {
				state.latency = results[index].latency
			}
		case protocols[index] && !portUnreachable(err):
			state.portErr, state.protocolErr, state.latency = "", err.Error(), 0
		default:
			state.portErr, state.latency = err.Error(), 0
		}
	}
}

// Status 返回代理池中每个代理的状态，代理 URL 隐去密码
func (p *Pool) Status() []Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	accounts := make(map[*proxyState][]string, len(p.proxies))
	for id, state := range p.bindings {
		accounts[state] = append(accounts[state], id)
	}
	result := make([]Status, 0, len(p.proxies))
	for _, state := range p.proxies {
		ids := append([]string{}, accounts[state]...)
		slices.Sort(ids)
		result = append(result, Status{
			URL: Redact(state.url), Healthy: state.healthy(), CheckedAt: state.checked,
			LatencyMS: state.latency.Milliseconds(), Error: state.errText(), Accounts: ids,
		})
	}
	return result
}

// Redact 返回隐去密码的代理 URL
func Redact(value string) string {
	parsed, err := url.Parse(value)
	if err != nil || parsed.User == nil {
		return value
	}
	return parsed.Redacted()
}

// Fixed 返回固定代理值的选择函数：direct 直连，其余按代理 URL
func Fixed(value string) func(*http.Request) (*url.URL, error) {
	if value == Direct {
		return func(*http.Request) (*url.URL, error) { return nil, nil }
	}
	proxy, err := url.Parse(value)
	return func(*http.Request) (*url.URL, error) { return proxy, err }
}
