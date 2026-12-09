package antigravity

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"maps"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	// clearcutPeriod 为 language_server 上报 clearcut 队列的最小间隔，从上一次上报结束开始计时
	clearcutPeriod = 5 * time.Second
	// clearcutOffset 为 clearcut 上报循环相对虚拟进程启动的最小偏移，另加 0–200 ms
	clearcutOffset = 130 * time.Millisecond
	// clearcutBatch 为一次 clearcut 上报最多带的事件数
	clearcutBatch = 200
	// clearcutBacklog 为 clearcut 上报队列保留的事件数上限
	clearcutBacklog = 5 * clearcutBatch
	// clearcutGzipMinBytes 为 Clearcut 上报启用 gzip 压缩的字节下限，同官方 2.38/2.39 enable-clearcut-upload-gzip
	clearcutGzipMinBytes = 1024
	// clearcutAuthRetries 为 Clearcut 上报遇 401 时最多保留重试的次数，超出后丢弃该批
	clearcutAuthRetries = 3
	// sidebarRefresh 为界面加载后再次统计侧栏会话数的间隔
	sidebarRefresh = time.Minute
	// statusRefresh 为界面刷新账户设置的间隔，也是账户设置的有效期
	statusRefresh = 5 * time.Minute
	// profileRefresh 为 userinfo 的有效期
	profileRefresh = 10 * time.Minute
	// searchIndexPages 为会话搜索索引数据库的最少页数
	searchIndexPages = 12
)

// HubState 是虚拟 Hub 保存在本地的状态，Conversations 为该账户经服务开始过的会话数，Model 为模型选择器中最后选定的模型枚举，Marketplaces 为按目录名保存的插件市场目录
type HubState struct {
	Conversations int                         `json:"conversations"`
	Model         string                      `json:"model,omitempty"`
	Marketplaces  map[string]MarketplaceCache `json:"marketplaces,omitempty"`
}

// hub 保存虚拟 Hub 的运行状态、clearcut 上报队列、会话进度与插件市场读取状态
// 全部字段由所属 Client.mu 保护，本地状态见 docs/protocol.md“虚拟进程”
type hub struct {
	state         HubState
	save          func(HubState) error
	launched      time.Time
	browser       string
	cold          bool
	flagged       time.Time
	duration      int
	booted        time.Time
	profiled      time.Time
	refreshed     time.Time
	refreshing    bool
	loaded        bool
	sessions      map[string]*sessionTrack
	queue         [][]byte
	reading       chan struct{}
	catalog       chan struct{}
	touched       time.Time
	wake          chan struct{}
	market        []marketplaceEvent
	plugins       bool
	remote        bool
	remoteStopped map[string]bool
	authRetries   int
}

// eventShape 控制 clearcut 事件扩展的公共参数、实验开关、界面字段与环境字段
// 各形态定义见 docs/protocol.md“伴随请求”的 clearcut 上报说明
type eventShape struct {
	blank, flags, empty, ui, env, compared bool
}

// SetHub 设置虚拟 Hub 的本地状态与保存函数
func (c *Client) SetHub(state HubState, save func(HubState) error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hub.state, c.hub.save = state, save
}

// launch 记下虚拟进程启动：started 为 language_server 的启动时刻，界面会话标识随机生成，第一次生成前重新读取插件市场目录，重新等待第一次目录读取，新会话列出远程插件
func (c *Client) launch(started time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hub.launched, c.hub.browser, c.hub.reading, c.hub.catalog, c.hub.plugins = started, uuid.NewString(), nil, make(chan struct{}), true
	c.hub.remoteStopped = nil
	c.hub.wake = make(chan struct{}, 1)
}

// conversations 返回虚拟 Hub 的会话数
func (c *Client) conversations() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hub.state.Conversations
}

// countConversation 记下虚拟 Hub 新增一个会话并保存
func (c *Client) countConversation() {
	c.mu.Lock()
	c.hub.state.Conversations++
	state, save := c.hub.state, c.hub.save
	c.mu.Unlock()
	if err := save(state); err != nil {
		slog.Warn("保存虚拟 Hub 状态失败 | 错误="+err.Error(), "source", c.account)
	}
}

// log 把一个 clearcut 事件按事件时刻插入上报队列，时刻相同的排在已有事件之后；队列已有 clearcutBacklog 个事件时丢弃该事件
func (c *Client) log(event []byte) {
	at := eventMillis(event)
	c.mu.Lock()
	if len(c.hub.queue) < clearcutBacklog {
		index := len(c.hub.queue)
		for index > 0 && eventMillis(c.hub.queue[index-1]) > at {
			index--
		}
		c.hub.queue = slices.Insert(c.hub.queue, index, event)
	}
	c.mu.Unlock()
}

// eventMillis 返回 clearcut 事件开头第 1 字段的事件时刻毫秒数
func eventMillis(event []byte) uint64 {
	at, _ := binary.Uvarint(event[1:])
	return at
}

// clearcutNextWait 解析 Clearcut LogResponse 字段 1（next_request_wait_millis），返回不少于 clearcutPeriod 的下一次上报间隔
func clearcutNextWait(body []byte) time.Duration {
	var wait time.Duration
	_ = walkWire(body, func(field int, _ []byte, number uint64) error {
		if field == 1 && number > 0 {
			wait = time.Duration(number) * time.Millisecond
		}
		return nil
	})
	return max(clearcutPeriod, wait)
}

// flushClearcut 把队列前部最多 clearcutBatch 个事件合成一个 LogRequest 经 HTTP/2 上报；满 1024 字节时 gzip 压缩，读回 next_request_wait_millis，401 最多重试 3 次，连接失败或 408/429/5xx 留队重发
func (c *Client) flushClearcut(ctx context.Context) time.Duration {
	c.mu.Lock()
	events := slices.Clone(c.hub.queue[:min(len(c.hub.queue), clearcutBatch)])
	c.mu.Unlock()
	if len(events) == 0 {
		return clearcutPeriod
	}
	body := clearcutRequest(events, time.Now())
	compressed := false
	if len(body) >= clearcutGzipMinBytes {
		if gz, err := gzipBytes(body); err == nil {
			body, compressed = gz, true
		}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointClearcut, bytes.NewReader(body))
	if err != nil {
		return clearcutPeriod
	}
	request.Header.Set("Content-Type", "application/octet-stream")
	if compressed {
		request.Header.Set("Content-Encoding", "gzip")
	}
	started := time.Now()
	request = c.traced(request)
	response, err := c.auth.Do(request)
	if err != nil {
		c.logRequest(request, 0, started, err)
		return clearcutPeriod
	}
	respBody, readErr := io.ReadAll(response.Body)
	response.Body.Close()
	c.logRequest(request, response.StatusCode, started, readErr)
	status := response.StatusCode
	if readErr != nil || status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= http.StatusInternalServerError {
		return clearcutPeriod
	}
	if status == http.StatusUnauthorized {
		c.mu.Lock()
		c.hub.authRetries++
		retry := c.hub.authRetries <= clearcutAuthRetries
		if !retry {
			c.hub.authRetries = 0
		}
		c.mu.Unlock()
		if retry {
			return clearcutPeriod
		}
	}
	sent := make(map[*byte]bool, len(events))
	for _, event := range events {
		sent[&event[0]] = true
	}
	c.mu.Lock()
	if status/100 == 2 {
		c.hub.authRetries = 0
	}
	c.hub.queue = slices.DeleteFunc(c.hub.queue, func(event []byte) bool { return sent[&event[0]] })
	c.mu.Unlock()
	if status/100 == 2 {
		return clearcutNextWait(respBody)
	}
	return clearcutPeriod
}

// Clearcut 在虚拟进程启动 5.13–5.33 s 后首次上报队列中的事件，此后按服务端 next_request_wait_millis（不低于 5 s）等待再上报，ctx 结束时返回
func (m *Companion) Clearcut(ctx context.Context) {
	wait := time.Until(m.started.Add(clearcutOffset + rand.N(200*time.Millisecond) + clearcutPeriod))
	for {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return
		}
		wait = m.client.flushClearcut(ctx)
	}
}

// between 返回 [low, high] 内均匀分布的整数
func between(low, high int) int {
	return low + rand.N(high-low+1)
}

// hubParams 返回 Hub 事件的公共参数，blank 为真时全部留空
func hubParams(device Device, blank bool, params map[string]any) map[string]any {
	out := map[string]any{"machineId": "", "subclientType": "hub", "environmentType": "", "ideVersion": ClientVersion(), "ideName": "antigravity", "os": device.OS}
	if blank {
		out = map[string]any{"machineId": "", "subclientType": "", "environmentType": "", "ideVersion": "", "ideName": "", "os": ""}
	}
	maps.Copy(out, params)
	return out
}

// hubEnvironment 返回界面事件载荷第 4 字段的客户端环境，GCP 服务条款账户的 user_cohort 为 enterprise
func hubEnvironment(device Device, enterprise bool) []byte {
	env := appendBytes(nil, 1, []byte("electron"))
	env = appendBytes(env, 3, []byte(device.ViewportCohort()))
	cohort := "external"
	if enterprise {
		cohort = "enterprise"
	}
	env = appendBytes(env, 4, []byte(cohort))
	env = appendBytes(env, 5, []byte(strings.ToLower(device.OS)))
	return appendBytes(env, 7, []byte("unknown"))
}

// hubEvent 把一个此刻的 Hub 事件放入上报队列并返回其时刻
func (c *Client) hubEvent(name string, shape eventShape, params map[string]any) time.Time {
	return c.hubEventAt(time.Now(), name, shape, params)
}

// hubEventAt 把一个时刻为 at 的 Hub 事件放入上报队列并返回其时刻，界面事件的 client_event_time_ms 比 language_server 收到时早 1–4 ms
func (c *Client) hubEventAt(at time.Time, name string, shape eventShape, params map[string]any) time.Time {
	c.mu.Lock()
	state, browser := c.state, c.hub.browser
	if shape.flags && (c.hub.flagged.IsZero() || at.Before(c.hub.flagged)) {
		c.hub.flagged = at
	}
	c.mu.Unlock()
	params = hubParams(c.device, shape.blank, params)
	if shape.ui {
		params["browserSessionId"] = browser
		params["client_event_time_ms"] = int(at.UnixMilli()) - between(1, 4)
	}
	c.log(state.clearcutEvent(at, c.device, name, params, shape))
	return at
}

// installation 给参数加上 Hub 安装标识；未安装独立 IDE 时 antigravity_ide_installation_id 为空
func (c *Client) installation(params map[string]any) map[string]any {
	params["installation_id"] = c.device.InstallationID
	params["antigravity_ide_installation_id"] = ""
	return params
}

// sinceLaunch 返回 language_server 启动至今的毫秒数
func (c *Client) sinceLaunch() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return int(time.Since(c.hub.launched).Milliseconds())
}

// startupRegions 为 LS_BINARY_STARTUP 中耗时为 0 的启动阶段
var startupRegions = []string{
	"LoadVoiceContextFiles", "RunMigrations", "SetUpCompletionProvider", "SetUpConversationAnnotationsManager", "SetUpCustomizationOptions", "SetUpExtraFragmentEnv",
	"SetUpImplicitTrajectoryManager", "SetUpImplicitTrajectorySaver", "SetUpInstallationId", "SetUpInstanceCheckin", "SetUpLspOrFileWatcher", "SetUpMetadataProvider",
	"SetUpTelemetryErrorReporter", "SetUpWorkspaceManager",
}

// hubStartup 在冷启动首次 fetchUserInfo 后同一时刻记录存储加载、摘要核对、启动耗时与锁等待事件
// 返回记录时刻，事件顺序与时间区间见 docs/protocol.md“伴随请求”的 clearcut 事件表
func (c *Client) hubStartup() time.Time {
	conversations := c.conversations()
	c.mu.Lock()
	launched := c.hub.launched
	c.mu.Unlock()
	at := time.Now()
	moment := func(offset int) map[string]any {
		return map[string]any{"client_event_time_ms": int(launched.UnixMilli()) + offset}
	}
	with := func(params map[string]any, extra map[string]any) map[string]any {
		maps.Copy(params, extra)
		return params
	}
	startup := c.device.SampleStartup()
	baseline := c.device.EffectiveProfile().BootBaseline
	if baseline <= 0 {
		baseline = 1.0
	}
	loaded := startup.StoreLoadMs
	offsets := []int{loaded, loaded + between(0, 2)}
	offsets = append(offsets, offsets[1]+between(0, 2))
	stores := []map[string]any{{"file_type": "app_state"}, {"file_type": "user_config", "auto_execution_policy": autoExecution[c.device.OS != "windows"].setting}, {}}
	reconcileMs := max(3, int(float64(18+conversations*3)*baseline*(0.85+rand.Float64()*0.30)+0.5))
	reconcile := map[string]any{"duration_ms": reconcileMs, "outcome": "success", "rows": conversations, "trigger": "startup", "pruned": 0}
	if conversations == 0 {
		reconcile = map[string]any{"duration_ms": 0, "outcome": "empty", "rows": 0, "trigger": "empty_on_open", "pruned": 0}
	}
	reconciled, pending := loaded+min(reconcileMs, between(0, max(1, reconcileMs))), true
	for index, store := range stores {
		c.hubEventAt(at, "hub_store_load_succeeded", eventShape{blank: true}, c.installation(with(moment(offsets[index]), store)))
		if pending && (index == len(stores)-1 || reconciled < offsets[index+1]) {
			c.hubEventAt(at, "summary_store_reconcile", eventShape{}, with(moment(reconciled), reconcile))
			pending = false
		}
	}
	duration := startup.DurationMs
	params := map[string]any{}
	for region, spent := range startup.Regions {
		params["region"+region+"Ms"] = spent
	}
	for _, region := range startupRegions {
		params["region"+region+"Ms"] = 0
	}
	params["durationMs"] = duration
	c.hubEventAt(at, "LS_BINARY_STARTUP", eventShape{}, with(moment(duration), params))
	c.hubEventAt(at, "summaries_store_subscribe_called", eventShape{}, moment(startup.SubscribeMs))
	c.mu.Lock()
	c.hub.duration, c.hub.booted = duration, at
	c.mu.Unlock()
	return at
}

// hubMigrations 记录冷启动迁移组与摘要核对、索引预热、存储对照事件
// 开关为空时替换前两个迁移事件，后四项先后按 migrationOrders 随机，见 docs/protocol.md“伴随请求”
func (c *Client) hubMigrations() {
	conversations := c.conversations()
	c.mu.Lock()
	disabled := len(c.state.ccpa.Flags) == 0
	c.mu.Unlock()
	if disabled {
		c.hubEvent("retroactive_migration_skipped_feature_disabled", eventShape{blank: true, flags: true}, nil)
	} else {
		c.hubEvent("retroactive_migration_attempted", eventShape{blank: true, flags: true}, nil)
		c.hubEvent("retroactive_migration_skipped_already_completed", eventShape{blank: true, flags: true}, map[string]any{"status": "RETROACTIVE_MIGRATION_STATUS_COMPLETED_UNNECESSARY"})
	}
	c.hubEvent("projects_migration_skipped_already_completed", eventShape{blank: true, flags: true}, map[string]any{"status": "MIGRATION_STATUS_COMPLETED"})
	events := map[byte]func(){
		's': func() { c.hubEvent("summaries_store_subscribe_called", eventShape{flags: true}, nil) },
		'r': func() {
			c.hubEvent("summaries_reconciled", eventShape{flags: true}, c.installation(map[string]any{
				"checked": conversations, "cached": conversations, "restored": 0, "dropped": 0, "skipped": 0, "cancelled": "false",
				"trajectories_in_cascade_map": 0, "trajectories_in_cascade_map_start": 0, "duration_ms": 0,
			}))
		},
		'j': func() {
			c.hubEvent("summary_store_json_vs_sqlite", eventShape{flags: true}, map[string]any{
				"json_count": conversations, "store_count": conversations, "raw_summary_count": conversations, "raw_summary_bytes": conversations * between(285, 314),
				"count_delta": 0, "missing_in_store": 0, "extra_in_store": 0, "field_mismatch_count": 0, "missing_settled": 0,
				"db_size_bytes": c.device.SummaryDBBytes(conversations), "store_read_error": "false", "store_read_error_reason": "", "raw_summary_missing": 0, "raw_summary_drift": 0,
			})
		},
		'w': func() {
			c.hubEvent("conversation_search_index_warm", eventShape{flags: true}, c.searchIndex(conversations))
		},
	}
	for _, event := range migrationOrders[between(0, len(migrationOrders)-1)] {
		events[byte(event)]()
	}
}

// migrationOrders 为冷启动迁移组后四个事件的先后：s 摘要订阅、r 摘要核对、j 摘要存储对照、w 搜索索引预热，按官方 2.30.0 的 11 次冷启动出现的次数各列一次
var migrationOrders = []string{"swrj", "swrj", "swrj", "swrj", "swrj", "swrj", "swrj", "swrj", "srwj", "srwj", "srjw"}

// searchIndex 返回会话搜索索引预热事件的参数，数据库页数按 4096 字节页随会话数单调增长
func (c *Client) searchIndex(conversations int) map[string]any {
	return map[string]any{"convo_count": conversations, "duration_ms": 0, "extracted_count": 0, "db_size_bytes": c.device.SearchIndexDBBytes(conversations)}
}

// hubLogin 记录登录序列的迁移、摘要订阅、搜索索引预热、sidecar 启动与权限迁移事件（官方 2.34.0 的先后），迁移、摘要订阅与 sidecar 启动的开关字段留空，搜索索引与权限迁移带实验开关
func (c *Client) hubLogin() {
	c.hubEvent("retroactive_migration_attempted", eventShape{blank: true, empty: true}, nil)
	c.hubEvent("retroactive_migration_skipped_already_completed", eventShape{blank: true, empty: true}, map[string]any{"status": "RETROACTIVE_MIGRATION_STATUS_COMPLETED_UNNECESSARY"})
	c.hubEvent("projects_migration_skipped_already_completed", eventShape{blank: true, empty: true}, map[string]any{"status": "MIGRATION_STATUS_COMPLETED"})
	c.hubEvent("summaries_store_subscribe_called", eventShape{empty: true}, nil)
	c.mu.Lock()
	state := c.state
	c.mu.Unlock()
	c.hubEvent("conversation_search_index_warm", eventShape{flags: true}, c.searchIndex(c.conversations()))
	c.log(state.structuredEvent(time.Now(), c.device, eventShape{empty: true}, 25, 26, sidecarPayload("sidecar_execution", "sidecar_id", "sidecar_path", "sidecar_file_path", "command")))
	c.hubEvent("app_migration_permission_grants_v2_completed", eventShape{blank: true, flags: true}, map[string]any{
		"projects_total": 1, "projects_migrated": 0, "projects_failed": 0, "global_failed": "false", "deduped": 0, "dropped_allow": 0, "invalid": 0,
		"rewritten_allow": 0, "rewritten_deny": 0, "rewritten_ask": 0,
	})
}

// hubViewportAndTheme 按当前版本档案记录 2.38+ 视口快照与 2.39+ 主题状态事件，取值来自账户机器档案
func (c *Client) hubViewportAndTheme() {
	ver := ActiveVersion()
	if ver.HasViewportSnapshot {
		c.hubEvent("window_viewport_snapshot", eventShape{flags: true, ui: true, env: true}, c.device.ViewportSnapshotParams())
	}
	if ver.HasThemeActiveState {
		c.hubEvent("theme_active_state", eventShape{flags: true, ui: true, env: true}, c.device.ThemeActiveParams())
	}
}

// hubOnboarded 记录登录引导结束后界面渲染的视口、主题、会话列表加载完成、分组方式、分组会话数与输入区渲染事件
func (c *Client) hubOnboarded() {
	c.hubViewportAndTheme()
	c.hubEvent("sidebar_conversation_list_loaded", eventShape{flags: true, ui: true}, map[string]any{"conversationCount": c.conversations(), "latencyMs": c.sinceLaunch()})
	c.hubEvent("sidebar_group_by_state", eventShape{flags: true, ui: true, env: true}, map[string]any{"groupBy": "project", "mode": "agentManager", "project_4k_mode": "default"})
	c.sidebarGrouped(c.conversations())
	render, mendel := between(22, 26), between(2, 4)
	c.hubEvent("input_area_rendered", eventShape{flags: true, ui: true}, map[string]any{
		"iframeLocalTtirMs": c.sinceLaunch(), "bootRunMainMs": -between(30, 40), "bootMendelReadyMs": mendel, "bootAppVariantMs": mendel + 2, "bootUserInfoMs": mendel + 2,
		"bootExtensibilityMs": render - 5, "bootRenderMs": render, "bootAuthResolvedMs": render + between(140, 152),
	})
}

// coldStarted 返回虚拟进程是否以冷启动序列初始化
func (c *Client) coldStarted() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hub.cold
}

// loadOrders 为冷启动界面加载前四个事件的先后（a、b、c 按 5:1:3 分布，对应 9 次正常冷启动）
// 三种顺序与后续事件见 docs/protocol.md“伴随请求”的界面加载表
var loadOrders = []byte("aaaaabccc")

// clusterOrders 为界面加载末尾会话列表加载完成、分组方式与分组会话数统计三个事件的先后：l 列表加载完成、g 分组方式、c 分组会话数，取官方 2.30.0 冷启动中出现过的四种
var clusterOrders = []string{"lgc", "lcg", "cgl", "clg"}

// hubInterface 按官方冷启动界面加载的先后与间隔记录界面事件、远程列表与周期刷新，ctx 结束时返回
// 事件顺序、间隔与后续刷新节奏见 docs/protocol.md“伴随请求”的界面加载表
func (c *Client) hubInterface(ctx context.Context) {
	conversations := c.conversations()
	shift := between(83, 143)
	since := func() int { return c.sinceLaunch() - shift }
	wait := func(low, high int) bool { return pause(ctx, low, high) == nil }
	interfaceEvent := func(name string, env bool, params map[string]any) time.Time {
		return c.hubEvent(name, eventShape{flags: true, ui: true, env: env}, params)
	}
	c.mu.Lock()
	booted, duration := c.hub.booted, c.hub.duration
	c.mu.Unlock()
	if until(ctx, booted.Add(time.Duration(between(376, 457))*time.Millisecond)) != nil {
		return
	}
	var counted, grouped time.Time
	listed := func(flags bool) func() {
		return func() {
			c.hubEvent("projects_listed", eventShape{blank: true, flags: flags}, map[string]any{"num_projects": 1})
		}
	}
	identified := func() {
		c.hubEvent("projects_listed", eventShape{blank: true, flags: true}, map[string]any{"num_projects": 1, "project_ids": "outside-of-project"})
	}
	count := func() {
		counted = interfaceEvent("sidebar_conversations", false, map[string]any{"conversationCount": 0})
		c.hubViewportAndTheme()
		c.sessionEvent(time.Now(), 25, 26, sidecarPayload("sidecar_execution", "sidecar_id", "sidecar_path", "sidecar_file_path", "command"))
	}
	summaries := func(duration int) func() {
		return func() { interfaceEvent("trajectory_summary_load", false, map[string]any{"durationMs": duration}) }
	}
	projects := func() { interfaceEvent("project_list_load", false, map[string]any{"durationMs": between(174, 282)}) }
	auth := between(1153, 1578)
	authenticated := func() {
		interfaceEvent("auth_startup_result", false, map[string]any{"has_token": "yes", "durationMs": auth, "outcome": "signed_in", "attempts": 1, "last_error_code": "none"})
	}
	sidebar := func(duration int) func() {
		return func() { interfaceEvent("sidebar_load", false, map[string]any{"durationMs": duration}) }
	}
	type step struct {
		low, high int
		record    func()
	}
	var steps []step
	switch loadOrders[between(0, len(loadOrders)-1)] {
	case 'a':
		steps = []step{{0, 0, summaries(between(860, 1598))}, {2, 9, listed(true)}, {0, 10, count}, {2, 22, identified}}
	case 'b':
		steps = []step{{0, 0, listed(false)}, {0, 1, count}, {6, 9, identified}, {5, 7, summaries(between(860, 1598))}}
	default:
		steps = []step{{0, 0, summaries(between(860, 1598))}, {1, 6, count}, {0, 2, listed(true)}, {6, 11, identified}}
	}
	steps = append(steps, step{119, 253, sidebar(between(97, 213))}, step{31, 68, projects}, step{2, 16, authenticated})
	for _, step := range steps {
		if !wait(step.low, step.high) {
			return
		}
		step.record()
	}
	if until(ctx, booted.Add(time.Duration(between(1242, 1645))*time.Millisecond)) != nil {
		return
	}
	cluster := map[byte]func(){
		'l': func() {
			interfaceEvent("sidebar_conversation_list_loaded", false, map[string]any{"conversationCount": conversations, "latencyMs": since()})
		},
		'g': func() {
			interfaceEvent("sidebar_group_by_state", true, map[string]any{"groupBy": "project", "mode": "agentManager", "project_4k_mode": "default"})
		},
		'c': func() {
			grouped = time.Now()
			c.sidebarGrouped(conversations)
		},
	}
	for _, event := range clusterOrders[between(0, len(clusterOrders)-1)] {
		cluster[byte(event)]()
	}
	if !wait(12, 40) {
		return
	}
	rendered := since()
	electron, process, serving, index, html := between(369, 610), between(214, 382), between(5, 21), between(2, 4), between(883, 1270)
	total := rendered + electron + process + between(84, 145)
	render := rendered - between(2174, 2871)
	mendel := render - between(8, 17)
	renderedAt := interfaceEvent("input_area_rendered", false, map[string]any{
		"iframeLocalTtirMs": rendered, "endToEndTtirMs": total, "startupColdLaunch": "true", "phaseElectronToLsMs": electron, "phaseLsProcessToInitMs": process, "phaseLsInitMs": duration,
		"phaseLsServingToIndexMs": serving, "phaseIndexToHtmlMs": index, "phaseHtmlToDomReadyMs": html, "phaseDomReadyToInputMs": total - electron - process - duration - serving - index - html,
		"bootRunMainMs": -between(30, 40), "bootMendelReadyMs": mendel, "bootAppVariantMs": mendel + between(-3, 1), "bootUserInfoMs": mendel + between(1, 3),
		"bootExtensibilityMs": render - between(3, 4), "bootRenderMs": render, "bootAuthResolvedMs": render + auth - between(4, 6),
	})
	go func() {
		if until(ctx, renderedAt.Add(time.Duration(between(170, 253))*time.Millisecond)) == nil {
			cluster['g']()
		}
	}()
	nuxed := renderedAt.Add(time.Duration(between(13, 139)) * time.Millisecond)
	go func() {
		for next := nuxed; until(ctx, next) == nil; next = next.Add(nuxPeriod) {
			c.nuxes(ctx)
		}
	}()
	if until(ctx, nuxed.Add(time.Duration(between(-4, 320))*time.Millisecond)) != nil {
		return
	}
	c.listPlugins(ctx)
	if !wait(4, 12) {
		return
	}
	go c.fetchRemote(ctx, remoteConversations)
	remoted := time.Now()
	go func() {
		if until(ctx, remoted.Add(time.Duration(between(80, 448))*time.Millisecond)) == nil {
			c.fetchRemote(ctx, remoteProjects)
		}
	}()
	go c.sidebarTicks(ctx, counted, grouped)
	if until(ctx, counted.Add(sidebarRefresh+time.Duration(between(9, 34))*time.Millisecond)) != nil {
		return
	}
	go c.refreshProfile(ctx)
	tick := counted.Add(statusRefresh + time.Duration(between(24, 34))*time.Millisecond)
	if until(ctx, tick) != nil {
		return
	}
	cluster['g']()
	c.sidebarGrouped(c.conversations())
	for wait(2, 2) {
		c.refreshSettings(ctx)
		tick = time.Now().Add(statusRefresh + time.Duration(between(10, 40))*time.Millisecond)
		if until(ctx, tick) != nil {
			return
		}
	}
}

// sidebarTicks 按官方节奏定时记录侧栏不分组与分组会话数统计，ctx 结束时返回
// 上一周期无发送消息时停止，下一次发送时由 touchSidebar 唤醒，间隔见 docs/protocol.md“伴随请求”
func (c *Client) sidebarTicks(ctx context.Context, counted, grouped time.Time) {
	plain := counted.Add(time.Duration(between(58604, 59860)) * time.Millisecond)
	group := grouped.Add(time.Duration(between(59999, 60015)) * time.Millisecond)
	last := counted
	for {
		if until(ctx, plain) != nil {
			return
		}
		c.mu.Lock()
		touched, wake := c.hub.touched, c.hub.wake
		c.mu.Unlock()
		if !touched.After(last) && last != counted {
			select {
			case <-wake:
			default:
			}
			select {
			case <-wake:
			case <-ctx.Done():
				return
			}
			plain = time.Now()
			group = plain.Add(time.Duration(between(39, 55)) * time.Millisecond)
		}
		last = plain
		conversations := c.conversations()
		c.hubEvent("sidebar_conversations", eventShape{flags: true, ui: true}, map[string]any{"conversationCount": conversations})
		if until(ctx, group) != nil {
			return
		}
		c.sidebarGrouped(c.conversations())
		plain = plain.Add(sidebarRefresh + time.Duration(between(-5, 17))*time.Millisecond)
		group = group.Add(sidebarRefresh + time.Duration(between(1, 16))*time.Millisecond)
	}
}

// touchSidebar 记下一次发送消息，侧栏定时统计停止时唤醒它
func (c *Client) touchSidebar() {
	c.mu.Lock()
	c.hub.touched = time.Now()
	wake := c.hub.wake
	c.mu.Unlock()
	select {
	case wake <- struct{}{}:
	default:
	}
}

// sidebarGrouped 记录按项目分组的侧栏会话数统计，项目数取自账户机器档案；无孤儿与无项目会话时不发 orphaned_project_conversations
func (c *Client) sidebarGrouped(conversations int) {
	loadedProjects, knownProjects := c.device.ProjectCounts()
	c.hubEvent("sidebar_conversations", eventShape{flags: true, ui: true, env: true}, map[string]any{
		"conversationCount": conversations, "orphanedConversationCount": 0, "projectlessConversationCount": 0, "pinnedConversationCount": 0, "loadedProjectCount": loadedProjects, "knownProjectCount": knownProjects, "mode": "agentManager", "project_4k_mode": "default",
	})
}

// refreshSettings 在上一次 fetchUserInfo 结束已满 statusRefresh 且无进行中的读取时重新读取账户设置
func (c *Client) refreshSettings(ctx context.Context) {
	c.mu.Lock()
	if c.hub.refreshing || time.Since(c.hub.refreshed) < statusRefresh {
		c.mu.Unlock()
		return
	}
	c.hub.refreshing = true
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.hub.refreshing = false
		c.mu.Unlock()
	}()
	c.FetchUserInfo(ctx)
}

// refreshProfile 在冷启动的 userinfo 发出 profileRefresh 又 1.38–1.60 s 后起每 profileRefresh 重新读取 userinfo，同时按 refreshSettings 读取账户设置，userinfo 结束 190–587 ms 后读头像
func (c *Client) refreshProfile(ctx context.Context) {
	c.mu.Lock()
	profiled := c.hub.profiled
	c.mu.Unlock()
	for next := profiled.Add(profileRefresh + time.Duration(between(1382, 1597))*time.Millisecond); until(ctx, next) == nil; next = next.Add(profileRefresh) {
		go c.refreshSettings(ctx)
		if profile, err := c.Userinfo(ctx); err == nil && pause(ctx, 190, 587) == nil {
			c.avatar(ctx, profile.Picture)
		}
	}
}
