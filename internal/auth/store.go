package auth

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"github.com/Mag1cFall/Antigravity2API/internal/antigravity"
	"github.com/Mag1cFall/Antigravity2API/internal/proxypool"
	"github.com/Mag1cFall/Antigravity2API/internal/robustio"
)

const (
	// accountFile 为账户资料文件名
	accountFile = "account.json"
	// tokenFile 为 OAuth token 文件名
	tokenFile = "token.json"
)

// Account 表示 auth/<ID>/account.json 中的一个账户，Device 为导入时生成的设备档案
type Account struct {
	ID       string             `json:"id"`
	Email    string             `json:"email"`
	Label    string             `json:"label,omitempty"`
	Proxy    string             `json:"proxy,omitempty"`
	Project  string             `json:"project"`
	Tier     string             `json:"tier"`
	PaidTier string             `json:"paid_tier,omitempty"`
	Region   string             `json:"region,omitempty"`
	Device   antigravity.Device `json:"device"`
	// AuthMethod 为账户认证方式，空与 personal_consumer 为个人账户，business_licensed_enterprise 为“Continue with Google Cloud”登录的企业账户
	AuthMethod string `json:"auth_method,omitempty"`
	// WIFProvider 为企业账户 WIF 登录的 provider 名，以 Google 账户登录的企业账户为空
	WIFProvider string `json:"wif_provider,omitempty"`
	Enabled     bool   `json:"enabled"`
	// DisabledReason 为服务按上游答复停用账户的原因，含上游说明；手动启用或停用时清空
	DisabledReason string `json:"disabled_reason,omitempty"`
	// Priority 为调度优先级，越大越先使用，默认 0
	Priority int       `json:"priority,omitempty"`
	AddedAt  time.Time `json:"added_at"`
	// AICredits 为真时额度用尽后继续以 Google One AI 积分生成
	AICredits bool `json:"ai_credits,omitempty"`
	// CreditBalance 为付费套餐的 Google One AI 积分余额，套餐没有该积分时为空
	CreditBalance string `json:"credit_balance,omitempty"`
	// CreditMinimum 为以积分生成所需的最低余额
	CreditMinimum string `json:"credit_minimum,omitempty"`
}

// Rank 返回账户套餐的等级：Ultra 为 3，Pro 为 2，Plus 为 1，其余为 0，有付费套餐时按付费套餐判断，与管理端套餐徽标一致
func (a Account) Rank() int {
	tier := strings.ToLower(cmp.Or(a.PaidTier, a.Tier))
	switch {
	case strings.Contains(tier, "ultra"):
		return 3
	case strings.Contains(tier, "pro"):
		return 2
	case strings.Contains(tier, "plus"):
		return 1
	}
	return 0
}

// Store 管理账户目录下各账户的资料与 token，proxy 为添加账户时读取邮箱所用的代理
type Store struct {
	dir      string
	proxy    antigravity.Proxy
	mu       sync.Mutex
	accounts map[string]Account
	tokens   map[string]*oauth2.Token
}

// Open 加载 dir 下各子目录的 account.json 与 token.json，目录不存在时返回空账户库
func Open(dir string, proxy antigravity.Proxy) (*Store, error) {
	store := &Store{dir: dir, proxy: proxy, accounts: make(map[string]Account), tokens: make(map[string]*oauth2.Token)}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		var account Account
		if err := readJSON(filepath.Join(dir, entry.Name(), accountFile), &account); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, err
		}
		var token oauth2.Token
		if err := readJSON(filepath.Join(dir, entry.Name(), tokenFile), &token); err != nil {
			return nil, err
		}
		if normalized, changed := account.Device.Normalize(account.Region); changed {
			account.Device = normalized
			if err := writeJSON(filepath.Join(dir, entry.Name(), accountFile), &account); err != nil {
				return nil, err
			}
		}
		store.accounts[account.ID] = account
		store.tokens[account.ID] = &token
	}
	return store, nil
}

// Sync 重新读取账户目录：加入其他进程写入的新账户，refresh token 与内存不同的账户换用目录中的资料与 token，移除目录已删除的账户，返回是否有变化
func (s *Store) Sync() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	seen := make(map[string]bool, len(entries))
	changed := false
	for _, entry := range entries {
		var account Account
		var token oauth2.Token
		if !entry.IsDir() || readJSON(filepath.Join(s.dir, entry.Name(), accountFile), &account) != nil {
			continue
		}
		seen[account.ID] = true
		if readJSON(filepath.Join(s.dir, entry.Name(), tokenFile), &token) != nil {
			continue
		}
		if current, ok := s.tokens[account.ID]; ok && current.RefreshToken == token.RefreshToken {
			continue
		}
		if normalized, changed := account.Device.Normalize(account.Region); changed {
			account.Device = normalized
			_ = writeJSON(filepath.Join(s.dir, entry.Name(), accountFile), &account)
		}
		s.accounts[account.ID], s.tokens[account.ID] = account, &token
		changed = true
	}
	for id := range s.accounts {
		if !seen[id] {
			delete(s.accounts, id)
			delete(s.tokens, id)
			changed = true
		}
	}
	return changed, nil
}

// Accounts 按添加时间返回全部账户的副本
func (s *Store) Accounts() []*Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	accounts := make([]*Account, 0, len(s.accounts))
	for _, account := range s.accounts {
		accounts = append(accounts, &account)
	}
	slices.SortFunc(accounts, func(a, b *Account) int {
		return cmp.Or(a.AddedAt.Compare(b.AddedAt), cmp.Compare(a.ID, b.ID))
	})
	return accounts
}

// Account 返回账户库中的账户副本，不存在时返回 false
func (s *Store) Account(id string) (Account, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	account, ok := s.accounts[id]
	return account, ok
}

// Save 原子写回 account.json
func (s *Store) Save(account *Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.save(account)
}

// save 在持有锁时原子写回 account.json
func (s *Store) save(account *Account) error {
	if err := writeJSON(filepath.Join(s.dir, account.ID, accountFile), account); err != nil {
		return err
	}
	s.accounts[account.ID] = *account
	return nil
}

// Update 以 change 修改仍在账户库中的账户，有变化时原子写回 account.json，返回修改后的账户与账户是否存在；已删除的账户不写入
func (s *Store) Update(id string, change func(*Account)) (Account, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	account, ok := s.accounts[id]
	if !ok {
		return Account{}, false, nil
	}
	updated := account
	change(&updated)
	if updated == account {
		return account, true, nil
	}
	if err := writeJSON(filepath.Join(s.dir, id, accountFile), &updated); err != nil {
		return account, true, err
	}
	s.accounts[id] = updated
	return updated, true, nil
}

// UpdateToken 原子写回仍在账户库中的账户的 token.json，账户已删除时不写入
func (s *Store) UpdateToken(id string, token *oauth2.Token) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.accounts[id]; !ok {
		return nil
	}
	return s.saveToken(id, token)
}

// saveToken 在持有锁时原子写回 token.json
func (s *Store) saveToken(id string, token *oauth2.Token) error {
	if err := writeJSON(filepath.Join(s.dir, id, tokenFile), token); err != nil {
		return err
	}
	s.tokens[id] = token
	return nil
}

// Enabled 报告账户是否仍在账户库中且启用
func (s *Store) Enabled(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.accounts[id].Enabled
}

// Token 返回账户最近保存的 token
func (s *Store) Token(id string) *oauth2.Token {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tokens[id]
}

// AddWithDevice 以个人账户登录得到的 token 写入账户，device 为登录开始时生成的设备档案，proxy 见 loginProxy
func (s *Store) AddWithDevice(ctx context.Context, token *oauth2.Token, device antigravity.Device, proxy string) (*Account, error) {
	via, bind := s.loginProxy(proxy)
	return s.add(ctx, token, identity{device: device}, via, bind)
}

// AddWIF 以企业 WIF 登录结果写入账户，记认证方式与 provider，proxy 见 loginProxy
func (s *Store) AddWIF(ctx context.Context, login *antigravity.WIFLogin, device antigravity.Device, proxy string) (*Account, error) {
	via, bind := s.loginProxy(proxy)
	return s.add(ctx, login.Token, identity{device: device, method: antigravity.AuthMethodEnterprise, provider: login.Provider}, via, bind)
}

// loginProxy 返回读取邮箱所用的代理与写入前对账户的修改：proxy 为本次登录指定的代理（URL 或 direct），非空时经它读取邮箱并绑定到账户，为空时用添加账户的代理且不改账户代理
func (s *Store) loginProxy(proxy string) (antigravity.Proxy, func(*Account)) {
	if proxy == "" {
		return s.proxy, func(*Account) {}
	}
	return proxypool.Fixed(proxy), func(account *Account) { account.Proxy = proxy }
}

// identity 为一次登录或导入的账户身份：email 为已知的邮箱，device 为登录时的设备档案，method 与 provider 为认证方式与 WIF provider
type identity struct {
	email    string
	device   antigravity.Device
	method   string
	provider string
}

// add 以邮箱为 ID 写入账户资料与 token，邮箱获取与已有账户合并规则见 docs/development.md「添加账户」
// 写入前调用 change 修改账户；from.device 带 installation_id 时补齐邮箱对应的用户名与目录，否则为新账户生成设备档案
func (s *Store) add(ctx context.Context, token *oauth2.Token, from identity, proxy antigravity.Proxy, change func(*Account)) (*Account, error) {
	email := cmp.Or(from.email, tokenEmail(token))
	if email == "" {
		source := antigravity.NewTokenSource(token, from.method, from.provider, proxy, func(refreshed *oauth2.Token) error {
			token = refreshed
			return nil
		})
		user, err := antigravity.NewClient("", source, antigravity.NewDevice(""), proxy).Userinfo(ctx)
		if err != nil {
			return nil, err
		}
		email = user.Email
	}
	profile := antigravity.NewDevice(email)
	if from.device.InstallationID != "" {
		profile = from.device.WithAccount(email)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	account := Account{ID: email, Email: email, Device: profile, Enabled: true, AddedAt: time.Now()}
	if existing, ok := s.accounts[email]; ok {
		account = existing
		if normalized, changed := account.Device.Normalize(account.Region); changed {
			account.Device = normalized
		}
		if s.tokens[email].RefreshToken != token.RefreshToken {
			account.Project = ""
		}
	}
	account.AuthMethod, account.WIFProvider = from.method, from.provider
	change(&account)
	if err := s.saveToken(email, token); err != nil {
		return nil, err
	}
	if err := s.save(&account); err != nil {
		return nil, err
	}
	return &account, nil
}

// tokenEmail 返回 token 响应中 id_token 载荷的邮箱，登录换取的 token 带 id_token，官方客户端保存的 token 没有
func tokenEmail(token *oauth2.Token) string {
	idToken, _ := token.Extra("id_token").(string)
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Email string `json:"email"`
	}
	json.Unmarshal(payload, &claims)
	return claims.Email
}

// Remove 删除账户目录
func (s *Store) Remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.RemoveAll(filepath.Join(s.dir, id)); err != nil {
		return err
	}
	delete(s.accounts, id)
	delete(s.tokens, id)
	return nil
}

// readJSON 读取并解码 JSON 文件
func readJSON(path string, out any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// writeJSON 先写同目录临时文件再替换目标，保证读者只看到完整文件
func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err := temp.Write(append(data, '\n')); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return robustio.Rename(temp.Name(), path)
}
