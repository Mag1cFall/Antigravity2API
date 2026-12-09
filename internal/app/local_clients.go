package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Mag1cFall/Antigravity2API/internal/robustio"
)

const (
	// localProvider 是写入 Codex 与 OpenCode 配置的 provider 标识
	localProvider = "antigravity2api"
	// localBackupSuffix 是写入前原配置文件的备份后缀
	localBackupSuffix = ".antigravity2api.bak"
	// localRecordSuffix 是写入记录文件的后缀，记录存在即可以还原
	localRecordSuffix = ".antigravity2api.undo"
)

// localRecord 是写入留下的记录：created 表示写入前没有配置文件，keys 为 JSON 配置中本服务写过的成员路径（一层或两层）
type localRecord struct {
	Created bool       `json:"created"`
	Keys    [][]string `json:"keys"`
}

// readLocalRecord 读取 file 的写入记录，没有记录时返回 false
func readLocalRecord(file string) (localRecord, bool) {
	var record localRecord
	data, err := os.ReadFile(file + localRecordSuffix)
	if err != nil {
		return record, false
	}
	json.Unmarshal(data, &record)
	return record, true
}

// realPath 返回 path 解析符号链接后的真实文件，文件不存在时为 path 本身
func realPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

// localClientFiles 是可写入的本机客户端与它在用户主目录下的配置文件
var localClientFiles = map[string]string{
	"claude-code": ".claude/settings.json",
	"codex":       ".codex/config.toml",
	"opencode":    ".config/opencode/opencode.json",
}

// localClients 读写本机客户端的配置文件，home 返回用户主目录
type localClients struct {
	home func() (string, error)
}

// localClientState 是一个本机客户端的配置状态：state 为 synced（指向 origin）、other（指向别处）或 none（没有配置），backup 表示可以还原
type localClientState struct {
	ID        string `json:"id"`
	Path      string `json:"path"`
	Installed bool   `json:"installed"`
	State     string `json:"state"`
	Backup    bool   `json:"backup"`
}

// localClientRequest 是写入请求：content 为合并进 JSON 配置的对象（Claude Code、OpenCode），其余字段用于 Codex
type localClientRequest struct {
	Content       json.RawMessage `json:"content"`
	Model         string          `json:"model"`
	ContextWindow int64           `json:"context_window"`
	BaseURL       string          `json:"base_url"`
	Key           string          `json:"key"`
}

// register 注册本机客户端配置接口，只接受回环地址的请求，其余返回 403
func (c localClients) register(mux *http.ServeMux) {
	guard := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !loopback(r) {
				writeError(w, http.StatusForbidden, "local_only", "本机客户端配置只能在运行服务的电脑上读写")
				return
			}
			next(w, r)
		}
	}
	mux.HandleFunc("GET /api/local-clients", guard(c.list))
	mux.HandleFunc("POST /api/local-clients/{client}", guard(c.write))
	mux.HandleFunc("DELETE /api/local-clients/{client}", guard(c.restore))
}

// path 返回客户端配置文件的绝对路径，未知客户端返回 false；OpenCode 目录里有 opencode.jsonc 时为这份文件
func (c localClients) path(client string) (string, bool, error) {
	relative, ok := localClientFiles[client]
	if !ok {
		return "", false, nil
	}
	home, err := c.home()
	if err != nil {
		return "", true, err
	}
	path := filepath.Join(home, filepath.FromSlash(relative))
	if client == "opencode" {
		if _, err := os.Stat(path + "c"); err == nil {
			path += "c"
		}
	}
	return path, true, nil
}

// list 返回三个客户端的配置状态，origin 查询参数为本服务的地址
func (c localClients) list(w http.ResponseWriter, r *http.Request) {
	origin := r.URL.Query().Get("origin")
	states := make([]localClientState, 0, len(localClientFiles))
	for _, id := range []string{"claude-code", "codex", "opencode"} {
		path, _, err := c.path(id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "home_failed", err.Error())
			return
		}
		state := localClientState{ID: id, Path: path, State: "none"}
		if _, err := os.Stat(filepath.Dir(path)); err == nil {
			state.Installed = true
		}
		if data, err := os.ReadFile(path); err == nil {
			state.State = localClientTarget(id, data, origin)
		}
		_, state.Backup = readLocalRecord(realPath(path))
		states = append(states, state)
	}
	writeJSON(w, http.StatusOK, map[string]any{"clients": states})
}

// pointsTo 报告 address 是 origin 或它之下的路径
func pointsTo(address, origin string) bool {
	origin = strings.TrimRight(origin, "/")
	return origin != "" && (address == origin || strings.HasPrefix(address, origin+"/"))
}

// stripJSONC 去掉 JSONC 中的注释与对象、数组末尾的逗号，字符串内容不动
func stripJSONC(data []byte) []byte {
	var plain []byte
	for index := 0; index < len(data); index++ {
		switch char := data[index]; {
		case char == '"':
			end := index + 1
			for end < len(data) && data[end] != '"' {
				if data[end] == '\\' {
					end++
				}
				end++
			}
			plain = append(plain, data[index:min(end+1, len(data))]...)
			index = end
		case char == '/' && index+1 < len(data) && data[index+1] == '/':
			for index < len(data) && data[index] != '\n' {
				index++
			}
			index--
		case char == '/' && index+1 < len(data) && data[index+1] == '*':
			end := bytes.Index(data[index+2:], []byte("*/"))
			if end < 0 {
				return plain
			}
			index += end + 3
		case char == '}' || char == ']':
			if trimmed := bytes.TrimRight(plain, " \t\r\n"); bytes.HasSuffix(trimmed, []byte(",")) {
				plain = trimmed[:len(trimmed)-1]
			}
			plain = append(plain, char)
		default:
			plain = append(plain, char)
		}
	}
	return plain
}

// localClientTarget 判断配置指向本服务（synced，Codex 与 OpenCode 另要求 provider 的地址是 origin）、别处（other）还是没有配置（none）
func localClientTarget(client string, data []byte, origin string) string {
	target := ""
	switch client {
	case "claude-code":
		var settings struct {
			Env map[string]any `json:"env"`
		}
		json.Unmarshal(data, &settings)
		target, _ = settings.Env["ANTHROPIC_BASE_URL"].(string)
		if target != "" && strings.TrimRight(target, "/") == strings.TrimRight(origin, "/") {
			return "synced"
		}
	case "codex":
		preamble := tomlPreamble(data)
		if match := tomlKeyPattern("model_provider").FindSubmatch(preamble); match != nil {
			target = strings.Trim(string(match[1]), `"'`)
		}
		tables := string(data[len(preamble):])
		if start, end := providerTableRange(tables); target == localProvider && start >= 0 {
			if match := tomlKeyPattern("base_url").FindStringSubmatch(tables[start:end]); match != nil && pointsTo(strings.Trim(match[1], `"'`), origin) {
				return "synced"
			}
		}
	case "opencode":
		var config struct {
			Model    string `json:"model"`
			Provider map[string]struct {
				Options struct {
					BaseURL string `json:"baseURL"`
				} `json:"options"`
			} `json:"provider"`
		}
		json.Unmarshal(stripJSONC(data), &config)
		target = config.Model
		if strings.HasPrefix(target, localProvider+"/") && pointsTo(config.Provider[localProvider].Options.BaseURL, origin) {
			return "synced"
		}
	}
	if target != "" {
		return "other"
	}
	return "none"
}

// write 把本服务的接入配置合并进客户端配置文件：只改自己负责的键，写入前把原文件备份到同目录并记下写过的键，已有备份时保留最早的那份；配置文件是符号链接时读写它指向的文件
func (c localClients) write(w http.ResponseWriter, r *http.Request) {
	client := r.PathValue("client")
	path, known, err := c.path(client)
	if !known {
		writeError(w, http.StatusNotFound, "unknown_client", "不支持的客户端: "+client)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "home_failed", err.Error())
		return
	}
	var request localClientRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	file := realPath(path)
	original, err := os.ReadFile(file)
	missing := errors.Is(err, fs.ErrNotExist)
	if err != nil && !missing {
		writeError(w, http.StatusInternalServerError, "read_failed", err.Error())
		return
	}
	var merged []byte
	if client == "codex" {
		merged, err = mergeCodexConfig(original, request)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, "config_unreadable", fmt.Sprintf("%s 无法合并，文件没有改动: %v", path, err))
			return
		}
	} else {
		merged, err = mergeJSONConfig(original, request.Content)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, "config_unreadable", fmt.Sprintf("%s 不是可以合并的 JSON，文件没有改动: %v", path, err))
			return
		}
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		writeError(w, http.StatusInternalServerError, "write_failed", err.Error())
		return
	}
	record, recorded := readLocalRecord(file)
	err = nil
	if !recorded {
		record.Created = missing
		if !missing {
			err = replaceFile(file+localBackupSuffix, original)
		}
	}
	if client != "codex" {
		for _, written := range patchPaths(request.Content) {
			if !slices.ContainsFunc(record.Keys, func(known []string) bool { return slices.Equal(known, written) }) {
				record.Keys = append(record.Keys, written)
			}
		}
	}
	if err == nil {
		encoded, _ := json.Marshal(record)
		err = replaceFile(file+localRecordSuffix, encoded)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "backup_failed", err.Error())
		return
	}
	if err := replaceFile(file, merged); err != nil {
		writeError(w, http.StatusInternalServerError, "write_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": path})
}

// restore 撤销本服务的写入：写过的键恢复为备份里的值，备份里没有的删除，文件的其余内容保持不变；写入前没有配置文件且撤销后没有内容时删除文件
func (c localClients) restore(w http.ResponseWriter, r *http.Request) {
	client := r.PathValue("client")
	path, known, err := c.path(client)
	if !known {
		writeError(w, http.StatusNotFound, "unknown_client", "不支持的客户端: "+client)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "home_failed", err.Error())
		return
	}
	file := realPath(path)
	record, recorded := readLocalRecord(file)
	if !recorded {
		writeError(w, http.StatusNotFound, "no_backup", "没有可以还原的备份")
		return
	}
	current, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		writeError(w, http.StatusInternalServerError, "read_failed", err.Error())
		return
	}
	backup, _ := os.ReadFile(file + localBackupSuffix)
	var restored []byte
	if client == "codex" {
		restored = revertCodexConfig(current, backup)
	} else {
		restored, err = revertJSONConfig(current, backup, record.Keys)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, "config_unreadable", fmt.Sprintf("%s 不是可以合并的 JSON，文件没有改动: %v", path, err))
			return
		}
	}
	if record.Created && len(bytes.TrimSpace(restored)) == 0 {
		err = os.Remove(file)
	} else {
		err = replaceFile(file, restored)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		writeError(w, http.StatusInternalServerError, "restore_failed", err.Error())
		return
	}
	os.Remove(file + localBackupSuffix)
	os.Remove(file + localRecordSuffix)
	writeJSON(w, http.StatusOK, map[string]any{"path": path})
}

// replaceFile 把 data 写到同目录的临时文件后替换 path
func replaceFile(path string, data []byte) error {
	temp := path + ".antigravity2api.tmp"
	if err := os.WriteFile(temp, data, 0o600); err != nil {
		return err
	}
	return robustio.Rename(temp, path)
}

// jsonMember 是 JSON 对象中按原顺序保存的一个成员
type jsonMember struct {
	key   string
	value json.RawMessage
}

// parseJSONObject 按原顺序读出 JSON 对象的成员，空内容为空对象
func parseJSONObject(data []byte) ([]jsonMember, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, errors.New("顶层不是 JSON 对象")
	}
	var members []jsonMember
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key, _ := token.(string)
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		members = append(members, jsonMember{key: key, value: value})
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	return members, nil
}

// encodeJSONObject 按成员顺序写出 JSON 对象
func encodeJSONObject(members []jsonMember) json.RawMessage {
	var buffer bytes.Buffer
	buffer.WriteByte('{')
	for index, member := range members {
		if index > 0 {
			buffer.WriteByte(',')
		}
		key, _ := json.Marshal(member.key)
		buffer.Write(key)
		buffer.WriteByte(':')
		buffer.Write(member.value)
	}
	buffer.WriteByte('}')
	return buffer.Bytes()
}

// setJSONMember 替换同名成员的值，没有时追加在末尾
func setJSONMember(members []jsonMember, key string, value json.RawMessage) []jsonMember {
	for index := range members {
		if members[index].key == key {
			members[index].value = value
			return members
		}
	}
	return append(members, jsonMember{key: key, value: value})
}

// mergeJSONConfig 把 patch 合并进 JSON 配置：patch 的顶层成员逐个写入，值为对象且原配置同名成员也是对象时只替换其中出现的成员，其余成员与顺序保持不变
func mergeJSONConfig(original []byte, patch json.RawMessage) ([]byte, error) {
	members, err := parseJSONObject(original)
	if err != nil {
		return nil, err
	}
	changes, err := parseJSONObject(patch)
	if err != nil {
		return nil, fmt.Errorf("content: %w", err)
	}
	for _, change := range changes {
		value := change.value
		for _, member := range members {
			if member.key != change.key {
				continue
			}
			existing, existingErr := parseJSONObject(member.value)
			nested, nestedErr := parseJSONObject(change.value)
			if existingErr == nil && nestedErr == nil {
				for _, item := range nested {
					existing = setJSONMember(existing, item.key, item.value)
				}
				value = encodeJSONObject(existing)
			}
		}
		members = setJSONMember(members, change.key, value)
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, encodeJSONObject(members), "", "  "); err != nil {
		return nil, err
	}
	indented.WriteByte('\n')
	return indented.Bytes(), nil
}

// patchPaths 返回 patch 写入的成员路径：值为对象的顶层成员取它的各个子成员，其余取顶层成员本身
func patchPaths(patch json.RawMessage) [][]string {
	changes, _ := parseJSONObject(patch)
	var paths [][]string
	for _, change := range changes {
		nested, err := parseJSONObject(change.value)
		if err != nil {
			paths = append(paths, []string{change.key})
			continue
		}
		for _, item := range nested {
			paths = append(paths, []string{change.key, item.key})
		}
	}
	return paths
}

// findJSONMember 返回同名成员的值
func findJSONMember(members []jsonMember, key string) (json.RawMessage, bool) {
	for _, member := range members {
		if member.key == key {
			return member.value, true
		}
	}
	return nil, false
}

// revertJSONMember 把成员 key 恢复为 originals 中的值，originals 中没有时删除
func revertJSONMember(members, originals []jsonMember, key string) []jsonMember {
	if value, ok := findJSONMember(originals, key); ok {
		return setJSONMember(members, key, value)
	}
	return slices.DeleteFunc(members, func(member jsonMember) bool { return member.key == key })
}

// revertJSONConfig 撤销 paths 中的成员：备份里有的恢复为备份的值，没有的删除，其余成员保持不变；撤销后与备份内容相同时返回备份原文，没有成员且备份为空时返回空内容
func revertJSONConfig(current, backup []byte, paths [][]string) ([]byte, error) {
	members, err := parseJSONObject(current)
	if err != nil {
		return nil, err
	}
	originals, _ := parseJSONObject(backup)
	for _, path := range paths {
		if len(path) == 1 {
			members = revertJSONMember(members, originals, path[0])
			continue
		}
		parent, _ := findJSONMember(members, path[0])
		inner, err := parseJSONObject(parent)
		if err != nil || parent == nil {
			continue
		}
		outer, existed := findJSONMember(originals, path[0])
		originalInner, _ := parseJSONObject(outer)
		inner = revertJSONMember(inner, originalInner, path[1])
		if len(inner) == 0 && !existed {
			members = slices.DeleteFunc(members, func(member jsonMember) bool { return member.key == path[0] })
		} else {
			members = setJSONMember(members, path[0], encodeJSONObject(inner))
		}
	}
	if len(members) == 0 && len(bytes.TrimSpace(backup)) == 0 {
		return nil, nil
	}
	var compact, previous, indented bytes.Buffer
	if err := json.Compact(&compact, encodeJSONObject(members)); err != nil {
		return nil, err
	}
	if json.Compact(&previous, backup) == nil && bytes.Equal(compact.Bytes(), previous.Bytes()) {
		return backup, nil
	}
	json.Indent(&indented, compact.Bytes(), "", "  ")
	indented.WriteByte('\n')
	return indented.Bytes(), nil
}

// tomlTablePattern 匹配 TOML 的表头行
var tomlTablePattern = regexp.MustCompile(`(?m)^[ \t]*\[`)

// tomlPreamble 返回 TOML 中第一个表头之前的顶层键部分
func tomlPreamble(data []byte) []byte {
	if location := tomlTablePattern.FindIndex(data); location != nil {
		return data[:location[0]]
	}
	return data
}

// tomlKeyPattern 匹配键 key（裸键或带引号）所在的一行及它的值
func tomlKeyPattern(key string) *regexp.Regexp {
	return regexp.MustCompile(`(?m)^[ \t]*["']?` + regexp.QuoteMeta(key) + `["']?[ \t]*=[ \t]*(.*?)[ \t]*\r?$`)
}

// inlineProviders 匹配把 model_providers 写成内联表、点分键或单独一张 [model_providers] 表的行
var inlineProviders = regexp.MustCompile(`(?m)^[ \t]*(?:["']?model_providers["']?[ \t]*[.=]|\[[ \t]*model_providers[ \t]*\])`)

// localProviderTable 匹配 [model_providers.antigravity2api] 表头
var localProviderTable = regexp.MustCompile(`(?m)^[ \t]*\[[ \t]*model_providers[ \t]*\.[ \t]*["']?` + localProvider + `["']?[ \t]*\]`)

// mergeCodexConfig 把本服务合并进 Codex 的 config.toml：替换或补上顶层的 model、model_provider 与 model_context_window，替换或追加 [model_providers.antigravity2api] 表，其余行逐字保留；model_providers 不是按表逐个写的配置不合并
func mergeCodexConfig(original []byte, request localClientRequest) ([]byte, error) {
	if inlineProviders.Match(original) {
		return nil, errors.New("model_providers 写成了内联表或点分键")
	}
	newline := "\n"
	if bytes.Contains(original, []byte("\r\n")) {
		newline = "\r\n"
	}
	preamble := string(tomlPreamble(original))
	rest := string(original[len(preamble):])
	for _, entry := range [][2]string{
		{"model", strconv.Quote(request.Model)},
		{"model_provider", strconv.Quote(localProvider)},
		{"model_context_window", strconv.FormatInt(request.ContextWindow, 10)},
	} {
		line := entry[0] + " = " + entry[1]
		pattern := regexp.MustCompile(tomlLine(entry[0]))
		if pattern.MatchString(preamble) {
			preamble = pattern.ReplaceAllLiteralString(preamble, line)
			continue
		}
		trimmed := strings.TrimRight(preamble, "\r\n")
		if trimmed != "" {
			trimmed += newline
		}
		preamble = trimmed + line + newline
		if rest != "" {
			preamble += newline
		}
	}
	header := "[model_providers." + localProvider + "]"
	table := strings.Join([]string{
		header,
		`name = "Antigravity2API"`,
		"base_url = " + strconv.Quote(request.BaseURL),
		"experimental_bearer_token = " + strconv.Quote(request.Key),
		`wire_api = "responses"`,
	}, newline) + newline
	if start, end := providerTableRange(rest); start >= 0 {
		if end < len(rest) {
			table += newline
		}
		rest = rest[:start] + table + rest[end:]
	} else {
		if rest != "" && !strings.HasSuffix(rest, newline) {
			rest += newline
		}
		if rest != "" {
			rest += newline
		}
		rest += table
	}
	return []byte(preamble + rest), nil
}

// tomlLine 是匹配键 key（裸键或带引号）所在整行（不含换行）的正则
func tomlLine(key string) string {
	return `(?m)^[ \t]*["']?` + regexp.QuoteMeta(key) + `["']?[ \t]*=[^\r\n]*`
}

// providerTableRange 返回 [model_providers.antigravity2api] 表在 text 中的起止位置，止于下一个表头或文末；没有这张表时 start 为 -1
func providerTableRange(text string) (start, end int) {
	location := localProviderTable.FindStringIndex(text)
	if location == nil {
		return -1, -1
	}
	if next := tomlTablePattern.FindStringIndex(text[location[1]:]); next != nil {
		return location[0], location[1] + next[0]
	}
	return location[0], len(text)
}

// revertCodexConfig 撤销 mergeCodexConfig 的写入：顶层的 model、model_provider 与 model_context_window 恢复为备份里的那一行，[model_providers.antigravity2api] 表恢复为备份里的表，备份里没有的删除，其余行逐字保留
func revertCodexConfig(current, backup []byte) []byte {
	preamble := string(tomlPreamble(current))
	rest := string(current[len(preamble):])
	original := string(tomlPreamble(backup))
	for _, key := range []string{"model", "model_provider", "model_context_window"} {
		if previous := regexp.MustCompile(tomlLine(key)).FindString(original); previous != "" {
			preamble = regexp.MustCompile(tomlLine(key)).ReplaceAllLiteralString(preamble, previous)
		} else {
			preamble = regexp.MustCompile(tomlLine(key)+`\r?\n?`).ReplaceAllLiteralString(preamble, "")
		}
	}
	if strings.TrimSpace(preamble) == "" && strings.TrimSpace(original) == "" {
		preamble = original
	}
	if start, end := providerTableRange(rest); start >= 0 {
		previous := ""
		tables := string(backup[len(original):])
		if from, to := providerTableRange(tables); from >= 0 {
			previous = tables[from:to]
		}
		head, tail := rest[:start], rest[end:]
		if previous == "" && tail == "" && head != "" {
			newline := "\n"
			if strings.HasSuffix(head, "\r\n") {
				newline = "\r\n"
			}
			head = strings.TrimRight(head, "\r\n") + newline
		}
		rest = head + previous + tail
	}
	return []byte(preamble + rest)
}
