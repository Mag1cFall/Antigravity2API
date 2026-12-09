package prompt

import (
	"embed"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"text/template"

	"github.com/Mag1cFall/Antigravity2API/internal/antigravity"
)

var (
	//go:embed profiles/*/official.txt
	officialProfilesFS embed.FS
	//go:embed templates/full.user.tmpl
	fullUser string
	//go:embed templates/medium.user.tmpl
	mediumUser string
)

// versionPrompt 保存单个官方客户端版本的段模板与内置三档模板
type versionPrompt struct {
	sections []Section
	parsed   map[string]*template.Template
	names    []string
	builtins map[Tier]Custom
}

// versionPrompts 按客户端版本号缓存官方段模板与内置三档模板
var versionPrompts = loadVersionPrompts()

// loadVersionPrompts 解析 profiles/*/official.txt 为各版本的官方段与内置档位
func loadVersionPrompts() map[string]versionPrompt {
	out := make(map[string]versionPrompt)
	names, err := fs.Glob(officialProfilesFS, "profiles/*/official.txt")
	if err != nil {
		panic(err)
	}
	for _, path := range names {
		parts := strings.Split(path, "/")
		if len(parts) != 3 {
			continue
		}
		ver := parts[1]
		raw, err := officialProfilesFS.ReadFile(path)
		if err != nil {
			panic(err)
		}
		sections, parsed := parseSections(strings.ReplaceAll(string(raw), "\r\n", "\n"))
		secNames := make([]string, len(sections))
		for i, sec := range sections {
			secNames[i] = sec.Name
		}
		out[ver] = versionPrompt{
			sections: sections,
			parsed:   parsed,
			names:    secNames,
			builtins: map[Tier]Custom{
				TierFull:       {System: joinFrom(sections, secNames, secNames...), User: fullUser},
				TierMedium:     {System: joinFrom(sections, secNames, "identity", "guidelines", "communication_style"), User: mediumUser},
				TierAggressive: {System: joinFrom(sections, secNames, "identity")},
			},
		}
	}
	if _, ok := out[antigravity.DefaultClientVersion]; !ok {
		panic("missing default prompt profile: " + antigravity.DefaultClientVersion)
	}
	return out
}

// promptFor 返回指定版本的提示词档案，缺省回退到默认版本
func promptFor(version string) versionPrompt {
	if p, ok := versionPrompts[version]; ok {
		return p
	}
	return versionPrompts[antigravity.DefaultClientVersion]
}

// ActiveSections 返回当前生效客户端版本的官方段模板原文
func ActiveSections() []Section {
	return promptFor(antigravity.ClientVersion()).sections
}

// ActiveBuiltins 返回当前生效客户端版本的内置三档模板
func ActiveBuiltins() map[Tier]Custom {
	return promptFor(antigravity.ClientVersion()).builtins
}

const (
	// featuredSection 为推荐插件段的段名，没有推荐插件时该段为空
	featuredSection = "featured_plugins"
	// planSection 为两阶段规划执行协议段的段名，只在所选目录条目带 planExperiment 时输出
	planSection = "plan_execute_protocol"
	// planExperiment 为目录条目 modelExperiments 中启用两阶段规划执行的实验名
	planExperiment = "plan-execute-config"
	// templatePrefix 为目录条目 modelExperiments 中以服务端模板替换一段正文的实验名前缀，后接段名
	templatePrefix = "template__system_prompts__"
)

// clientSuffix 为 system 模板中接在官方段之后的客户端系统提示，与官方段隔一个空行
const clientSuffix = "{{if .Client}}\n\n{{.Client}}{{end}}"

// Builtins 为默认客户端版本内置三档的模板
var Builtins = promptFor(antigravity.DefaultClientVersion).builtins

// previewData 为预览使用的会话、设备与模型，客户端系统提示与用户消息为占位文字
var previewData = systemData{
	Client:           "<client system prompt>",
	ConversationID:   "<conversation-id>",
	AppDataDir:       `C:\Users\user\.gemini\antigravity`,
	Separator:        `\`,
	OS:               "windows",
	ModelDisplayName: "<model>",
	FeaturedPlugins:  "<featured plugins>\n\n",
}

// Section 为一个官方段的段名与可放进 system 模板的原文，推荐插件段的原文只在有货架正文时输出
type Section struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

// Preview 为一档以预览数据渲染的系统指令与首轮 user 消息
type Preview struct {
	System string `json:"system"`
	User   string `json:"user"`
}

// systemData 为 system 模板与官方段模板的数据，Separator 为设备系统的路径分隔符，FeaturedPlugins 为推荐插件段的货架正文，experiments 为账户实时的布尔实验开关，model 为所选目录条目
type systemData struct {
	Client           string
	ConversationID   string
	AppDataDir       string
	Separator        string
	OS               string
	ModelDisplayName string
	FeaturedPlugins  string
	experiments      map[string]bool
	model            antigravity.CatalogModel
}

// ExperimentEnabled 判断账户实时实验开关中的布尔开关是否打开，与 language_server 段模板的同名方法对应
func (d systemData) ExperimentEnabled(name string) bool {
	return d.experiments[name]
}

// PlanExecute 判断所选目录条目是否带两阶段规划执行实验
func (d systemData) PlanExecute() bool {
	_, ok := d.model.ModelExperiments.Experiments[planExperiment]
	return ok
}

// modelTemplates 缓存按服务端模板原文解析好的模板，避免每次请求重复解析
var modelTemplates sync.Map

// ModelTemplate 以官方客户端的执行配置渲染所选目录条目中替换 name 段正文的服务端模板，条目没有该模板时返回空串
func (d systemData) ModelTemplate(name string) (string, error) {
	source := d.model.ModelExperiments.Experiments[templatePrefix+name].StringValue
	if source == "" {
		return "", nil
	}
	var t *template.Template
	if cached, ok := modelTemplates.Load(source); ok {
		t = cached.(*template.Template)
	} else {
		var err error
		if t, err = parse(templatePrefix+name, source); err != nil {
			return "", err
		}
		modelTemplates.Store(source, t)
	}
	return execute(t, templateData{systemData: d})
}

// userData 为 user 模板的数据
type userData struct {
	Text             string
	LocalTime        string
	First            bool
	ModelDisplayName string
}

// Composer 按档位用一组 system 与 user 模板把客户端请求改写成送往上游的形状
type Composer struct {
	tier   Tier
	system *template.Template
	user   *template.Template
}

// New 返回当前生效客户端版本档位对应的 Composer，内置三档用该版本的模板，自定义档用 custom 的模板
func New(tier Tier, custom Custom) (*Composer, error) {
	return NewForVersion(antigravity.ClientVersion(), tier, custom)
}

// NewForVersion 返回指定客户端版本与档位对应的 Composer
func NewForVersion(version string, tier Tier, custom Custom) (*Composer, error) {
	builtins := promptFor(version).builtins
	source, ok := builtins[tier]
	if tier == TierCustom {
		source = custom
	} else if !ok {
		return nil, fmt.Errorf("unknown prompt tier %q", tier)
	}
	system, err := parse("system", source.System)
	if err != nil {
		return nil, err
	}
	c := &Composer{tier: tier, system: system}
	if source.User != "" {
		if c.user, err = parse("user", source.User); err != nil {
			return nil, err
		}
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// Render 以预览数据渲染当前生效客户端版本档位的系统指令与首轮 user 消息
func Render(tier Tier, custom Custom) (Preview, error) {
	return RenderForVersion(antigravity.ClientVersion(), tier, custom)
}

// RenderForVersion 以预览数据渲染指定客户端版本与档位的系统指令与首轮 user 消息
func RenderForVersion(version string, tier Tier, custom Custom) (Preview, error) {
	c, err := NewForVersion(version, tier, custom)
	if err != nil {
		return Preview{}, err
	}
	system, err := execute(c.system, previewData)
	if err != nil {
		return Preview{}, err
	}
	preview := Preview{System: system, User: "<user message>"}
	if c.user != nil {
		if preview.User, err = execute(c.user, userData{Text: preview.User, LocalTime: "2026-10-15T14:00:00+08:00", First: true, ModelDisplayName: previewData.ModelDisplayName}); err != nil {
			return Preview{}, err
		}
	}
	return preview, nil
}

// Tier 返回 Composer 的档位
func (c *Composer) Tier() Tier {
	return c.tier
}

// Compose 渲染系统指令、包装 user 轮并删去上游拒绝句，组装规则见 docs/protocol.md「系统提示与 user 轮」
// times[i] 为 contents[i] 首次出现时的本地时间；工具声明保持不变
func (c *Composer) Compose(request antigravity.GenerateRequest, model antigravity.CatalogModel, conversation string, times []string, device antigravity.Device, plugins string, experiments map[string]bool) (antigravity.GenerateRequest, error) {
	data := deviceData(model, conversation, device, plugins, experiments)
	current := rejected.Load()
	data.Client = dropRejected(request.System, current.system)
	request.Contents = dropUserRejected(request.Contents, current.user)
	var err error
	if request.System, err = execute(c.system, data); err != nil {
		return request, err
	}
	if c.user != nil {
		request.Contents, err = c.wrap(request.Contents, times, model.DisplayName)
	}
	return request, err
}

// deviceData 返回以所选目录条目、会话、设备档案、推荐插件段的货架正文与布尔实验开关填写的 system 模板数据
func deviceData(model antigravity.CatalogModel, conversation string, device antigravity.Device, plugins string, experiments map[string]bool) systemData {
	data := systemData{
		ConversationID:   conversation,
		AppDataDir:       device.AppDataDir,
		Separator:        "/",
		OS:               osName(device.OS),
		ModelDisplayName: model.DisplayName,
		FeaturedPlugins:  plugins,
		experiments:      experiments,
		model:            model,
	}
	if device.OS == "windows" {
		data.Separator = `\`
	}
	return data
}

// osName 返回 user_information 中的系统名：macOS 为 mac（官方 2.33.0 macOS 现场），其余为设备档案的 os
func osName(os string) string {
	if os == "darwin" {
		return "mac"
	}
	return os
}

// SectionTokens 返回当前生效客户端版本各官方段按 ceil(UTF-8 字节数/3) 计的 token 数，键为段名，不输出的段为 0
func SectionTokens(model antigravity.CatalogModel, conversation string, device antigravity.Device, plugins string, experiments map[string]bool) map[string]int {
	return SectionTokensForVersion(antigravity.ClientVersion(), model, conversation, device, plugins, experiments)
}

// SectionTokensForVersion 返回指定客户端版本各官方段按 ceil(UTF-8 字节数/3) 计的 token 数
func SectionTokensForVersion(version string, model antigravity.CatalogModel, conversation string, device antigravity.Device, plugins string, experiments map[string]bool) map[string]int {
	data := deviceData(model, conversation, device, plugins, experiments)
	parsed := promptFor(version).parsed
	tokens := make(map[string]int, len(parsed))
	for name, section := range parsed {
		text, _ := execute(section, data)
		text = strings.TrimPrefix(text, "\n")
		tokens[name] = (len(text) + 2) / 3
	}
	return tokens
}

// validate 以 previewData 试渲染模板，提前暴露字段名错误
func (c *Composer) validate() error {
	if err := c.system.Execute(io.Discard, previewData); err != nil {
		return err
	}
	if c.user == nil {
		return nil
	}
	return c.user.Execute(io.Discard, userData{Text: "text", LocalTime: "2026-10-14T14:47:22+08:00", First: true, ModelDisplayName: previewData.ModelDisplayName})
}

// wrap 用 user 模板包装每个含文本且不含工具结果的 user 轮，文本块以换行相连，其余 part 排在其后
func (c *Composer) wrap(contents []antigravity.Content, times []string, model string) ([]antigravity.Content, error) {
	wrapped := slices.Clone(contents)
	first := true
	for index, content := range contents {
		if !userTurn(content) {
			continue
		}
		var texts []string
		var rest []antigravity.Part
		for _, part := range content.Parts {
			if part.Text != "" {
				texts = append(texts, part.Text)
			} else {
				rest = append(rest, part)
			}
		}
		text, err := execute(c.user, userData{Text: strings.Join(texts, "\n"), LocalTime: times[index], First: first, ModelDisplayName: model})
		if err != nil {
			return nil, err
		}
		wrapped[index].Parts = append([]antigravity.Part{{Text: text}}, rest...)
		first = false
	}
	return wrapped, nil
}

// userTurn 判断消息是否为需要包装的 user 轮
func userTurn(content antigravity.Content) bool {
	if content.Role != antigravity.RoleUser {
		return false
	}
	text := false
	for _, part := range content.Parts {
		if part.FunctionResult != nil {
			return false
		}
		text = text || part.Text != ""
	}
	return text
}

// parse 解析模板
func parse(name, text string) (*template.Template, error) {
	t, err := template.New(name).Parse(text)
	if err != nil {
		return nil, fmt.Errorf("parse %s template: %w", name, err)
	}
	return t, nil
}

// parseSections 把 official.txt 按 XML 标签切分为各官方段的原文与模板，格式与条件输出见 docs/protocol.md「系统提示与 user 轮」
func parseSections(text string) ([]Section, map[string]*template.Template) {
	var sections []Section
	parsed := map[string]*template.Template{}
	for text != "" {
		name := text[1:strings.IndexByte(text, '>')]
		open, closing := "<"+name+">\n", "</"+name+">"
		end := strings.Index(text, closing) + len(closing)
		source := open + `{{with .ModelTemplate "` + name + `"}}{{.}}` + "\n{{else}}" + text[len(open):end-len(closing)] + "{{end}}" + closing
		switch name {
		case featuredSection:
			source = "{{if .FeaturedPlugins}}" + source + "{{end}}"
		case planSection:
			source = "{{- if .PlanExecute}}\n" + source + "{{end}}"
		}
		parsed[name] = template.Must(template.New(name).Parse(source))
		sections = append(sections, Section{Name: name, Source: source})
		text = strings.TrimPrefix(text[end:], "\n")
	}
	return sections, parsed
}

// joinFrom 返回按 names 的顺序以换行连接各官方段原文、末尾接客户端系统提示的 system 模板，推荐插件段与它之前的换行只在有货架正文时输出
func joinFrom(sections []Section, sectionNames []string, names ...string) string {
	var out strings.Builder
	for index, name := range names {
		source := sections[slices.Index(sectionNames, name)].Source
		switch {
		case index == 0:
			out.WriteString(source)
		case name == featuredSection:
			out.WriteString(strings.Replace(source, "}}", "}}\n", 1))
		default:
			out.WriteString("\n" + source)
		}
	}
	return out.String() + clientSuffix
}

// execute 渲染模板
func execute(t *template.Template, data any) (string, error) {
	var out strings.Builder
	err := t.Execute(&out, data)
	return out.String(), err
}
