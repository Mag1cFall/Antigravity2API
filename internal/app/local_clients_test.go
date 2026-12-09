package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

// localClientsMux 以临时目录作用户主目录注册本机客户端配置接口
func localClientsMux(t *testing.T) (*http.ServeMux, string) {
	home := t.TempDir()
	mux := http.NewServeMux()
	localClients{home: func() (string, error) { return home, nil }}.register(mux)
	return mux, home
}

// localCall 从 remote 地址向接口发一个请求
func localCall(mux *http.ServeMux, method, target, body, remote string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, "http://127.0.0.1:8017"+target, strings.NewReader(body))
	request.RemoteAddr = remote
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	return response
}

// localStates 读取三个客户端的状态
func localStates(t *testing.T, mux *http.ServeMux) map[string]localClientState {
	response := localCall(mux, http.MethodGet, "/api/local-clients?origin=http://127.0.0.1:8017", "", "127.0.0.1:50000")
	var body struct {
		Clients []localClientState `json:"clients"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || response.Code != http.StatusOK {
		t.Fatalf("list = %d %s", response.Code, response.Body)
	}
	states := map[string]localClientState{}
	for _, client := range body.Clients {
		states[client.ID] = client
	}
	return states
}

const claudeBody = `{"content":{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:8017","ANTHROPIC_AUTH_TOKEN":"sk-test"}}}`

// TestLocalClientWriteKeepsOtherKeys 验证写入 Claude Code 配置只改 env 中自己的变量：其余顶层键、env 里的其他变量与键的顺序保持不变，原文件备份在同目录
func TestLocalClientWriteKeepsOtherKeys(t *testing.T) {
	mux, home := localClientsMux(t)
	path := filepath.Join(home, ".claude", "settings.json")
	original := "{\n  \"permissions\": {\"allow\": [\"Bash(ls:*)\"]},\n  \"env\": {\"FOO\": \"1\", \"ANTHROPIC_BASE_URL\": \"https://elsewhere.example\"},\n  \"model\": \"opus\"\n}\n"
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte(original), 0o600)
	if response := localCall(mux, http.MethodPost, "/api/local-clients/claude-code", claudeBody, "127.0.0.1:50000"); response.Code != http.StatusOK {
		t.Fatalf("write = %d %s", response.Code, response.Body)
	}
	written, _ := os.ReadFile(path)
	var settings struct {
		Permissions struct {
			Allow []string `json:"allow"`
		} `json:"permissions"`
		Env   map[string]string `json:"env"`
		Model string            `json:"model"`
	}
	if err := json.Unmarshal(written, &settings); err != nil {
		t.Fatalf("%s: %v", written, err)
	}
	if settings.Env["ANTHROPIC_BASE_URL"] != "http://127.0.0.1:8017" || settings.Env["ANTHROPIC_AUTH_TOKEN"] != "sk-test" || settings.Env["FOO"] != "1" || settings.Model != "opus" || len(settings.Permissions.Allow) != 1 {
		t.Errorf("settings = %s", written)
	}
	if text := string(written); !(strings.Index(text, `"permissions"`) < strings.Index(text, `"env"`) && strings.Index(text, `"env"`) < strings.Index(text, `"model"`) && strings.Index(text, `"FOO"`) < strings.Index(text, `"ANTHROPIC_BASE_URL"`)) {
		t.Errorf("key order changed: %s", written)
	}
	if backup, _ := os.ReadFile(path + localBackupSuffix); string(backup) != original {
		t.Errorf("backup = %q", backup)
	}
}

// TestLocalClientDetect 验证检测区分没有配置、指向别处与指向本服务三种状态，并报告能否还原
func TestLocalClientDetect(t *testing.T) {
	mux, home := localClientsMux(t)
	if state := localStates(t, mux)["claude-code"]; state.State != "none" || state.Installed || state.Backup {
		t.Errorf("empty home = %+v", state)
	}
	path := filepath.Join(home, ".claude", "settings.json")
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte(`{"env":{"ANTHROPIC_BASE_URL":"https://elsewhere.example"}}`), 0o600)
	if state := localStates(t, mux)["claude-code"]; state.State != "other" || !state.Installed || state.Path != path {
		t.Errorf("other target = %+v", state)
	}
	localCall(mux, http.MethodPost, "/api/local-clients/claude-code", claudeBody, "127.0.0.1:50000")
	localCall(mux, http.MethodPost, "/api/local-clients/codex", `{"model":"gemini-4-carbon","context_window":1048576,"base_url":"http://127.0.0.1:8017/v1","key":"sk-test"}`, "127.0.0.1:50000")
	localCall(mux, http.MethodPost, "/api/local-clients/opencode", `{"content":{"provider":{"antigravity2api":{"name":"Antigravity2API","options":{"baseURL":"http://127.0.0.1:8017/v1"}}},"model":"antigravity2api/gemini-4-carbon"}}`, "127.0.0.1:50000")
	for id, state := range localStates(t, mux) {
		if state.State != "synced" || !state.Backup {
			t.Errorf("%s after write = %+v", id, state)
		}
	}
}

// TestLocalClientRestore 验证还原把配置恢复为写入前的字节并移走备份，多次写入后仍还原到最早的原文件；原先没有配置文件时还原为删除写入的文件
func TestLocalClientRestore(t *testing.T) {
	mux, home := localClientsMux(t)
	path := filepath.Join(home, ".claude", "settings.json")
	original := "{\"env\":{\"FOO\":\"1\"}}\n"
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte(original), 0o600)
	localCall(mux, http.MethodPost, "/api/local-clients/claude-code", claudeBody, "127.0.0.1:50000")
	localCall(mux, http.MethodPost, "/api/local-clients/claude-code", claudeBody, "127.0.0.1:50000")
	if response := localCall(mux, http.MethodDelete, "/api/local-clients/claude-code", "", "127.0.0.1:50000"); response.Code != http.StatusOK {
		t.Fatalf("restore = %d %s", response.Code, response.Body)
	}
	if restored, _ := os.ReadFile(path); string(restored) != original {
		t.Errorf("restored = %q", restored)
	}
	if _, err := os.Stat(path + localBackupSuffix); err == nil {
		t.Error("backup left behind")
	}
	if response := localCall(mux, http.MethodDelete, "/api/local-clients/claude-code", "", "127.0.0.1:50000"); response.Code != http.StatusNotFound {
		t.Errorf("restore without backup = %d", response.Code)
	}

	created := filepath.Join(home, ".config", "opencode", "opencode.json")
	localCall(mux, http.MethodPost, "/api/local-clients/opencode", `{"content":{"model":"antigravity2api/m"}}`, "127.0.0.1:50000")
	if _, err := os.Stat(created); err != nil {
		t.Fatalf("opencode config not written: %v", err)
	}
	localCall(mux, http.MethodDelete, "/api/local-clients/opencode", "", "127.0.0.1:50000")
	entries, _ := os.ReadDir(filepath.Dir(created))
	if len(entries) != 0 {
		t.Errorf("files left after restoring a config that did not exist: %v", entries)
	}
}

// TestLocalClientRestoreKeepsLaterChanges 验证还原只撤销本服务写入的键：写入之后客户端与用户往配置文件里加的内容保留，本服务的键恢复为写入前的值，写入前没有的键删除
func TestLocalClientRestoreKeepsLaterChanges(t *testing.T) {
	mux, home := localClientsMux(t)
	restore := func(client string) {
		t.Helper()
		if response := localCall(mux, http.MethodDelete, "/api/local-clients/"+client, "", "127.0.0.1:50000"); response.Code != http.StatusOK {
			t.Fatalf("restore %s = %d %s", client, response.Code, response.Body)
		}
	}

	codex := filepath.Join(home, ".codex", "config.toml")
	os.MkdirAll(filepath.Dir(codex), 0o700)
	os.WriteFile(codex, []byte("# my settings\nmodel = \"gpt-5\"\napproval_policy = \"on-request\"\n\n[mcp_servers.docs]\ncommand = \"npx\"\n"), 0o600)
	localCall(mux, http.MethodPost, "/api/local-clients/codex", `{"model":"gemini-4-carbon","context_window":1048576,"base_url":"http://127.0.0.1:8017/v1","key":"sk-test"}`, "127.0.0.1:50000")
	written, _ := os.ReadFile(codex)
	later := "\n[projects.\"/work/app\"]\ntrust_level = \"trusted\"\n\n[mcp_servers.search]\ncommand = \"uvx\"\n"
	os.WriteFile(codex, append(written, later...), 0o600)
	restore("codex")
	restored, _ := os.ReadFile(codex)
	if want := "# my settings\nmodel = \"gpt-5\"\napproval_policy = \"on-request\"\n\n[mcp_servers.docs]\ncommand = \"npx\"\n" + later; string(restored) != want {
		t.Errorf("codex restored =\n%s\nwant\n%s", restored, want)
	}

	claude := filepath.Join(home, ".claude", "settings.json")
	os.MkdirAll(filepath.Dir(claude), 0o700)
	os.WriteFile(claude, []byte(`{"env":{"FOO":"1","ANTHROPIC_BASE_URL":"https://elsewhere.example"},"model":"opus"}`), 0o600)
	localCall(mux, http.MethodPost, "/api/local-clients/claude-code", claudeBody, "127.0.0.1:50000")
	var settings map[string]any
	written, _ = os.ReadFile(claude)
	json.Unmarshal(written, &settings)
	settings["permissions"] = map[string]any{"allow": []string{"Bash(ls:*)"}}
	settings["env"].(map[string]any)["BAR"] = "2"
	changed, _ := json.Marshal(settings)
	os.WriteFile(claude, changed, 0o600)
	restore("claude-code")
	settings = nil
	restored, _ = os.ReadFile(claude)
	json.Unmarshal(restored, &settings)
	env, _ := settings["env"].(map[string]any)
	if settings["permissions"] == nil || settings["model"] != "opus" || env["BAR"] != "2" || env["FOO"] != "1" || env["ANTHROPIC_BASE_URL"] != "https://elsewhere.example" || len(env) != 3 {
		t.Errorf("claude restored = %s", restored)
	}

	opencode := filepath.Join(home, ".config", "opencode", "opencode.json")
	localCall(mux, http.MethodPost, "/api/local-clients/opencode", `{"content":{"provider":{"antigravity2api":{"name":"Antigravity2API"}},"model":"antigravity2api/m"}}`, "127.0.0.1:50000")
	settings = nil
	written, _ = os.ReadFile(opencode)
	json.Unmarshal(written, &settings)
	settings["theme"] = "dark"
	settings["provider"].(map[string]any)["other"] = map[string]any{"name": "Other"}
	changed, _ = json.Marshal(settings)
	os.WriteFile(opencode, changed, 0o600)
	restore("opencode")
	settings = nil
	restored, _ = os.ReadFile(opencode)
	json.Unmarshal(restored, &settings)
	provider, _ := settings["provider"].(map[string]any)
	if settings["theme"] != "dark" || provider["other"] == nil || len(provider) != 1 || len(settings) != 2 {
		t.Errorf("opencode restored = %s", restored)
	}
	if state := localStates(t, mux); state["codex"].Backup || state["claude-code"].Backup || state["opencode"].Backup {
		t.Errorf("backup still reported after restore: %+v", state)
	}
}

// TestLocalClientSymlink 验证配置文件是符号链接时写入与还原都作用在链接指向的文件上，链接仍是链接
func TestLocalClientSymlink(t *testing.T) {
	mux, home := localClientsMux(t)
	target := filepath.Join(t.TempDir(), "settings.json")
	original := "{\"env\":{\"FOO\":\"1\"}}\n"
	os.WriteFile(target, []byte(original), 0o600)
	link := filepath.Join(home, ".claude", "settings.json")
	os.MkdirAll(filepath.Dir(link), 0o700)
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("当前环境不能创建符号链接: %v", err)
	}
	linked := func(step string) {
		t.Helper()
		if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("%s: link replaced by a regular file (%v, %v)", step, info, err)
		}
	}
	if response := localCall(mux, http.MethodPost, "/api/local-clients/claude-code", claudeBody, "127.0.0.1:50000"); response.Code != http.StatusOK {
		t.Fatalf("write = %d %s", response.Code, response.Body)
	}
	linked("write")
	if written, _ := os.ReadFile(target); !strings.Contains(string(written), `"ANTHROPIC_BASE_URL": "http://127.0.0.1:8017"`) {
		t.Errorf("target after write = %s", written)
	}
	if state := localStates(t, mux)["claude-code"]; state.State != "synced" || !state.Backup {
		t.Errorf("state after write = %+v", state)
	}
	if response := localCall(mux, http.MethodDelete, "/api/local-clients/claude-code", "", "127.0.0.1:50000"); response.Code != http.StatusOK {
		t.Fatalf("restore = %d %s", response.Code, response.Body)
	}
	linked("restore")
	if restored, _ := os.ReadFile(target); string(restored) != original {
		t.Errorf("target after restore = %q", restored)
	}
}

// TestLocalClientCodexPartialMerge 验证写入 Codex 的 config.toml 只替换 model、model_provider、model_context_window 与自己的 provider 表：注释、其他顶层键与其他表逐字保留，重复写入不产生第二张表
func TestLocalClientCodexPartialMerge(t *testing.T) {
	mux, home := localClientsMux(t)
	path := filepath.Join(home, ".codex", "config.toml")
	original := "# my settings\nmodel = \"gpt-5\"\napproval_policy = \"on-request\"\n\n[model_providers.other]\nname = \"Other\"\nbase_url = \"https://other.example/v1\"\n\n[mcp_servers.docs]\ncommand = \"npx\"\n"
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte(original), 0o600)
	body := `{"model":"gemini-4-carbon","context_window":1048576,"base_url":"http://127.0.0.1:8017/v1","key":"sk-test"}`
	for range 2 {
		if response := localCall(mux, http.MethodPost, "/api/local-clients/codex", body, "127.0.0.1:50000"); response.Code != http.StatusOK {
			t.Fatalf("write = %d %s", response.Code, response.Body)
		}
	}
	written, _ := os.ReadFile(path)
	text := string(written)
	for _, kept := range []string{"# my settings\n", "approval_policy = \"on-request\"\n", "[model_providers.other]\nname = \"Other\"\nbase_url = \"https://other.example/v1\"\n", "[mcp_servers.docs]\ncommand = \"npx\"\n"} {
		if !strings.Contains(text, kept) {
			t.Errorf("lost %q in:\n%s", kept, text)
		}
	}
	for _, want := range []string{"model = \"gemini-4-carbon\"\n", "model_provider = \"antigravity2api\"\n", "model_context_window = 1048576\n", "[model_providers.antigravity2api]\nname = \"Antigravity2API\"\nbase_url = \"http://127.0.0.1:8017/v1\"\nexperimental_bearer_token = \"sk-test\"\nwire_api = \"responses\"\n"} {
		if strings.Count(text, want) != 1 {
			t.Errorf("%q appears %d times in:\n%s", want, strings.Count(text, want), text)
		}
	}
	if strings.Contains(text, "gpt-5") || strings.Index(text, "model_provider = ") > strings.Index(text, "[model_providers.other]") {
		t.Errorf("top-level keys not replaced before the first table:\n%s", text)
	}
}

// TestLocalClientCodexValidTOML 验证写入后的 config.toml 仍能被 TOML 解析器读取：顶层的 model、model_provider 与 model_context_window 是本服务的值且只出现一次，其余顶层键与各表不变
func TestLocalClientCodexValidTOML(t *testing.T) {
	for name, original := range map[string]string{
		"quoted keys":           "\"model\" = \"gpt-5\"\n'model_provider' = \"openai\"\napproval_policy = \"on-request\"\n\n[mcp_servers.docs]\ncommand = \"npx\"\n",
		"same key in a table":   "approval_policy = \"on-request\"\n\n[profiles.fast]\nmodel = \"gpt-5-mini\"\nmodel_provider = \"openai\"\nmodel_context_window = 1000\n",
		"file ends with tables": "[mcp_servers.docs]\ncommand = \"npx\"\n\n[projects.\"/work/app\"]\ntrust_level = \"trusted\"",
		"own provider table":    "model = \"gpt-5\"\n\n[model_providers.antigravity2api]\nname = \"mine\"\nbase_url = \"http://127.0.0.1:1/v1\"\n\n[model_providers.other]\nname = \"Other\"\n",
	} {
		mux, home := localClientsMux(t)
		path := filepath.Join(home, ".codex", "config.toml")
		os.MkdirAll(filepath.Dir(path), 0o700)
		os.WriteFile(path, []byte(original), 0o600)
		if response := localCall(mux, http.MethodPost, "/api/local-clients/codex", `{"model":"gemini-4-carbon","context_window":1048576,"base_url":"http://127.0.0.1:8017/v1","key":"sk-test"}`, "127.0.0.1:50000"); response.Code != http.StatusOK {
			t.Fatalf("%s: write = %d %s", name, response.Code, response.Body)
		}
		written, _ := os.ReadFile(path)
		var before, after map[string]any
		if err := toml.Unmarshal([]byte(original), &before); err != nil {
			t.Fatalf("%s: fixture: %v", name, err)
		}
		if err := toml.Unmarshal(written, &after); err != nil {
			t.Fatalf("%s: written file is not valid TOML: %v\n%s", name, err, written)
		}
		provider, _ := after["model_providers"].(map[string]any)[localProvider].(map[string]any)
		if after["model"] != "gemini-4-carbon" || after["model_provider"] != localProvider || after["model_context_window"] != int64(1048576) || provider["base_url"] != "http://127.0.0.1:8017/v1" || provider["experimental_bearer_token"] != "sk-test" {
			t.Errorf("%s: own keys = %v %v %v %v in\n%s", name, after["model"], after["model_provider"], after["model_context_window"], provider, written)
		}
		for _, key := range []string{"model", "model_provider", "model_context_window"} {
			delete(before, key)
			delete(after, key)
		}
		delete(after["model_providers"].(map[string]any), localProvider)
		if providers, ok := before["model_providers"].(map[string]any); ok {
			delete(providers, localProvider)
		} else {
			delete(after, "model_providers")
		}
		if !reflect.DeepEqual(before, after) {
			t.Errorf("%s: other keys changed:\nbefore %v\nafter  %v", name, before, after)
		}
	}
}

// TestLocalClientCodexUnmergeable 验证 model_providers 写成内联表或点分键的 config.toml 不合并：返回写明原因的错误，文件不动
func TestLocalClientCodexUnmergeable(t *testing.T) {
	for _, original := range []string{
		"model = \"gpt-5\"\nmodel_providers = { other = { name = \"Other\" } }\n",
		"model_providers.other.name = \"Other\"\n",
	} {
		mux, home := localClientsMux(t)
		path := filepath.Join(home, ".codex", "config.toml")
		os.MkdirAll(filepath.Dir(path), 0o700)
		os.WriteFile(path, []byte(original), 0o600)
		response := localCall(mux, http.MethodPost, "/api/local-clients/codex", `{"model":"gemini-4-carbon","context_window":1048576,"base_url":"http://127.0.0.1:8017/v1","key":"sk-test"}`, "127.0.0.1:50000")
		if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), "config_unreadable") {
			t.Errorf("write over %q = %d %s", original, response.Code, response.Body)
		}
		if kept, _ := os.ReadFile(path); string(kept) != original {
			t.Errorf("file changed to %q", kept)
		}
		if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
			t.Errorf("files left beside the config: %v", entries)
		}
	}
}

// TestLocalClientDetectComparesAddress 验证检测以配置里的服务地址判断：提供商名字是本服务但地址是别的端口时为 other，地址是本服务时为 synced
func TestLocalClientDetectComparesAddress(t *testing.T) {
	mux, home := localClientsMux(t)
	codex := filepath.Join(home, ".codex", "config.toml")
	opencode := filepath.Join(home, ".config", "opencode", "opencode.json")
	os.MkdirAll(filepath.Dir(codex), 0o700)
	os.MkdirAll(filepath.Dir(opencode), 0o700)
	for address, want := range map[string]string{"http://127.0.0.1:9999/v1": "other", "http://127.0.0.1:8017/v1": "synced"} {
		os.WriteFile(codex, []byte("model = \"m\"\nmodel_provider = \"antigravity2api\"\n\n[model_providers.other]\nbase_url = \"http://127.0.0.1:8017/v1\"\n\n[model_providers.antigravity2api]\nname = \"Antigravity2API\"\nbase_url = \""+address+"\"\n"), 0o600)
		os.WriteFile(opencode, []byte(`{"model":"antigravity2api/m","provider":{"antigravity2api":{"options":{"baseURL":"`+address+`"}}}}`), 0o600)
		states := localStates(t, mux)
		if states["codex"].State != want || states["opencode"].State != want {
			t.Errorf("%s: codex = %s, opencode = %s, want %s", address, states["codex"].State, states["opencode"].State, want)
		}
	}
}

// TestLocalClientOpenCodeJSONC 验证 OpenCode 在用 opencode.jsonc 时检测、写入、备份与还原都作用在这份文件上，不另写 opencode.json；带注释的 opencode.jsonc 能检测、不合并，返回写明原因的错误且文件不动
func TestLocalClientOpenCodeJSONC(t *testing.T) {
	mux, home := localClientsMux(t)
	directory := filepath.Join(home, ".config", "opencode")
	path := filepath.Join(directory, "opencode.jsonc")
	os.MkdirAll(directory, 0o700)
	body := `{"content":{"provider":{"antigravity2api":{"options":{"baseURL":"http://127.0.0.1:8017/v1"}}},"model":"antigravity2api/m"}}`
	names := func() string {
		entries, _ := os.ReadDir(directory)
		var list []string
		for _, entry := range entries {
			list = append(list, entry.Name())
		}
		return strings.Join(list, " ")
	}

	commented := "{\n  // my provider\n  \"model\": \"antigravity2api/m\", /* default */\n  \"provider\": {\"antigravity2api\": {\"options\": {\"baseURL\": \"http://127.0.0.1:8017/v1\",},},},\n}\n"
	os.WriteFile(path, []byte(commented), 0o600)
	if state := localStates(t, mux)["opencode"]; state.Path != path || state.State != "synced" {
		t.Errorf("commented jsonc state = %+v", state)
	}
	response := localCall(mux, http.MethodPost, "/api/local-clients/opencode", body, "127.0.0.1:50000")
	if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), "opencode.jsonc") {
		t.Errorf("write over commented jsonc = %d %s", response.Code, response.Body)
	}
	if kept, _ := os.ReadFile(path); string(kept) != commented || names() != "opencode.jsonc" {
		t.Errorf("commented jsonc changed: %q, files: %s", kept, names())
	}

	plain := "{\"theme\":\"dark\"}\n"
	os.WriteFile(path, []byte(plain), 0o600)
	if response := localCall(mux, http.MethodPost, "/api/local-clients/opencode", body, "127.0.0.1:50000"); response.Code != http.StatusOK {
		t.Fatalf("write = %d %s", response.Code, response.Body)
	}
	if written, _ := os.ReadFile(path); !strings.Contains(string(written), `"model": "antigravity2api/m"`) || !strings.Contains(string(written), `"theme": "dark"`) {
		t.Errorf("jsonc after write = %s", written)
	}
	if backup, _ := os.ReadFile(path + localBackupSuffix); string(backup) != plain || strings.Contains(names(), "opencode.json ") {
		t.Errorf("backup = %q, files: %s", backup, names())
	}
	if state := localStates(t, mux)["opencode"]; state.Path != path || state.State != "synced" || !state.Backup {
		t.Errorf("state after write = %+v", state)
	}
	localCall(mux, http.MethodDelete, "/api/local-clients/opencode", "", "127.0.0.1:50000")
	if restored, _ := os.ReadFile(path); string(restored) != plain || names() != "opencode.jsonc" {
		t.Errorf("after restore: %q, files: %s", restored, names())
	}
}

// TestLocalClientLoopbackOnly 验证读取、写入与还原只接受回环地址的请求，其余返回 403 且不写文件
func TestLocalClientLoopbackOnly(t *testing.T) {
	mux, home := localClientsMux(t)
	for _, call := range [][3]string{
		{http.MethodGet, "/api/local-clients", ""},
		{http.MethodPost, "/api/local-clients/claude-code", claudeBody},
		{http.MethodDelete, "/api/local-clients/claude-code", ""},
	} {
		if response := localCall(mux, call[0], call[1], call[2], "203.0.113.5:50000"); response.Code != http.StatusForbidden {
			t.Errorf("%s %s from a remote address = %d", call[0], call[1], response.Code)
		}
	}
	if entries, _ := os.ReadDir(home); len(entries) != 0 {
		t.Errorf("remote request wrote %v", entries)
	}
}
