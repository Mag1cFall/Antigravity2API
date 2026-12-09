package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Mag1cFall/Antigravity2API/internal/antigravity"
	"github.com/Mag1cFall/Antigravity2API/internal/auth"
	"github.com/Mag1cFall/Antigravity2API/internal/config"
	"github.com/Mag1cFall/Antigravity2API/internal/proxypool"
	"github.com/Mag1cFall/Antigravity2API/internal/requestdb"
	"github.com/Mag1cFall/Antigravity2API/internal/service"
)

// maxBuckets 是一次用量查询允许的最多分桶数
const maxBuckets = 1500

// bucketSizes 是允许手动选择的用量分桶时长
var bucketSizes = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, 24 * time.Hour}

// admin 注册管理 API
func (s *server) admin() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/session", s.getSession)
	mux.HandleFunc("POST /api/session", s.login)
	mux.HandleFunc("DELETE /api/session", s.logout)
	mux.HandleFunc("GET /api/status", s.getStatus)
	mux.HandleFunc("GET /api/update", s.getUpdate)
	mux.HandleFunc("GET /api/proxies", s.listProxies)
	mux.HandleFunc("POST /api/proxies/check", s.checkProxies)
	mux.HandleFunc("GET /api/paths", s.listPaths)
	mux.HandleFunc("GET /api/paths/places", s.listPlaces)
	mux.HandleFunc("POST /api/paths/reveal", s.revealPath)
	mux.HandleFunc("POST /api/update", s.postUpdate)
	mux.HandleFunc("GET /api/accounts", s.listAccounts)
	mux.HandleFunc("PATCH /api/accounts/{id}", s.updateAccount)
	mux.HandleFunc("DELETE /api/accounts/{id}", s.deleteAccount)
	mux.HandleFunc("POST /api/accounts/{id}/verify", s.verifyAccount)
	mux.HandleFunc("POST /api/accounts/{id}/quota", s.refreshQuota)
	mux.HandleFunc("DELETE /api/accounts/{id}/cooldowns/{scope}", s.clearCooldown)
	mux.HandleFunc("POST /api/accounts/{id}/switch", s.switchAccount)
	mux.HandleFunc("GET /api/accounts/{id}/models", s.listAccountModels)
	mux.HandleFunc("POST /api/accounts/import", s.importAccounts)
	mux.HandleFunc("POST /api/accounts/import/json", s.importAccountFile)
	mux.HandleFunc("POST /api/accounts/import/discover", s.discoverAccounts)
	mux.HandleFunc("GET /api/accounts/export", s.exportAccounts)
	mux.HandleFunc("POST /api/accounts/export", s.saveAccounts)
	mux.HandleFunc("POST /api/accounts/refresh", s.refreshAccounts)
	mux.HandleFunc("GET /api/logins", s.listLogins)
	mux.HandleFunc("POST /api/logins", s.createLogin)
	mux.HandleFunc("POST /api/logins/{id}/code", s.submitLoginCode)
	mux.HandleFunc("DELETE /api/logins/{id}", s.cancelLogin)
	mux.HandleFunc("GET /api/pairing", s.currentPairing)
	mux.HandleFunc("POST /api/pairing", s.createPairing)
	mux.HandleFunc("GET /api/warmup", s.listWarmupModels)
	mux.HandleFunc("POST /api/warmup", s.postWarmup)
	mux.HandleFunc("GET /api/models", s.listModels)
	localClients{home: os.UserHomeDir}.register(mux)
	mux.HandleFunc("GET /api/quota/snapshots", s.listQuotaSnapshots)
	mux.HandleFunc("GET /api/usage", s.getUsage)
	mux.HandleFunc("GET /api/usage/records", s.listRecords)
	mux.HandleFunc("GET /api/usage/records.csv", s.exportRecords)
	mux.HandleFunc("POST /api/usage/records.csv", s.saveRecords)
	mux.HandleFunc("GET /api/usage/records/{id}", s.getRecord)
	mux.HandleFunc("GET /api/requests", s.listActive)
	mux.HandleFunc("POST /api/requests/{id}/cancel", s.cancelRequest)
	mux.HandleFunc("GET /api/logs", s.listLogs)
	mux.HandleFunc("DELETE /api/logs", s.clearLogs)
	mux.HandleFunc("GET /api/prompt/templates", s.getPromptTemplates)
	mux.HandleFunc("GET /api/prompt/rejected", s.getRejected)
	mux.HandleFunc("POST /api/prompt/rejected/check", s.checkRejected)
	mux.HandleFunc("POST /api/prompt/preview", s.previewPrompt)
	mux.HandleFunc("GET /api/first-event-latency", s.listFirstEventLatencies)
	mux.HandleFunc("GET /api/settings", s.getSettings)
	mux.HandleFunc("PATCH /api/settings", s.updateSettings)
	mux.HandleFunc("GET /api/events", s.streamEvents)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "管理 API 不存在: "+r.Method+" "+r.URL.Path)
	})
	return mux
}

// listFirstEventLatencies 返回各模型近期原请求首字等待的 p95 与样本数
func (s *server) listFirstEventLatencies(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string][]service.FirstEventLatency{"latencies": s.deps.Service.FirstEventLatencies()})
}

// getStatus 返回宿主、版本、监听地址、启动时间、模拟的官方客户端版本与官方更新清单中的最新版本，尚未读到更新清单时最新版本为空
func (s *server) getStatus(w http.ResponseWriter, _ *http.Request) {
	latest := ""
	if value := s.latest.Load(); value != nil {
		latest = *value
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"host": s.deps.Host, "version": Version(), "listen": s.listen, "reserved_listen": s.reserved, "started_at": s.started,
		"client_version": antigravity.ClientVersion(), "latest_version": latest,
	})
}

// listAccounts 返回全部账户
func (s *server) listAccounts(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"accounts": s.accounts()})
}

// findAccount 返回管理端账户，不存在时返回 false
func (s *server) findAccount(id string) (account, bool) {
	for _, item := range s.accounts() {
		if item.ID == id {
			return item, true
		}
	}
	return account{}, false
}

// updateAccount 启用或停用账户、设置账户代理、调度优先级、备注名与 AI 积分超额使用并在后台刷新账户池，代理变化的账户在刷新时重新初始化
func (s *server) updateAccount(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Enabled *bool `json:"enabled"`
		// Proxy 为空串时跟随全局 PROXY
		Proxy *string `json:"proxy"`
		// Priority 为调度优先级，越大越先使用
		Priority *int `json:"priority"`
		// Label 为备注名，空串时清除
		Label *string `json:"label"`
		// AICredits 为真时额度用尽后以 AI 积分继续生成
		AICredits *bool `json:"ai_credits"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if input.Proxy != nil {
		*input.Proxy = strings.TrimSpace(*input.Proxy)
		if err := config.ValidateProxy(*input.Proxy); err != nil && *input.Proxy != proxypool.Direct {
			writeError(w, http.StatusBadRequest, "invalid_proxy", err.Error())
			return
		}
	}
	stored, ok, err := s.deps.Store.Update(r.PathValue("id"), func(account *auth.Account) {
		if input.Proxy != nil {
			account.Proxy = *input.Proxy
		}
		if input.Enabled != nil {
			account.Enabled, account.DisabledReason = *input.Enabled, ""
		}
		if input.Priority != nil {
			account.Priority = *input.Priority
		}
		if input.Label != nil {
			account.Label = strings.TrimSpace(*input.Label)
		}
		if input.AICredits != nil {
			account.AICredits = *input.AICredits
		}
	})
	if !ok {
		writeError(w, http.StatusNotFound, "account_not_found", "账户不存在: "+r.PathValue("id"))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "account_update_failed", err.Error())
		return
	}
	if input.Enabled != nil {
		message := "账户已停用"
		if *input.Enabled {
			message = "账户已启用"
		}
		slog.InfoContext(r.Context(), message, "source", stored.ID)
	}
	if input.Proxy != nil {
		slog.InfoContext(r.Context(), "账户代理已设置 | 代理="+cmp.Or(proxypool.Redact(stored.Proxy), "跟随全局"), "source", stored.ID)
	}
	if input.Priority != nil {
		slog.InfoContext(r.Context(), "账户优先级已设置 | 优先级="+strconv.Itoa(stored.Priority), "source", stored.ID)
	}
	if input.Label != nil {
		slog.InfoContext(r.Context(), "账户备注名已设置 | 备注名="+stored.Label, "source", stored.ID)
	}
	if input.AICredits != nil {
		slog.InfoContext(r.Context(), "账户 AI 积分超额使用已设置 | 开启="+strconv.FormatBool(stored.AICredits), "source", stored.ID)
	}
	s.refreshLater()
	item, _ := s.findAccount(stored.ID)
	writeJSON(w, http.StatusOK, item)
}

// deleteAccount 删除账户并在后台刷新账户池
func (s *server) deleteAccount(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.deps.Store.Account(id); !ok {
		writeError(w, http.StatusNotFound, "account_not_found", "账户不存在: "+id)
		return
	}
	if err := s.deps.Store.Remove(id); err != nil {
		writeError(w, http.StatusInternalServerError, "account_delete_failed", err.Error())
		return
	}
	slog.InfoContext(r.Context(), "账户已删除 | 账户="+id, "source", "auth")
	s.refreshLater()
	w.WriteHeader(http.StatusNoContent)
}

// verifyAccount 重新初始化 error 状态的账户并返回验证后的账户，其他状态返回 409，初始化失败时返回 502 与上游原因
func (s *server) verifyAccount(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	current, ok := s.findAccount(id)
	if !ok {
		writeError(w, http.StatusNotFound, "account_not_found", "账户不存在: "+id)
		return
	}
	if current.State != "error" {
		writeError(w, http.StatusConflict, "account_not_verifiable", fmt.Sprintf("账户状态为 %s，只有 error 状态的账户需要验证", current.State))
		return
	}
	started := time.Now()
	if err := s.deps.Service.Verify(r.Context(), id); err != nil {
		slog.ErrorContext(r.Context(), fmt.Sprintf("账户验证失败 | 耗时=%s | 错误=%v", time.Since(started).Round(time.Millisecond), err), "source", id)
		writeError(w, http.StatusBadGateway, "account_verify_failed", err.Error())
		return
	}
	slog.InfoContext(r.Context(), fmt.Sprintf("账户验证完成 | 耗时=%s", time.Since(started).Round(time.Millisecond)), "source", id)
	item, _ := s.findAccount(id)
	writeJSON(w, http.StatusOK, item)
}

// refreshQuota 实时读取一个账户的套餐与额度并返回该账户，管理端断开连接时读取照常完成
func (s *server) refreshQuota(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.findAccount(id); !ok {
		writeError(w, http.StatusNotFound, "account_not_found", "账户不存在: "+id)
		return
	}
	started := time.Now()
	if err := s.deps.Service.RefreshQuota(context.WithoutCancel(r.Context()), id); err != nil {
		slog.WarnContext(r.Context(), "读取额度摘要失败", "source", id, "耗时", time.Since(started).Round(time.Millisecond), "错误", err.Error())
		writeError(w, http.StatusBadGateway, "quota_refresh_failed", err.Error())
		return
	}
	slog.InfoContext(r.Context(), "额度刷新完成", "source", id, "耗时", time.Since(started).Round(time.Millisecond))
	item, _ := s.findAccount(id)
	writeJSON(w, http.StatusOK, item)
}

// clearCooldown 清除账户在一个额度组或模型上的冷却，返回清除后的账户
func (s *server) clearCooldown(w http.ResponseWriter, r *http.Request) {
	id, scope := r.PathValue("id"), r.PathValue("scope")
	if !s.deps.Service.ClearCooldown(r.Context(), id, scope) {
		writeError(w, http.StatusNotFound, "cooldown_not_found", "账户没有该项冷却: "+id+" "+scope)
		return
	}
	item, _ := s.findAccount(id)
	writeJSON(w, http.StatusOK, item)
}

// switchAccount 把账户写入本机官方客户端并重新启动官方客户端
func (s *server) switchAccount(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.deps.Store.Account(id); !ok {
		writeError(w, http.StatusNotFound, "account_not_found", "账户不存在: "+id)
		return
	}
	if err := auth.SwitchOfficial(s.deps.Store, id); err != nil {
		slog.ErrorContext(r.Context(), "官方客户端切换账户失败 | 错误="+err.Error(), "source", id)
		writeError(w, http.StatusBadGateway, "switch_failed", err.Error())
		return
	}
	slog.InfoContext(r.Context(), "官方客户端已切换到该账户并重新启动", "source", id)
	writeJSON(w, http.StatusOK, map[string]any{"account": id})
}

// listAccountModels 返回账户最近一次读到的目录中的公开模型，尚未读到目录时为空
func (s *server) listAccountModels(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.deps.Store.Account(id); !ok {
		writeError(w, http.StatusNotFound, "account_not_found", "账户不存在: "+id)
		return
	}
	models := s.deps.Service.AccountModels(id)
	if models == nil {
		models = []antigravity.Model{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models})
}

// importAccounts 从本机官方客户端导入账户并在后台刷新账户池
func (s *server) importAccounts(w http.ResponseWriter, r *http.Request) {
	imported, err := auth.ImportOfficial(r.Context(), s.deps.Store)
	if err != nil {
		slog.ErrorContext(r.Context(), "官方客户端账户导入失败 | 错误="+err.Error(), "source", "auth")
		writeError(w, http.StatusBadGateway, "import_failed", err.Error())
		return
	}
	ids := make([]string, 0, len(imported))
	for _, account := range imported {
		ids = append(ids, account.ID)
	}
	slog.InfoContext(r.Context(), "官方客户端账户导入完成 | 账户="+strings.Join(ids, ","), "source", "auth")
	s.refreshLater()
	writeJSON(w, http.StatusOK, map[string]any{"accounts": ids})
}

// refreshAccounts 同步刷新账户池并读取全部账户的套餐与额度，返回刷新后的账户与读取额度失败的账户及原因，管理端断开连接时刷新照常完成
func (s *server) refreshAccounts(w http.ResponseWriter, r *http.Request) {
	ctx := context.WithoutCancel(r.Context())
	s.refresh(ctx)
	failed := map[string]string{}
	for id, err := range s.readQuotas(ctx) {
		failed[id] = err.Error()
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": s.accounts(), "failed": failed})
}

// adminModel 是管理端模型条目，Accounts 为可调度到该模型的就绪账户数
type adminModel struct {
	antigravity.Model
	Accounts int `json:"accounts"`
	// Pricing 是模型当前的单价，价目表中没有该模型时为 null
	Pricing *modelPrice `json:"pricing"`
}

// modelPrice 是模型每百万 token 的美元单价，Cached 为缓存命中输入单价
type modelPrice struct {
	Input  float64 `json:"input"`
	Cached float64 `json:"cached"`
	Output float64 `json:"output"`
}

// listModels 返回各就绪账户模型目录的合集
func (s *server) listModels(w http.ResponseWriter, r *http.Request) {
	models, err := s.deps.Service.AllModels(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "models_failed", err.Error())
		return
	}
	counts := s.deps.Service.ModelAccounts()
	listed := make([]adminModel, len(models))
	for i, model := range models {
		listed[i] = adminModel{Model: model, Accounts: counts[model.ID]}
		if input, cached, output, ok := requestdb.Price(model.ID, time.Now()); ok {
			listed[i].Pricing = &modelPrice{Input: input, Cached: cached, Output: output}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": listed})
}

// warmupModel 是预热对话框的模型条目，Warmup 表示默认选中它
type warmupModel struct {
	antigravity.Model
	Warmup bool `json:"warmup,omitempty"`
}

// listWarmupModels 返回全部账户（含停用账户）上一次目录中的对话模型，每个额度组的默认预热模型标为默认选中
func (s *server) listWarmupModels(w http.ResponseWriter, r *http.Request) {
	models, defaults := s.deps.Service.WarmupModels()
	listed := []warmupModel{}
	for _, model := range models {
		listed = append(listed, warmupModel{Model: model, Warmup: slices.Contains(defaults, model.ID)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": listed})
}

// listQuotaSnapshots 返回范围内的额度快照
func (s *server) listQuotaSnapshots(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	from, to, err := parseRange(values)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	snapshots, err := s.ledger.QuotaSnapshots(r.Context(), from, to, values.Get("account"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "quota_snapshots_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"snapshots": snapshots})
}

// getUsage 返回用量报告；bucket 为 auto 或秒数，tz 为分桶对齐的 IANA 时区，stack 为堆叠维度
func (s *server) getUsage(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	from, to, err := parseRange(values)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	query := requestdb.UsageQuery{From: from, To: to, Location: time.UTC, Filters: filters(values), Stack: "model"}
	if name := values.Get("tz"); name != "" {
		if query.Location, err = time.LoadLocation(name); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "tz 必须是 IANA 时区名")
			return
		}
	}
	query.Bucket = autoBucket(to.Sub(from))
	if value := values.Get("bucket"); value != "" && value != "auto" {
		seconds, err := strconv.Atoi(value)
		query.Bucket = time.Duration(seconds) * time.Second
		if err != nil || !slices.Contains(bucketSizes, query.Bucket) {
			writeError(w, http.StatusBadRequest, "invalid_request", "bucket 必须是 auto、60、300、900、3600 或 86400")
			return
		}
	}
	if to.Sub(from)/query.Bucket > maxBuckets {
		writeError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("分桶数超过 %d，请选择更大的粒度", maxBuckets))
		return
	}
	if value := values.Get("stack"); value != "" {
		if !slices.Contains(requestdb.Dimensions, value) {
			writeError(w, http.StatusBadRequest, "invalid_request", "stack 必须是 "+strings.Join(requestdb.Dimensions, "、"))
			return
		}
		query.Stack = value
	}
	report, err := s.ledger.Usage(r.Context(), query)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "usage_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// autoBucket 按时间范围长度选择分桶时长
func autoBucket(span time.Duration) time.Duration {
	switch {
	case span <= 2*time.Hour:
		return time.Minute
	case span <= 12*time.Hour:
		return 5 * time.Minute
	case span <= 8*24*time.Hour:
		return time.Hour
	}
	return 24 * time.Hour
}

// recordQuery 读取请求记录的范围、维度筛选、状态码、关键字、分页位置与页大小
func recordQuery(values url.Values) (requestdb.RecordQuery, error) {
	from, to, err := parseRange(values)
	if err != nil {
		return requestdb.RecordQuery{}, err
	}
	query := requestdb.RecordQuery{From: from, To: to, Filters: filters(values), Search: strings.TrimSpace(values.Get("q")), Limit: 50}
	if value := values.Get("status"); value != "" {
		if query.Status, err = strconv.Atoi(value); err != nil {
			return requestdb.RecordQuery{}, fmt.Errorf("status 必须是整数")
		}
	}
	if value := values.Get("limit"); value != "" {
		if query.Limit, err = strconv.Atoi(value); err != nil || query.Limit < 1 {
			return requestdb.RecordQuery{}, fmt.Errorf("limit 必须是正整数")
		}
	}
	if value := values.Get("cursor"); value != "" {
		cursor, err := requestdb.DecodeCursor(value)
		if err != nil {
			return requestdb.RecordQuery{}, err
		}
		query.Before = &cursor
	}
	return query, nil
}

// listRecords 按筛选返回一页请求记录
func (s *server) listRecords(w http.ResponseWriter, r *http.Request) {
	query, err := recordQuery(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	items, next, err := s.ledger.Records(r.Context(), query)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "records_failed", err.Error())
		return
	}
	page := map[string]any{"items": items}
	if next != nil {
		page["next_cursor"] = next.Encode()
	}
	writeJSON(w, http.StatusOK, page)
}

// exportRecords 以 CSV 返回范围内全部符合筛选的请求记录供管理端复制
func (s *server) exportRecords(w http.ResponseWriter, r *http.Request) {
	query, err := recordQuery(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	if err := s.ledger.ExportRecords(r.Context(), query, w); err != nil {
		slog.ErrorContext(r.Context(), "请求记录导出失败 | 错误="+err.Error(), "source", "service")
	}
}

// saveRecords 把范围内全部符合筛选的请求记录以 CSV 写入服务所在电脑的文件夹（请求体的 dir），文件名带范围的起止时间，返回写入的文件
func (s *server) saveRecords(w http.ResponseWriter, r *http.Request) {
	query, err := recordQuery(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	var input struct {
		Dir string `json:"dir"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	name := fmt.Sprintf("antigravity2api-requests-%s-%s.csv", query.From.Local().Format("20060102-1504"), query.To.Local().Format("20060102-1504"))
	path, err := saveFile(input.Dir, name, 0o644, func(file io.Writer) error {
		return s.ledger.ExportRecords(r.Context(), query, file)
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "export_failed", err.Error())
		return
	}
	slog.InfoContext(r.Context(), "请求记录已导出 | 文件="+path, "source", "service")
	writeJSON(w, http.StatusOK, map[string]any{"files": []string{path}})
}

// getRecord 返回请求记录、公开协议正文与上游尝试正文
func (s *server) getRecord(w http.ResponseWriter, r *http.Request) {
	detail, err := s.ledger.Detail(r.Context(), r.PathValue("id"))
	if errors.Is(err, requestdb.ErrNotFound) {
		writeError(w, http.StatusNotFound, "record_not_found", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "record_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

// listActive 返回进行中的公开请求
func (s *server) listActive(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"requests": s.events.running()})
}

// cancelRequest 停止进行中的公开请求，结果经请求事件推送
func (s *server) cancelRequest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.events.stop(id) {
		writeError(w, http.StatusNotFound, "request_not_found", "请求不存在或已结束: "+id)
		return
	}
	slog.WarnContext(r.Context(), "管理端停止请求 | 请求="+id, "source", "request")
	w.WriteHeader(http.StatusNoContent)
}

// listLogs 按筛选返回一页已入库的 WARN 以上日志
func (s *server) listLogs(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	from, to, err := parseRange(values)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	query := requestdb.LogQuery{
		From: from, To: to, Level: strings.ToUpper(values.Get("level")), Source: values.Get("source"),
		RequestID: values.Get("request_id"), Model: values.Get("model"), Search: strings.TrimSpace(values.Get("q")), Limit: 100,
	}
	if value := values.Get("limit"); value != "" {
		if query.Limit, err = strconv.Atoi(value); err != nil || query.Limit < 1 {
			writeError(w, http.StatusBadRequest, "invalid_request", "limit 必须是正整数")
			return
		}
	}
	if value := values.Get("before"); value != "" {
		if query.Before, err = strconv.ParseInt(value, 10, 64); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "before 必须是整数")
			return
		}
	}
	items, next, err := s.ledger.Logs(r.Context(), query)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "logs_failed", err.Error())
		return
	}
	page := map[string]any{"items": items}
	if next != 0 {
		page["next_before"] = next
	}
	writeJSON(w, http.StatusOK, page)
}

// clearLogs 删除内存与账本中 before 查询参数（RFC 3339）时刻及之前的日志，之后写入的保留
func (s *server) clearLogs(w http.ResponseWriter, r *http.Request) {
	before, err := time.Parse(time.RFC3339Nano, r.URL.Query().Get("before"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "before: "+err.Error())
		return
	}
	s.events.clearLogs(before)
	if err := s.ledger.ClearLogs(r.Context(), before); err != nil {
		writeError(w, http.StatusInternalServerError, "logs_clear_failed", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// filters 读取各维度的逗号分隔筛选值：带了该参数才筛选，空字符串筛出该维度为空的记录，重复值被忽略
func filters(values url.Values) map[string][]string {
	result := map[string][]string{}
	for _, dimension := range requestdb.Dimensions {
		if !values.Has(dimension) {
			continue
		}
		for _, item := range strings.Split(values.Get(dimension), ",") {
			if item = strings.TrimSpace(item); !slices.Contains(result[dimension], item) {
				result[dimension] = append(result[dimension], item)
			}
		}
	}
	return result
}

// parseRange 解析 RFC 3339 的 from 与 to
func parseRange(values url.Values) (time.Time, time.Time, error) {
	from, fromErr := time.Parse(time.RFC3339, values.Get("from"))
	to, toErr := time.Parse(time.RFC3339, values.Get("to"))
	if fromErr != nil || toErr != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("from 与 to 必须是 RFC 3339 时间")
	}
	return from, to, nil
}

// decodeJSON 解码 JSON 请求体
func decodeJSON(r *http.Request, target any) error {
	if err := json.NewDecoder(r.Body).Decode(target); err != nil {
		return fmt.Errorf("请求体不是有效的 JSON: %w", err)
	}
	return nil
}

// writeJSON 写出 JSON 响应，&、<、> 原样写出，从响应中复制的授权链接可直接打开
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	encoder.Encode(value)
}

// writeError 写出 {"error":{"code","message"}} 错误响应
func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

// listProxies 返回 PROXY 代理池中每个代理的状态与绑定的账户
func (s *server) listProxies(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"proxies": s.deps.Service.ProxyStatus()})
}

// checkProxies 立即检测代理池并返回检测后的状态，管理端断开时检测照常完成
func (s *server) checkProxies(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"proxies": s.deps.Service.CheckProxies(context.WithoutCancel(r.Context()))})
}
