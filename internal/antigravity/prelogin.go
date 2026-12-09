package antigravity

import (
	"bytes"
	"compress/gzip"
	"context"
	crand "crypto/rand"
	"embed"
	"encoding/hex"
	"io"
	"io/fs"
	"math"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"golang.org/x/oauth2"
)

// preloginErrorOffset 为登录前第一个 clearcut 批次相对虚拟进程启动的最早时刻，官方新安装现场为 5.1–5.7 s
const preloginErrorOffset = 5100 * time.Millisecond

// preloginGzipMinBytes 为登录前 Clearcut 批次启用 gzip 压缩的字节下限，同官方 enable-clearcut-upload-gzip
const preloginGzipMinBytes = 1024

// preloginFiles 为各版本的 Windows 登录前 clearcut 批次正文模板，文件名为 profiles/<版本>/prelogin_windows_<序号>.bin.gz
//
//go:embed profiles/*/prelogin_windows_*.bin.gz
var preloginFiles embed.FS

// preloginTemplate 为一个版本的登录前 clearcut 模板：install 为模板中的 installation_id，batches 为按发出顺序排列的批次
type preloginTemplate struct {
	install []byte
	batches []preloginBatch
}

// preloginBatch 为一个登录前批次的正文模板与其中的上报时刻
type preloginBatch struct {
	data []byte
	sent uint64
}

// preloginTemplates 按版本号缓存 Windows 登录前模板
var preloginTemplates = loadAllPreloginTemplates()

// loadAllPreloginTemplates 载入每个内嵌版本目录的 Windows 登录前模板，不依赖其他文件的包初始化顺序
func loadAllPreloginTemplates() map[string]preloginTemplate {
	out := make(map[string]preloginTemplate)
	entries, err := fs.ReadDir(preloginFiles, "profiles")
	if err != nil {
		panic(err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if tpl := loadPreloginTemplate(entry.Name()); len(tpl.batches) > 0 {
			out[entry.Name()] = tpl
		}
	}
	return out
}

// gunzip 解压一段 gzip 字节
func gunzip(data []byte) []byte {
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		panic(err)
	}
	out, err := io.ReadAll(reader)
	if err != nil {
		panic(err)
	}
	return out
}

// gzipBytes 以 gzip 压缩一段字节
func gzipBytes(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(data); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// loadPreloginTemplate 解压一个版本的各登录前批次，取出上报时刻与 installation_id
func loadPreloginTemplate(version string) preloginTemplate {
	var t preloginTemplate
	names, _ := fs.Glob(preloginFiles, "profiles/"+version+"/prelogin_windows_*.bin.gz")
	slices.Sort(names)
	for _, name := range names {
		gz, _ := preloginFiles.ReadFile(name)
		data := gunzip(gz)
		batch := preloginBatch{data: data}
		var source uint64
		nodes, _ := pbParse(data)
		for _, node := range nodes {
			switch {
			case node.num == 2 && node.wire == 0:
				source = node.u
			case node.num == 4 && node.wire == 0:
				batch.sent = node.u
			case node.num == 3 && node.wire == 2 && source == 327 && t.install == nil:
				t.install = preloginInstall(node.raw)
			case node.num == 3 && node.wire == 2 && t.install == nil:
				t.install = paramInstall(node.raw)
			}
		}
		t.batches = append(t.batches, batch)
	}
	return t
}

// paramInstall 通过 protobuf 结构解析从 Hub 事件参数中取出 installation_id，找不到时返回 nil
func paramInstall(event []byte) []byte {
	nodes, err := pbParse(event)
	if err != nil {
		return nil
	}
	for _, node := range nodes {
		if node.num != 6 || node.wire != 2 {
			continue
		}
		exts, err := pbParse(node.raw)
		if err != nil {
			continue
		}
		for _, ext := range exts {
			if ext.num != 6 || ext.wire != 2 {
				continue
			}
			metas, err := pbParse(ext.raw)
			if err != nil {
				continue
			}
			for _, meta := range metas {
				if meta.num != 2 || meta.wire != 2 {
					continue
				}
				fields, err := pbParse(meta.raw)
				if err != nil {
					continue
				}
				var key, val []byte
				for _, f := range fields {
					if f.num == 1 && f.wire == 2 {
						key = f.raw
					} else if f.num == 2 && f.wire == 2 {
						val = f.raw
					}
				}
				if string(key) == "installation_id" && isUUID(val) {
					return val
				}
			}
		}
	}
	return nil
}

// preloginInstall 从日志源 327 的一条事件中取出 ErrorTraceMetadata 里的 installation_id
func preloginInstall(event []byte) []byte {
	exts, _ := pbParse(event)
	for _, ext := range exts {
		if ext.num != 6 {
			continue
		}
		metas, _ := pbParse(ext.raw)
		for _, meta := range metas {
			if meta.num != 18 {
				continue
			}
			inners, _ := pbParse(meta.raw)
			for _, inner := range inners {
				if inner.num != 2 {
					continue
				}
				fields, _ := pbParse(inner.raw)
				for _, field := range fields {
					if field.num == 5 && field.wire == 2 {
						return field.raw
					}
				}
			}
		}
	}
	return nil
}

// digits 判断字节是否全为 ASCII 数字
func digits(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for _, c := range b {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// isHex32 判断字节是否为 32 个小写十六进制字符
func isHex32(b []byte) bool {
	if len(b) != 32 {
		return false
	}
	for _, c := range b {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// randomHex32 返回 16 字节随机数的十六进制
func randomHex32() []byte {
	var buf [16]byte
	crand.Read(buf[:])
	out := make([]byte, 32)
	hex.Encode(out, buf[:])
	return out
}

// shiftTime 把绝对毫秒时刻加 deltaMs、绝对微秒时刻加 deltaMs×1000，其他值不变
func shiftTime(v uint64, deltaMs int64) uint64 {
	switch {
	case v >= 1e12 && v < 1e13:
		return uint64(int64(v) + deltaMs)
	case v >= 1e15 && v < 1e16:
		return uint64(int64(v) + deltaMs*1000)
	}
	return v
}

// rewritePrelogin 以设备档案、当前时刻与随机标识改写一个登录前批次：时刻平移、替换 installation_id 与界面会话标识，并把采集机固定耗时、库大小、视口与主题替换为该设备的机器档案值
func rewritePrelogin(template, templateInstall []byte, device Device, deltaMs int64, browser []byte) []byte {
	deviceInstall := []byte(device.InstallationID)
	body := pbWalk(template, func(n *pbNode) {
		switch {
		case n.wire == 0:
			n.u = shiftTime(n.u, deltaMs)
		case n.wire != 2 || len(n.raw) == 0:
		case len(templateInstall) > 0 && bytes.Equal(n.raw, templateInstall):
			n.raw = deviceInstall
		case digits(n.raw):
			if v, err := strconv.ParseUint(string(n.raw), 10, 64); err == nil {
				if s := shiftTime(v, deltaMs); s != v {
					n.raw = []byte(strconv.FormatUint(s, 10))
				}
			}
		case isHex32(n.raw) && !pbRoundTrips(n.raw):
			n.raw = randomHex32()
		case isUUID(n.raw) && !pbRoundTrips(n.raw):
			n.raw = browser
		}
	})
	return rewritePreloginEvents(body, device)
}

// rewritePreloginEvents 把日志源 2747 登录前批次中的机器相关事件参数替换为当前设备的采样值，去掉采集机固定值
func rewritePreloginEvents(body []byte, device Device) []byte {
	nodes, err := pbParse(body)
	if err != nil {
		return body
	}
	var source uint64
	for _, n := range nodes {
		if n.num == 2 && n.wire == 0 {
			source = n.u
		}
	}
	if source != clearcutSource {
		return body
	}
	startup := device.SampleStartup()
	profile := device.EffectiveProfile()
	base := profile.BootBaseline
	if base <= 0 {
		base = 1.0
	}
	viewport := device.ViewportSnapshotParams()
	theme := device.ThemeActiveParams()
	dbBytes := device.SummaryDBBytes(0)

	for i := range nodes {
		if nodes[i].num != 3 || nodes[i].wire != 2 {
			continue
		}
		nodes[i].raw = rewritePreloginEvent(nodes[i].raw, startup, base, dbBytes, viewport, theme)
	}
	return pbEncode(nodes)
}

// rewritePreloginEvent 按事件名改写单条 LogEvent 的参数值
func rewritePreloginEvent(event []byte, startup StartupTimings, baseline float64, dbBytes int, viewport, theme map[string]any) []byte {
	efields, err := pbParse(event)
	if err != nil {
		return event
	}
	changed := false
	for i := range efields {
		if efields[i].num != 6 || efields[i].wire != 2 {
			continue
		}
		exts, err := pbParse(efields[i].raw)
		if err != nil {
			continue
		}
		for j := range exts {
			if exts[j].num != 6 || exts[j].wire != 2 {
				continue
			}
			metas, err := pbParse(exts[j].raw)
			if err != nil {
				continue
			}
			var eventName string
			for _, m := range metas {
				if m.num == 1 && m.wire == 2 {
					eventName = string(m.raw)
					break
				}
			}
			var overrides map[string]any
			switch eventName {
			case "LS_BINARY_STARTUP":
				overrides = make(map[string]any, len(startup.Regions)+1)
				overrides["durationMs"] = startup.DurationMs
				for region, ms := range startup.Regions {
					overrides["region"+region+"Ms"] = ms
				}
			case "summary_store_json_vs_sqlite":
				overrides = map[string]any{"db_size_bytes": dbBytes}
			case "window_viewport_snapshot":
				overrides = viewport
			case "theme_active_state":
				overrides = theme
			case "trajectory_summary_load", "project_list_load", "auth_startup_result", "sidebar_load":
				overrides = map[string]any{"durationMs": scaleDurationParam(metas, baseline)}
			default:
				continue
			}
			for k := range metas {
				if metas[k].num != 2 || metas[k].wire != 2 {
					continue
				}
				pfields, err := pbParse(metas[k].raw)
				if err != nil {
					continue
				}
				var key string
				for _, f := range pfields {
					if f.num == 1 && f.wire == 2 {
						key = string(f.raw)
						break
					}
				}
				val, ok := overrides[key]
				if !ok {
					continue
				}
				metas[k].raw = encodePreloginParam(key, val)
				changed = true
			}
			exts[j].raw = pbEncode(metas)
		}
		efields[i].raw = pbEncode(exts)
	}
	if !changed {
		return event
	}
	return pbEncode(efields)
}

// scaleDurationParam 把界面启动事件模板中的 durationMs 按机器基线缩放并加 ±15% 抖动
func scaleDurationParam(metas []pbNode, baseline float64) int {
	orig := 60
	for _, m := range metas {
		if m.num != 2 || m.wire != 2 {
			continue
		}
		pfields, err := pbParse(m.raw)
		if err != nil {
			continue
		}
		var key string
		var num int
		for _, f := range pfields {
			if f.num == 1 && f.wire == 2 {
				key = string(f.raw)
			} else if f.num == 3 && f.wire == 0 {
				num = int(f.u)
			}
		}
		if key == "durationMs" && num > 0 {
			orig = num
			break
		}
	}
	factor := 0.85 + rand.Float64()*0.30
	v := int(math.Round(float64(orig) * baseline * factor))
	if v < 5 {
		return 5
	}
	return v
}

// encodePreloginParam 按 Clearcut 事件参数格式编码键值对：整数同时写字段 2（文本）与字段 3（varint），文本只写字段 2
func encodePreloginParam(key string, value any) []byte {
	out := appendBytes(nil, 1, []byte(key))
	switch v := value.(type) {
	case int:
		out = appendBytes(out, 2, []byte(strconv.Itoa(v)))
		out = appendVarint(out, 3, uint64(v))
	case string:
		out = appendBytes(out, 2, []byte(v))
	}
	return out
}

// isUUID 判断字节是否为 8-4-4-4-12 的 uuid 文本
func isUUID(b []byte) bool {
	if len(b) != 36 {
		return false
	}
	for i, c := range b {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Prelogin 代登录开始时生成的设备在拿到 token 前发出官方 language_server 的登录前请求：按现场顺序与间隔发出的不带 Bearer 的 clearcut 批次；browser 为本进程改写模板用的界面会话标识
type Prelogin struct {
	client  *Client
	browser []byte
	version string
}

// NewPrelogin 以登录开始的设备档案创建登录前虚拟进程，日志中的账户记为 login
func NewPrelogin(device Device, proxy Proxy) *Prelogin {
	client := NewClient("login", staticToken{}, device, proxy)
	return &Prelogin{client: client, browser: []byte(uuid.NewString()), version: ClientVersion()}
}

// activeTemplate 返回当前登录前虚拟进程所属版本的模板，缺省回退到默认版本
func (p *Prelogin) activeTemplate() (preloginTemplate, bool) {
	if t, ok := preloginTemplates[p.version]; ok {
		return t, true
	}
	t, ok := preloginTemplates[DefaultClientVersion]
	return t, ok
}

// Run 在启动后 5.1–5.7 s 用设备档案发出当前版本的第一个登录前批次，之后按模板中的上报时刻继续发出其余批次；ctx 结束时返回
func (p *Prelogin) Run(ctx context.Context) {
	template, ok := p.activeTemplate()
	if !ok {
		<-ctx.Done()
		return
	}
	select {
	case <-time.After(preloginErrorOffset + rand.N(600*time.Millisecond)):
	case <-ctx.Done():
		return
	}
	reported := time.Now()
	for _, batch := range template.batches {
		select {
		case <-time.After(time.Until(reported.Add(time.Duration(batch.sent-template.batches[0].sent) * time.Millisecond))):
		case <-ctx.Done():
			return
		}
		p.send(ctx, template, batch.data, batch.sent)
	}
	<-ctx.Done()
}

// send 以设备档案改写一个登录前批次并不带 Bearer 发出，满 1024 字节时 gzip 压缩，时刻平移到当前
func (p *Prelogin) send(ctx context.Context, template preloginTemplate, data []byte, sent uint64) {
	body := rewritePrelogin(data, template.install, p.client.device, time.Now().UnixMilli()-int64(sent), p.browser)
	compressed := false
	if len(body) >= preloginGzipMinBytes {
		if gz, err := gzipBytes(body); err == nil {
			body, compressed = gz, true
		}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointClearcut, bytes.NewReader(body))
	if err != nil {
		return
	}
	request.Header.Set("Content-Type", "application/octet-stream")
	if compressed {
		request.Header.Set("Content-Encoding", "gzip")
	}
	p.client.discard(p.client.h2, request)
}

// staticToken 是登录前虚拟进程用的空 token 源，不带 Bearer 的 clearcut 不读取它
type staticToken struct{}

// Token 返回空 token
func (staticToken) Token() (*oauth2.Token, error) { return &oauth2.Token{}, nil }
