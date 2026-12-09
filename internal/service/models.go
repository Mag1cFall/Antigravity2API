package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/Mag1cFall/Antigravity2API/internal/antigravity"
	"github.com/Mag1cFall/Antigravity2API/internal/config"
)

var (
	// datedSuffix 匹配客户端模型名末尾的日期版本，例如 -20261001 与 @20261001
	datedSuffix = regexp.MustCompile(`[-@]\d{8}$`)
	// contextSuffix 匹配 Claude Code 在模型名末尾写的上下文窗口，例如 [1m]
	contextSuffix = regexp.MustCompile(`\[\d+[km]\]$`)
	// effortSuffix 匹配模型名末尾括号中的思考档位或思考预算，例如 (high) 与 (8192)
	effortSuffix = regexp.MustCompile(`\(([a-z]+|-?\d+)\)$`)
)

// defaultLevel 为请求不带思考参数时族模型使用的档位
const defaultLevel = "medium"

// alias 返回 MODEL_MAPPING 中别名等于 name 的目标模型名
func (s *Service) alias(name string) (string, bool) {
	for _, entry := range s.live.Load().ModelMapping {
		if entry.Alias == name {
			return entry.Model, true
		}
	}
	return "", false
}

// resolve 把客户端模型名解析为就绪账户目录中的条目
// 无效括号后缀返回 400，只在未就绪账户目录中返回 503，找不到返回 404；规则见 docs/protocol.md“模型 ID 与思考档位”
func (s *Service) resolve(name string, config antigravity.GenerationConfig) (antigravity.CatalogModel, error) {
	if target, ok := s.alias(name); ok {
		name = target
	} else if stripped := contextSuffix.ReplaceAllString(name, ""); stripped != name {
		if target, ok := s.alias(stripped); ok {
			name = target
		}
	}
	if model, ok := s.pool.Model(name); ok {
		return model, nil
	}
	family := contextSuffix.ReplaceAllString(strings.ToLower(strings.TrimPrefix(strings.TrimSpace(name), "models/")), "")
	implied := ""
	if match := effortSuffix.FindStringSubmatch(family); match != nil {
		family = strings.TrimSuffix(family, match[0])
		if budget, err := strconv.ParseInt(match[1], 10, 64); err == nil {
			implied = effortLevel(antigravity.GenerationConfig{ThinkingBudget: &budget})
		} else if implied = effortLevel(antigravity.GenerationConfig{ReasoningEffort: match[1]}); implied == "" && match[1] != "auto" {
			return antigravity.CatalogModel{}, &Error{Status: http.StatusBadRequest, Message: fmt.Sprintf("模型名后缀 %s 不是思考档位（none、minimal、low、medium、high、xhigh、max、auto）或思考预算", match[0])}
		}
	}
	family = strings.TrimSuffix(datedSuffix.ReplaceAllString(family, ""), "-latest")
	if trimmed, ok := strings.CutSuffix(family, "-thinking"); ok {
		family, implied = trimmed, "high"
	}
	for _, suffix := range tierSuffixes {
		if trimmed, ok := strings.CutSuffix(family, suffix); ok {
			family, implied = trimmed, suffix[1:]
			break
		}
	}
	candidates := []string{name}
	for _, level := range []string{implied, effortLevel(config), defaultLevel, "high", "low"} {
		if level == "xhigh" {
			candidates = append(candidates, family+"-xhigh", family+"-high")
		} else if level != "" {
			candidates = append(candidates, family+"-"+level)
		}
	}
	candidates = append(candidates, family)
	explicit := []string{name}
	for _, level := range []string{implied, effortLevel(config)} {
		if level != "" {
			explicit = append(explicit, family+"-"+level, family+"-high")
		}
	}
	hide := s.live.Load().HideModels
	var skipped *antigravity.CatalogModel
	for _, id := range candidates[1:] {
		model, ok := s.pool.Model(id)
		if !ok {
			continue
		}
		if slices.Contains(hide, id) && !slices.Contains(explicit, id) {
			if skipped == nil {
				skipped = &model
			}
			continue
		}
		return model, nil
	}
	if skipped != nil {
		return *skipped, nil
	}
	if reasons, states := s.pending(candidates); len(reasons) > 0 {
		return antigravity.CatalogModel{}, &Error{Status: http.StatusServiceUnavailable, Message: fmt.Sprintf("模型 %s 所在的账户尚未就绪\n%s", name, strings.Join(reasons, "\n")), States: states}
	}
	return antigravity.CatalogModel{}, &Error{Status: http.StatusNotFound, Message: fmt.Sprintf("模型 %s 不在账户目录中", name)}
}

// requestModel 按 model 确定请求使用的模型，请求名或解析到的模型命中 HIDE_MODELS 时返回 404；额度预热不受 HIDE_MODELS 限制
func (s *Service) requestModel(ctx context.Context, request antigravity.GenerateRequest) (antigravity.CatalogModel, error) {
	model, err := s.catalogModel(ctx, request)
	if id, ok := hidden(s.live.Load(), model, request.Model); err == nil && ok && !request.Internal {
		return antigravity.CatalogModel{}, &Error{Status: http.StatusNotFound, Message: fmt.Sprintf("Model %s is hidden in settings", id)}
	}
	return model, err
}

// modelNames 返回规则匹配目录条目时检查的名字：客户端请求名（如 MODEL_MAPPING 别名）、条目 ID 与合并档位后的公开模型 ID，去掉 models/ 前缀与重复
func modelNames(model antigravity.CatalogModel, names ...string) []string {
	family, _ := familyOf(model)
	var ids []string
	for _, id := range append(slices.Clone(names), model.ID, family) {
		if id = strings.TrimPrefix(id, "models/"); id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// hidden 返回 names 或目录条目命中 HIDE_MODELS 的模型 ID
func hidden(cfg *config.Config, model antigravity.CatalogModel, names ...string) (string, bool) {
	for _, id := range modelNames(model, names...) {
		if slices.Contains(cfg.HideModels, id) {
			return id, true
		}
	}
	return "", false
}

// binding 返回 names 与目录条目在 MODEL_ACCOUNTS 中各自绑定的账户的交集，都没有绑定时 ok 为假
func binding(cfg *config.Config, model antigravity.CatalogModel, names ...string) (accounts []string, ok bool) {
	for _, id := range modelNames(model, names...) {
		ids, found := cfg.ModelAccounts[id]
		switch {
		case !found:
		case !ok:
			accounts, ok = slices.Clone(ids), true
		default:
			accounts = slices.DeleteFunc(accounts, func(account string) bool { return !slices.Contains(ids, account) })
		}
	}
	return accounts, ok
}

// usable 判断 MODEL_ACCOUNTS 是否允许模型使用 API key 可用的账户 keyAccounts 中的某个账户，keyAccounts 为空时可用全部账户
func usable(cfg *config.Config, model antigravity.CatalogModel, keyAccounts []string, names ...string) bool {
	accounts, ok := binding(cfg, model, names...)
	return !ok || slices.ContainsFunc(accounts, func(id string) bool { return len(keyAccounts) == 0 || slices.Contains(keyAccounts, id) })
}

// bound 把 MODEL_ACCOUNTS 中请求名与模型（条目 ID 或公开模型 ID）绑定的账户的交集作为请求可用的账户，再与 API key 绑定的账户取交集；指定账户的请求不受绑定限制
func bound(cfg *config.Config, request antigravity.GenerateRequest, model antigravity.CatalogModel) (antigravity.GenerateRequest, error) {
	accounts, ok := binding(cfg, model, request.Model)
	if !ok || request.AccountID != "" {
		return request, nil
	}
	if len(accounts) == 0 {
		return request, &Error{Status: http.StatusForbidden, Message: fmt.Sprintf("模型 %s 绑定的账户都不在该 API key 可用的账户中", model.ID)}
	}
	if len(request.Accounts) > 0 {
		accounts = slices.DeleteFunc(slices.Clone(accounts), func(id string) bool { return !slices.Contains(request.Accounts, id) })
		if len(accounts) == 0 {
			return request, &Error{Status: http.StatusForbidden, Message: fmt.Sprintf("模型 %s 绑定的账户都不在该 API key 可用的账户中", model.ID)}
		}
	}
	request.Accounts = accounts
	return request, nil
}

// catalogModel 按 model 确定目录条目；模型名第一次不在任何账户目录时立即重读一次各就绪账户的目录再判定，同一模型名之后不再为它重读
func (s *Service) catalogModel(ctx context.Context, request antigravity.GenerateRequest) (antigravity.CatalogModel, error) {
	model, err := s.model(request)
	var local *Error
	if !errors.As(err, &local) || local.Status != http.StatusNotFound {
		return model, err
	}
	s.mu.Lock()
	if _, checked := s.catalogChecked[request.Model]; checked {
		s.mu.Unlock()
		return model, err
	}
	if s.catalogChecked == nil {
		s.catalogChecked = map[string]struct{}{}
	}
	s.catalogChecked[request.Model] = struct{}{}
	clients := make([]*antigravity.Client, 0, len(s.accounts))
	for _, current := range s.accounts {
		clients = append(clients, current.client)
	}
	s.mu.Unlock()
	var group sync.WaitGroup
	for _, client := range clients {
		group.Go(func() { client.FetchAvailableModels(ctx) })
	}
	group.Wait()
	return s.model(request)
}

// pending 返回上一次目录中含 ids 之一的未就绪已启用账户的原因与英文状态，初始化未结束的账户原因为初始化中
func (s *Service) pending(ids []string) ([]string, []string) {
	records := s.store.Accounts()
	s.mu.Lock()
	defer s.mu.Unlock()
	var reasons, states []string
	for _, record := range records {
		if _, ready := s.pool.Status(record.ID); ready || !record.Enabled {
			continue
		}
		if !slices.ContainsFunc(s.catalogs[record.ID], func(model antigravity.CatalogModel) bool { return slices.Contains(ids, model.ID) }) {
			continue
		}
		reason, failed := s.failures[record.ID]
		reasons = append(reasons, record.ID+": "+cmp.Or(reason, "初始化中"))
		states = append(states, accountState(true, reason, failed))
	}
	return reasons, states
}

// public 把账户目录条目投影为公开模型列表，按族合并带档位后缀的 Agent 模型
// 默认档位依次取 medium、high、low 中族内首项，规则见 docs/protocol.md“模型 ID 与思考档位”
func public(catalog []antigravity.CatalogModel) []antigravity.Model {
	var models []antigravity.Model
	index := make(map[string]int)
	members := make(map[string]map[string]antigravity.CatalogModel)
	for _, entry := range catalog {
		family, level := familyOf(entry)
		if family == "" {
			models = append(models, entry.Public())
			continue
		}
		if _, ok := index[family]; !ok {
			index[family] = len(models)
			members[family] = make(map[string]antigravity.CatalogModel)
			models = append(models, antigravity.Model{})
		}
		members[family][level] = entry
	}
	for family, entries := range members {
		var levels []string
		for _, level := range []string{"low", "medium", "high", "xhigh"} {
			if _, ok := entries[level]; ok {
				levels = append(levels, level)
			}
		}
		for _, level := range []string{defaultLevel, "high", "low"} {
			if entry, ok := entries[level]; ok {
				model := entry.Public()
				model.ID, model.Name, model.ThinkingLevels, model.DefaultThinkingLevel = family, antigravity.TierLabel.ReplaceAllString(entry.DisplayName, ""), levels, level
				models[index[family]] = model
				break
			}
		}
	}
	return models
}

// familyOf 返回 Agent 模型条目的族名与档位，ID 后缀与显示名档位不一致或不是 Agent 模型时族名为空
func familyOf(entry antigravity.CatalogModel) (family, level string) {
	match := antigravity.TierLabel.FindStringSubmatch(entry.DisplayName)
	if !entry.Agent || match == nil {
		return "", ""
	}
	level = strings.ToLower(match[1])
	family, ok := strings.CutSuffix(entry.ID, "-"+level)
	if !ok {
		return "", ""
	}
	return family, level
}

// aliases 把 MODEL_MAPPING 中目标解析结果位于本次已过滤目录 available 内的别名加入公开目录，字段取自目标模型，与目录 ID 同名的别名替换该条目；同名别名以先写的为准，与 resolve 一致
func (s *Service) aliases(models []antigravity.Model, available map[string]bool) []antigravity.Model {
	index := make(map[string]int, len(models))
	for i, model := range models {
		index[model.ID] = i
	}
	done := make(map[string]bool)
	for _, alias := range s.live.Load().ModelMapping {
		if done[alias.Alias] {
			continue
		}
		done[alias.Alias] = true
		target, err := s.resolve(alias.Model, antigravity.GenerationConfig{})
		if err != nil || !available[target.ID] {
			continue
		}
		model := target.Public()
		model.ID = alias.Alias
		if i, ok := index[alias.Alias]; ok {
			models[i] = model
			continue
		}
		index[alias.Alias] = len(models)
		models = append(models, model)
	}
	return models
}

// ModelAccounts 返回各模型可调度到的就绪账户数（MODEL_ACCOUNTS 绑定了账户的模型只计绑定的账户，别名另与别名自己的绑定取交集），键为公开模型 ID、目录条目 ID 与 MODEL_MAPPING 别名，别名（含与目录 ID 同名的别名）取其目标解析到的目录条目
func (s *Service) ModelAccounts() map[string]int {
	cfg := s.live.Load()
	holders := make(map[string][]string)
	entries := make(map[string]antigravity.CatalogModel)
	s.mu.Lock()
	for id, models := range s.catalogs {
		if _, ready := s.pool.Status(id); !ready {
			continue
		}
		ids := make(map[string]bool)
		for _, model := range models {
			ids[model.ID], entries[model.ID] = true, model
		}
		for _, model := range public(models) {
			ids[model.ID] = true
		}
		for model := range ids {
			holders[model] = append(holders[model], id)
		}
	}
	s.mu.Unlock()
	// count 返回目录中有 target 的就绪账户里 MODEL_ACCOUNTS 允许的个数
	count := func(target string, model antigravity.CatalogModel, names ...string) int {
		accounts, ok := binding(cfg, model, names...)
		n := 0
		for _, id := range holders[target] {
			if !ok || slices.Contains(accounts, id) {
				n++
			}
		}
		return n
	}
	counts := make(map[string]int, len(holders))
	for model := range holders {
		counts[model] = count(model, entries[model], model)
	}
	done := make(map[string]bool)
	for _, alias := range cfg.ModelMapping {
		if done[alias.Alias] {
			continue
		}
		done[alias.Alias] = true
		if target, err := s.resolve(alias.Model, antigravity.GenerationConfig{}); err == nil {
			counts[alias.Alias] = count(target.ID, target, alias.Alias)
		}
	}
	return counts
}

// AccountModels 返回账户最近一次读到的目录中的公开模型，Agent 模型按 public 合并档位
func (s *Service) AccountModels(id string) []antigravity.Model {
	s.mu.Lock()
	catalog := s.catalogs[id]
	s.mu.Unlock()
	return public(catalog)
}

// lowerTier 判断模型是否在 PREFER_LOWER_TIER_MODELS 中
func (s *Service) lowerTier(model antigravity.CatalogModel) bool {
	return listed(s.live.Load().PreferLowerTierModels, model)
}

// listed 判断模型是否在配置的模型 ID 列表中，按目录 ID 或去掉档位后缀的族 ID 匹配
func listed(models []string, model antigravity.CatalogModel) bool {
	family := model.ID
	for _, suffix := range tierSuffixes {
		if trimmed, ok := strings.CutSuffix(family, suffix); ok {
			family = trimmed
			break
		}
	}
	return slices.Contains(models, model.ID) || slices.Contains(models, family)
}
