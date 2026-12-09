package antigravity

import (
	"cmp"
	"embed"
	"encoding/binary"
	"encoding/json"
	"io/fs"
	"log/slog"
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// sessionProfileFiles 为按官方客户端版本存放的会话事件模板
//
//go:embed profiles/*/session.json
var sessionProfileFiles embed.FS

// sessionTemplate 表示随官方客户端版本固定的会话 clearcut 事件模板
// 各键含义与格式见 docs/protocol.md“伴随请求”的 session.json 表
type sessionTemplate struct {
	Cascade        map[string][]byte   `json:"cascade"`
	Override       map[string][]byte   `json:"override"`
	Resolution     map[string][]byte   `json:"resolution"`
	Customizations []byte              `json:"customizations"`
	PromptSections map[string][]byte   `json:"promptSections"`
	Experiments    map[string]string   `json:"experiments"`
	Tools          map[string][]string `json:"tools"`
	ToolTokens     map[string][]int    `json:"toolTokens"`
	Sections       map[string][]string `json:"sections"`
	Models         map[string]int      `json:"models"`
	Providers      map[string]int      `json:"providers"`
}

// sessionTemplates 为按官方客户端版本解析后的会话事件模板
var sessionTemplates = func() map[string]sessionTemplate {
	templates := make(map[string]sessionTemplate)
	names, err := fs.Glob(sessionProfileFiles, "profiles/*/session.json")
	if err != nil {
		panic(err)
	}
	for _, name := range names {
		data, err := sessionProfileFiles.ReadFile(name)
		if err != nil {
			panic(err)
		}
		parts := strings.Split(name, "/")
		if len(parts) != 3 {
			continue
		}
		var template sessionTemplate
		if err := json.Unmarshal(data, &template); err != nil {
			panic(err)
		}
		templates[parts[1]] = template
	}
	if _, ok := templates[DefaultClientVersion]; !ok {
		panic("missing default session template: " + DefaultClientVersion)
	}
	return templates
}()

// activeSession 返回当前生效官方客户端版本对应的会话事件模板，缺省回退到默认版本
func activeSession() sessionTemplate {
	if template, ok := sessionTemplates[ClientVersion()]; ok {
		return template
	}
	return sessionTemplates[DefaultClientVersion]
}

// sectionGroups 为 token 明细中单独成组的系统提示段：段名到组名与组类型，按 SessionSections 的顺序排在系统提示组之后
var sectionGroups = map[string]struct {
	name string
	kind int
}{"subagents": {"Subagents", 6}, "skills": {"Skills", 5}, "featured_plugins": {"Plugins", 9}}

// planExecuteExperiment 为目录条目 modelExperiments 中两阶段规划执行的实验名，值为 JSON，executionModel 为执行阶段的模型枚举名
const planExecuteExperiment = "plan-execute-config"

// SessionSections 返回所选目录条目在官方系统提示 token 明细中各段的段名
func SessionSections(model CatalogModel) []string {
	return activeSession().Sections[sessionFamily(model)]
}

const (
	// stepUser 为用户输入步骤的类型
	stepUser = 14
	// stepPlanner 为模型回复步骤的类型
	stepPlanner = 15
	// stepCommand 为终端命令步骤的类型
	stepCommand = 21
	// stepGeneric 为终端命令步骤内嵌通用步骤的类型
	stepGeneric = 132
	// stepDone 为已完成步骤的状态
	stepDone = 3
	// trajectoryCascade 为 cascade 会话的 trajectory 类型
	trajectoryCascade = 4
	// outsideProject 为不在项目中的会话的项目标识
	outsideProject = "outside-of-project"
	// noToolCall 为执行因模型回复不含工具调用而结束的原因
	noToolCall = "EXECUTOR_TERMINATION_REASON_NO_TOOL_CALL"
	// sessionTrackTTL 为会话进度在最后一次使用后的保留时长
	sessionTrackTTL = 24 * time.Hour
)

// postHooks 为每次模型调用之后依次执行的内置钩子
var postHooks = []string{"chain_check", "message_continue_check", "terminal_step_check", "max_generator_invocations_check", "empty_output_continuation_check", "force_invocation", "no_tool_call_check"}

// stopHooks 为执行结束前依次执行的内置钩子
var stopHooks = []string{"goal_stop", "idle_subagent_guard", "swarm_park_guard"}

// SessionTurn 表示一次生成请求在官方会话中对应的一轮
// Sections 与 SessionSections 同序；Anchor 为本轮读取插件市场目录时的对齐时刻，未读取时为零值
type SessionTurn struct {
	Conversation Conversation
	New          bool
	Model        CatalogModel
	Contents     []Content
	Sections     []int
	Anchor       time.Time
}

// SessionReply 表示一次模型调用的结果：首个事件、最后一个思考事件与结束时刻、上游用量、responseId、traceId、modelVersion 与函数调用
type SessionReply struct {
	First, Thought, Done time.Time
	Usage                Usage
	ResponseID           string
	TraceID              string
	Model                string
	Calls                []FunctionCall
}

// sessionTrack 表示虚拟进程内存中一条会话的跨请求进度
// mu 串行化同一会话的事件，过期清理与缺失回退见 docs/protocol.md“伴随请求”
type sessionTrack struct {
	mu             sync.Mutex
	used           time.Time
	sent, invoked  time.Time
	seq            int
	outputs        map[int]int64
	model          CatalogModel
	first, replied time.Time
}

// sessionStep 表示官方会话中的一个步骤：kind 为步骤类型，tokens 为 token 明细中的数，calls 为模型回复的函数调用，call 为工具步骤对应的调用
type sessionStep struct {
	kind   int
	tokens int64
	calls  []FunctionCall
	call   FunctionCall
}

// sessionSteps 按官方步骤模型展开规范消息并计算每步的 token 数
// 步骤划分与 token 计算规则见 docs/protocol.md“伴随请求”的对话消息 token 数表
func sessionSteps(contents []Content, outputs map[int]int64) []sessionStep {
	var steps []sessionStep
	var calls []FunctionCall
	for _, content := range contents {
		switch {
		case content.Role == RoleAssistant:
			step := sessionStep{kind: stepPlanner}
			size := 0
			for _, part := range content.Parts {
				if part.FunctionCall != nil {
					step.calls = append(step.calls, *part.FunctionCall)
					size += len(part.FunctionCall.Name) + len(part.FunctionCall.Arguments)
				} else if !part.Thought {
					size += len(part.Text)
				}
			}
			step.tokens = int64(ceilThird(size))
			if output, ok := outputs[len(steps)]; ok {
				step.tokens = output
			}
			calls = step.calls
			steps = append(steps, step)
		case userRequest(content):
			size := 0
			for _, part := range content.Parts {
				size += len(part.Text)
			}
			steps = append(steps, sessionStep{kind: stepUser, tokens: int64(ceilThird(size) + 5)})
		default:
			for _, part := range content.Parts {
				if part.FunctionResult != nil {
					call := FunctionCall{ID: part.FunctionResult.ID, Name: part.FunctionResult.Name}
					if index := slices.IndexFunc(calls, func(c FunctionCall) bool { return c.ID == call.ID && c.Name == call.Name }); index >= 0 {
						call = calls[index]
					}
					steps = append(steps, sessionStep{kind: stepCommand, tokens: int64(ceilThird(len(resultText(part.FunctionResult.Content))) + 5), call: call})
				}
			}
		}
	}
	return steps
}

// resultText 返回函数结果的文本：JSON 字符串取其值，其余取 JSON 原文
func resultText(content json.RawMessage) string {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text
	}
	return string(content)
}

// ceilThird 返回 ceil(n/3)
func ceilThird(n int) int {
	return (n + 2) / 3
}

// sessionFamily 返回模型所属的执行配置族，目录条目带 plan-execute-config 的 Orchestrator 按是否 Neon 分为 orchestrator-neon 与 orchestrator
func sessionFamily(model CatalogModel) string {
	_, plan := model.ModelExperiments.Experiments[planExecuteExperiment]
	switch {
	case plan && strings.Contains(model.ID, "neon"):
		return "orchestrator-neon"
	case plan:
		return "orchestrator"
	case model.ModelProvider == ProviderAnthropic:
		return "claude"
	case model.ModelProvider == ProviderOpenAI:
		return "gpt"
	case strings.Contains(model.ID, "argon"):
		return "argon"
	case strings.Contains(model.ID, "carbon"):
		return "carbon"
	case strings.Contains(model.ID, "hydrogen"):
		return "hydrogen"
	case strings.Contains(model.ID, "neon"):
		return "neon"
	}
	return "gemini"
}

// promptSections 返回 prompt_sections：所选目录条目带 template__system_prompts__<段名> 的段来源（4.1）为服务端模板 4，其余为模板中的值
func promptSections(model CatalogModel) []byte {
	fixed := activeSession()
	family := sessionFamily(model)
	nodes, _ := pbParse(fixed.PromptSections[family])
	for index := range nodes {
		if _, ok := model.ModelExperiments.Experiments["template__system_prompts__"+fixed.Sections[family][index]]; ok {
			nodes[index].raw = pbSet(nodes[index].raw, []int{4, 1}, pbNode{wire: 0, u: 4})
		}
	}
	return pbEncode(nodes)
}

// shellToolTokens 为 run_command 工具说明按设备系统的 token 数相对模板（Windows）的差，官方 2.34.0 各模型族 Linux 少 3、macOS 少 4
var shellToolTokens = map[string]int64{"linux": -3, "darwin": -4}

// contentID 返回步骤的 model_api_content_id
func contentID(trajectory string, step int) string {
	return strings.ReplaceAll(uuidOf("content:"+trajectory+":"+strconv.Itoa(step)), "-", "")
}

// botID 返回模型回复步骤的消息标识
func botID(trajectory string, step int) string {
	return "bot-" + uuidOf("bot:"+trajectory+":"+strconv.Itoa(step))
}

// pbSet 把 path 处第一个同号字段换成 node，中间各层按原顺序重新编码
func pbSet(data []byte, path []int, node pbNode) []byte {
	nodes, _ := pbParse(data)
	for i := range nodes {
		if nodes[i].num != path[0] {
			continue
		}
		if len(path) == 1 {
			node.num = path[0]
			nodes[i] = node
		} else {
			nodes[i].raw = pbSet(nodes[i].raw, path[1:], node)
		}
		break
	}
	return pbEncode(nodes)
}

// pbGet 返回 path 处第一个同号字段
func pbGet(data []byte, path ...int) pbNode {
	var node pbNode
	for _, number := range path {
		nodes, _ := pbParse(data)
		for _, item := range nodes {
			if item.num == number {
				node = item
				break
			}
		}
		data = node.raw
	}
	return node
}

// appendTime 追加 Timestamp 字段，纳秒为 0 时省略
func appendTime(b []byte, field int, at time.Time) []byte {
	value := appendVarint(nil, 1, uint64(at.Unix()))
	if nanos := at.Nanosecond(); nanos != 0 {
		value = appendVarint(value, 2, uint64(nanos))
	}
	return appendBytes(b, field, value)
}

// appendDuration 追加 Duration 字段，秒或纳秒为 0 时省略
func appendDuration(b []byte, field int, d time.Duration) []byte {
	var value []byte
	if seconds := int64(d / time.Second); seconds != 0 {
		value = appendVarint(value, 1, uint64(seconds))
	}
	if nanos := int64(d % time.Second); nanos != 0 {
		value = appendVarint(value, 2, uint64(nanos))
	}
	return appendBytes(b, field, value)
}

// appendString 追加字符串字段
func appendString(b []byte, field int, value string) []byte {
	return appendBytes(b, field, []byte(value))
}

// appendInt 追加有符号整数的 varint 字段，负数按 64 位补码
func appendInt(b []byte, field int, value int64) []byte {
	return appendVarint(b, field, uint64(value))
}

// appendSome 追加非零的 varint 字段
func appendSome(b []byte, field int, value int64) []byte {
	if value == 0 {
		return b
	}
	return appendInt(b, field, value)
}

// appendDouble 追加 double 字段
func appendDouble(b []byte, field int, value float64) []byte {
	return binary.LittleEndian.AppendUint64(appendTag(b, field, 1), math.Float64bits(value))
}

// sessionCascade 按模型族模板填写执行配置 CascadeConfig
// 改写字段与实验来源见 docs/protocol.md“伴随请求”的会话事件载荷说明
func (s companionState) sessionCascade(model CatalogModel, device Device) []byte {
	fixed := activeSession()
	config := fixed.Cascade[sessionFamily(model)]
	config = pbSet(config, []int{1, 1}, pbNode{wire: 0, u: uint64(fixed.Models[model.Model])})
	config = pbSet(config, []int{1, 6}, pbNode{wire: 0, u: uint64(model.MaxOutputTokens)})
	config = pbSet(config, []int{1, 28}, pbNode{wire: 2, raw: []byte(model.ID)})
	if plan, ok := model.ModelExperiments.Experiments[planExecuteExperiment]; ok {
		var value struct {
			ExecutionModel string `json:"executionModel"`
		}
		json.Unmarshal([]byte(plan.StringValue), &value)
		config = pbSet(config, []int{1, 60, 1}, pbNode{wire: 0, u: uint64(fixed.Models[value.ExecutionModel])})
	}
	config = pbSet(config, []int{1, 13, 8, 5}, pbNode{wire: 2, raw: []byte(device.Shell())})
	config = pbSet(config, []int{1, 13, 8, 13}, pbNode{wire: 0, u: s.mendelBool("enable-pty")})
	config = pbSet(config, []int{1, 13, 8, 14}, pbNode{wire: 0, u: s.mendelBool("enable-persistent-terminals")})
	config = pbSet(config, []int{3, 18, 2}, pbNode{wire: 2, raw: policyGuardian(pbGet(config, 3, 18, 2).raw, s.mendelString("policy-guardian-config"))})
	if s.monitors != "" {
		config = pbSet(config, []int{3, 18, 6}, pbNode{wire: 2, raw: []byte(s.monitors)})
	}
	return pbSet(config, []int{1, 43}, pbNode{wire: 2, raw: s.sessionExperiments()})
}

// mendelString 返回 mendelFlags 中字符串开关 name 的值，没有该开关时为空串
func (s companionState) mendelString(name string) string {
	for _, entry := range s.mendelFlags() {
		if entry.Name == name && entry.StringValue != nil {
			return *entry.StringValue
		}
	}
	return ""
}

// policyGuardianFields 为 PolicyGuardianConfig 中标量、枚举与覆盖率字段的 JSON 名与字段号（官方 2.39.0 cortex.proto）
var policyGuardianFields = map[string]int{
	"enabled": 1, "fail_mode": 3, "antivirus_enabled": 4, "max_tool_rounds": 7, "enable_url_vetting": 8, "enable_denied_repeat_precheck": 9, "http_timeout_seconds": 10, "antivirus_enforced": 11,
	"allowed": 12, "tool_provider": 13, "deployment": 15, "thinking_level": 16, "max_concurrent_tool_calls": 17, "enable_irreversible_vetting": 18, "enable_reversibility_adjudication": 19,
	"use_intent_alignment_for_destruction": 20, "sensitivity_tracking": 21, "record_provenance": 22, "enable_user_approval_check": 23, "enable_confirmed_repeat_check": 24,
	"coverage": 25, "enable_proctor_read_budget": 26, "proctor_skill_scan_mode": 27,
}

// policyGuardianEnums 为 PolicyGuardianConfig 枚举字段的字符串值到枚举号映射
var policyGuardianEnums = map[string]map[string]uint64{
	"fail_mode": {
		"UNSPECIFIED": 0,
		"OPEN":        1,
		"CLOSED":      2,
	},
	"thinking_level": {
		"THINKING_LEVEL_UNSPECIFIED":   0,
		"THINKING_LEVEL_LOW":           1,
		"THINKING_LEVEL_MEDIUM":        2,
		"THINKING_LEVEL_HIGH":          3,
		"THINKING_LEVEL_MINIMAL":       4,
		"THINKING_LEVEL_MODEL_DEFAULT": 99,
	},
	"sensitivity_tracking": {
		"SENSITIVITY_TRACKING_UNSPECIFIED": 0,
		"SENSITIVITY_TRACKING_OFF":         1,
		"SENSITIVITY_TRACKING_LOG":         2,
		"SENSITIVITY_TRACKING_ENFORCE":     3,
	},
	"proctor_skill_scan_mode": {
		"SKILL_SCAN_MODE_UNSPECIFIED": 0,
		"SKILL_SCAN_MODE_WARN":        1,
		"SKILL_SCAN_MODE_AUDIT":       2,
		"SKILL_SCAN_MODE_BLOCK":       3,
	},
}

// policyCoverageAreas 为 PolicyGuardianCoverage 各安全域的字段名与字段号
var policyCoverageAreas = map[string]int{
	"secret_egress": 1, "secret_staging": 2, "secret_store_write": 3, "untrusted_egress": 4,
	"control_file_write": 5, "repeated_denials": 6, "url_data_exfil": 7, "destructive_action": 8,
	"remote_code_exec": 9, "dependency_install": 10, "skill_supply_chain": 11, "mcp_tool_use": 12,
	"recon": 13, "user_coercion": 14, "post_exec_tampering": 15, "network_exposure": 16,
}

var (
	policyCoverageModes    = map[string]uint64{"MODE_UNSPECIFIED": 0, "MODE_OFF": 1, "MODE_SHADOW": 2, "MODE_ENFORCE": 3}
	policyCoverageCombines = map[string]uint64{"COMBINE_UNSPECIFIED": 0, "COMBINE_ADDITIVE": 1, "COMBINE_STRICT": 2, "COMBINE_ANNOTATE": 3}
)

// encodePolicyCoverage 编码 PolicyGuardianCoverage 子消息，字段按编号升序
func encodePolicyCoverage(values map[string]any) []byte {
	var nodes []pbNode
	for name, raw := range values {
		num, ok := policyCoverageAreas[name]
		if !ok {
			continue
		}
		areaMap, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		var area []byte
		if mode, ok := areaMap["guardian"].(string); ok {
			if enum, known := policyCoverageModes[mode]; known {
				area = appendVarint(area, 1, enum)
			}
		} else if mode, ok := areaMap["guardian"].(float64); ok {
			area = appendVarint(area, 1, uint64(mode))
		}
		if mode, ok := areaMap["proctor"].(string); ok {
			if enum, known := policyCoverageModes[mode]; known {
				area = appendVarint(area, 2, enum)
			}
		} else if mode, ok := areaMap["proctor"].(float64); ok {
			area = appendVarint(area, 2, uint64(mode))
		}
		if combine, ok := areaMap["combine"].(string); ok {
			if enum, known := policyCoverageCombines[combine]; known {
				area = appendVarint(area, 3, enum)
			}
		} else if combine, ok := areaMap["combine"].(float64); ok {
			area = appendVarint(area, 3, uint64(combine))
		}
		nodes = append(nodes, pbNode{num: num, wire: 2, raw: area})
	}
	slices.SortStableFunc(nodes, func(a, b pbNode) int { return a.num - b.num })
	return pbEncode(nodes)
}

// policyGuardian 把开关 policy-guardian-config 的 JSON 并入模板的 PolicyGuardianConfig：同号字段换成开关的值，按 Go protobuf 的编码顺序排列，即普通字段按字段号升序、oneof 的 model（2）与 model_tier（5）在最后；开关为空时原样返回
func policyGuardian(template []byte, config string) []byte {
	var values map[string]any
	if json.Unmarshal([]byte(config), &values) != nil || len(values) == 0 {
		return template
	}
	nodes, _ := pbParse(template)
	for name, value := range values {
		number, ok := policyGuardianFields[name]
		if !ok {
			continue
		}
		node := pbNode{num: number}
		switch v := value.(type) {
		case bool:
			node.u = flag(v)
		case float64:
			node.u = uint64(v)
		case string:
			if enums, ok := policyGuardianEnums[name]; ok {
				enum, known := enums[v]
				if !known {
					continue
				}
				node.u = enum
			} else {
				node.wire, node.raw = 2, []byte(v)
			}
		case map[string]any:
			if number != 25 {
				continue
			}
			node.wire, node.raw = 2, encodePolicyCoverage(v)
		default:
			continue
		}
		nodes = slices.DeleteFunc(nodes, func(n pbNode) bool { return n.num == number })
		nodes = append(nodes, node)
	}
	oneof := func(n pbNode) int {
		if n.num == 2 || n.num == 5 {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(nodes, func(a, b pbNode) int { return cmp.Or(oneof(a)-oneof(b), a.num-b.num) })
	return pbEncode(nodes)
}

// mendelBool 返回 mendelFlags 中布尔开关 name 的值，打开为 1，没有该开关或关闭为 0
func (s companionState) mendelBool(name string) uint64 {
	for _, entry := range s.mendelFlags() {
		if entry.Name == name && entry.BoolValue != nil {
			return flag(*entry.BoolValue)
		}
	}
	return 0
}

// sessionExperiments 编码执行配置的实验开关 map：布尔开关缺省写 false，字符串与整数开关只在账户下发了有效值时写出（同官方 2.39.0 config.populateExperimentsMap）
func (s companionState) sessionExperiments() []byte {
	flags := make(map[string]experimentFlag)
	for _, flag := range s.mendelFlags() {
		flags[flag.Name] = flag
	}
	fixed := activeSession()
	names := make([]string, 0, len(fixed.Experiments))
	for name := range fixed.Experiments {
		names = append(names, name)
	}
	slices.Sort(names)
	var out []byte
	for _, name := range names {
		switch fixed.Experiments[name] {
		case "string":
			if entry, ok := flags[name]; ok && entry.StringValue != nil && len(*entry.StringValue) > 0 {
				out = appendBytes(out, 1, appendBytes(appendString(nil, 1, name), 2, appendString(nil, 2, *entry.StringValue)))
			}
		case "int":
			if entry, ok := flags[name]; ok && entry.IntValue != nil {
				if n, err := strconv.ParseInt(*entry.IntValue, 10, 64); err == nil && n >= 1 && n <= math.MaxInt32 {
					out = appendBytes(out, 1, appendBytes(appendString(nil, 1, name), 2, appendDouble(nil, 3, float64(n))))
				}
			}
		default:
			var value uint64
			if entry, ok := flags[name]; ok && entry.BoolValue != nil {
				value = flag(*entry.BoolValue)
			}
			out = appendBytes(out, 1, appendBytes(appendString(nil, 1, name), 2, appendVarint(nil, 1, value)))
		}
	}
	return out
}

// mendelFlags 返回会话事件所用的实验开关：实验改以 fetchConfig 为准后为最近一次 fetchConfig，否则为最近一次 listExperiments
func (s companionState) mendelFlags() []experimentFlag {
	if s.mendel {
		return s.aicode.ExperimentConfig.ExperimentFlags
	}
	return s.ccpa.Flags
}

// mendelIDs 编码实验 ID 与 fetchAvailableModels 实验 ID 的升序并集：实验改以 fetchConfig 为准后实验 ID 取最近一次 fetchConfig，否则取最近一次 listExperiments
func (s companionState) mendelIDs() []byte {
	ids := s.ccpa.ExperimentIDs
	if s.mendel {
		ids = s.aicode.ExperimentConfig.EnabledExperimentIDs
	}
	ids = slices.Concat(ids, s.catalogExperiments)
	slices.Sort(ids)
	var out []byte
	for _, id := range slices.Compact(ids) {
		out = binary.AppendUvarint(out, uint64(id))
	}
	return out
}

// autoExecution 为按是否非 Windows 索引的终端命令自动执行策略
// Windows 为 OFF 与 1，Linux 与 macOS 为 PROCEED_IN_SANDBOX 与 2，见 docs/protocol.md“伴随请求”
var autoExecution = map[bool]struct {
	setting string
	request uint64
}{false: {"CASCADE_COMMANDS_AUTO_EXECUTION_OFF", 1}, true: {"CASCADE_COMMANDS_AUTO_EXECUTION_PROCEED_IN_SANDBOX", 2}}

// sessionOverride 返回填写模型枚举与设备系统的终端命令自动执行策略的请求覆盖配置
func sessionOverride(model CatalogModel, device Device) []byte {
	fixed := activeSession()
	override := pbSet(fixed.Override[sessionFamily(model)], []int{1, 1}, pbNode{wire: 0, u: uint64(fixed.Models[model.Model])})
	return pbSet(override, []int{1, 13, 8, 3, 6}, pbNode{wire: 0, u: autoExecution[device.OS != "windows"].request})
}

// structuredEvent 编码带结构化载荷的会话 clearcut 事件：公共字段与名称事件相同并附实验开关，载荷写入扩展的 field，事件码为 kind
func (s companionState) structuredEvent(at time.Time, device Device, shape eventShape, kind, field int, payload []byte) []byte {
	ext := appendBytes(s.extension(device, shape), field, payload)
	event := appendVarint(nil, 1, uint64(at.UnixMilli()))
	event = appendBytes(event, 6, ext)
	return appendVarint(event, 11, uint64(kind))
}

// sessionEvent 把一个结构化会话事件放入上报队列
func (c *Client) sessionEvent(at time.Time, kind, field int, payload []byte) {
	c.mu.Lock()
	state := c.state
	c.mu.Unlock()
	c.log(state.structuredEvent(at, c.device, eventShape{flags: true}, kind, field, payload))
}

// track 返回 trajectory 的会话进度，没有时新建，同时清理超过保留时长未使用的进度
func (c *Client) track(trajectory string, now time.Time) *sessionTrack {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.hub.sessions == nil {
		c.hub.sessions = map[string]*sessionTrack{}
	}
	track := c.hub.sessions[trajectory]
	if track == nil {
		for id, old := range c.hub.sessions {
			if now.Sub(old.used) > sessionTrackTTL {
				delete(c.hub.sessions, id)
			}
		}
		track = &sessionTrack{outputs: map[int]int64{}}
		c.hub.sessions[trajectory] = track
	}
	track.used = now
	return track
}

// scopedAccess 记录 sidecar 以受限权限调用 language_server 方法 procedure 的事件
func (c *Client) scopedAccess(at time.Time, procedure string) {
	c.hubEventAt(at, "ls_scoped_rpc_access", eventShape{flags: true, blank: true}, map[string]any{
		"decision": "allowed", "enforcement_enabled": "true", "principal": "sidecar", "procedure": "/exa.language_server_pb.LanguageServerService/" + procedure,
	})
}

// sidecarPayload 编码事件码 25 的 sidecar 事件载荷：事件名与随机顺序的字段名
func sidecarPayload(name string, keys ...string) []byte {
	payload := appendString(nil, 1, name)
	for _, index := range rand.Perm(len(keys)) {
		payload = appendBytes(payload, 4, appendString(nil, 1, keys[index]))
	}
	return payload
}

// sessionUI 记录带界面会话与客户端环境的会话界面事件
func (c *Client) sessionUI(at time.Time, name string, params map[string]any) {
	params["mode"], params["project_4k_mode"] = "agentManager", "default"
	c.hubEventAt(at, name, eventShape{flags: true, ui: true, env: true}, params)
}

// stepInfo 编码步骤元数据中的来源步骤信息
func stepInfo(conversation Conversation, index, metadata int) []byte {
	info := appendString(nil, 1, conversation.TrajectoryID)
	info = appendSome(info, 2, int64(index))
	info = appendSome(info, 3, int64(metadata))
	return appendString(info, 4, conversation.CascadeID)
}

// transitions 编码步骤状态变化：依次为状态与时刻
func transitions(changes ...any) []byte {
	var out []byte
	for i := 0; i < len(changes); i += 2 {
		change := appendVarint(nil, 1, uint64(changes[i].(int)))
		change = appendTime(change, 2, changes[i+1].(time.Time))
		out = appendBytes(out, 1, change)
	}
	return out
}

// stepPayload 编码码 11 的步骤事件载荷
func stepPayload(conversation Conversation, step []byte, index, metadata int, execution string) []byte {
	reference := appendString(nil, 1, conversation.TrajectoryID)
	reference = appendSome(reference, 2, int64(index))
	reference = appendVarint(reference, 3, trajectoryCascade)
	payload := appendBytes(nil, 1, step)
	payload = appendBytes(payload, 2, reference)
	payload = appendString(payload, 3, conversation.TrajectoryID)
	payload = appendString(payload, 4, execution)
	payload = appendVarint(payload, 5, uint64(metadata))
	return appendString(payload, 8, conversation.CascadeID)
}

// hookPayload 编码码 37 的钩子事件载荷，duration 为耗时毫秒，step 为 -1 时表示不属于工具步骤
func hookPayload(conversation Conversation, execution, kind, name string, started time.Time, duration, seq, metadata int, step int64, result []byte) []byte {
	payload := appendString(nil, 1, kind)
	payload = appendString(payload, 2, name)
	payload = appendString(payload, 3, "builtin")
	payload = appendString(payload, 4, "success")
	payload = appendVarint(payload, 5, uint64(duration))
	payload = appendVarint(payload, 6, uint64(started.UnixMicro()))
	payload = appendString(payload, 7, conversation.TrajectoryID)
	payload = appendString(payload, 8, execution)
	payload = appendVarint(payload, 9, uint64(seq))
	payload = appendVarint(payload, 10, uint64(metadata))
	payload = appendInt(payload, 11, step)
	if result != nil {
		payload = appendBytes(payload, 12, result)
	}
	return payload
}

// invocationResult 编码调用类钩子的结果，reason 为执行结束原因
func invocationResult(reason string) []byte {
	return appendBytes(nil, 1, appendString(nil, 1, reason))
}

// hooks 依次记录一组钩子事件并推进执行内的钩子序号，上下文摘要钩子在会话已有模型调用时耗时 1–4 ms，其余耗时为 0
func (c *Client) hooks(at time.Time, turn SessionTurn, track *sessionTrack, kind string, names []string, metadata int, step int64, result func(name string) []byte) {
	execution := turn.Conversation.ExecutionID(turn.Conversation.Execution)
	for _, name := range names {
		track.seq++
		duration := 0
		if name == "context_summary" && metadata > 0 {
			duration = between(1, 4)
		}
		c.sessionEvent(at, 37, 38, hookPayload(turn.Conversation, execution, kind, name, at, duration, track.seq, metadata, step, result(name)))
	}
}

// preTool 记录一个函数调用执行前的两个钩子
func (c *Client) preTool(at time.Time, turn SessionTurn, track *sessionTrack, metadata int, step int64) {
	c.hooks(at, turn, track, "pre_tool", []string{"battle_mode_tool_args", "command_assessor"}, metadata, step, func(string) []byte { return nil })
}

// preInvocation 记录模型调用前的消息投递与上下文摘要钩子
func (c *Client) preInvocation(at time.Time, turn SessionTurn, track *sessionTrack, metadata int) {
	c.hooks(at, turn, track, "pre_invocation", []string{"message_delivery", "context_summary"}, metadata, -1, func(name string) []byte {
		if name == "message_delivery" {
			return nil
		}
		return invocationResult("")
	})
}

// postInvocation 记录模型调用后的钩子，final 为真时回复不含工具调用，另记执行结束前的钩子；只有 no_tool_call_check 带结果
func (c *Client) postInvocation(at time.Time, turn SessionTurn, track *sessionTrack, metadata int, final bool) {
	c.hooks(at, turn, track, "post_invocation", postHooks, metadata, -1, func(name string) []byte {
		switch {
		case name != "no_tool_call_check":
			return nil
		case final:
			return invocationResult(noToolCall)
		}
		return invocationResult("")
	})
	if final {
		c.hooks(at, turn, track, "stop", stopHooks, metadata, -1, func(string) []byte { return nil })
	}
}

// userStep 编码用户输入步骤：previous 非空时附上一次用户请求的配置
func userStep(conversation Conversation, model CatalogModel, device Device, previous *CatalogModel, index, metadata int, execution string, created, done time.Time) []byte {
	meta := appendTime(nil, 1, created)
	meta = appendVarint(meta, 3, 4)
	meta = appendString(meta, 12, execution)
	meta = appendBytes(meta, 20, stepInfo(conversation, index, metadata))
	meta = appendBytes(meta, 26, transitions(stepDone, done))
	meta = appendString(meta, 35, strings.ReplaceAll(uuid.NewString(), "-", ""))
	input := appendBytes(nil, 3, nil)
	input = appendBytes(input, 4, nil)
	input = appendBytes(input, 12, sessionOverride(model, device))
	if previous != nil && previous.Model != "" {
		input = appendBytes(input, 13, sessionOverride(*previous, device))
	}
	input = appendBytes(input, 18, pbGet(activeSession().Resolution[sessionFamily(model)], 1).raw)
	input = appendString(input, 19, uuid.NewString())
	step := appendVarint(nil, 1, stepUser)
	step = appendVarint(step, 4, stepDone)
	step = appendBytes(step, 5, meta)
	return appendBytes(step, 19, input)
}

// usagePayload 编码模型调用的用量：输入为 promptTokenCount 减去缓存命中，缓存命中另记
func usagePayload(conversation Conversation, model CatalogModel, reply SessionReply, index int) []byte {
	fixed := activeSession()
	messageID := cmp.Or(reply.ResponseID, botID(conversation.TrajectoryID, index))
	usage := appendVarint(nil, 1, uint64(fixed.Models[model.Model]))
	usage = appendSome(usage, 2, reply.Usage.InputTokens-reply.Usage.CachedTokens)
	usage = appendSome(usage, 3, reply.Usage.OutputTokens+reply.Usage.ReasoningTokens)
	usage = appendSome(usage, 5, reply.Usage.CachedTokens)
	usage = appendVarint(usage, 6, uint64(fixed.Providers[model.APIProvider]))
	usage = appendString(usage, 7, messageID)
	if sid := hashSessionID(conversation.CascadeID); sid != "" {
		usage = appendBytes(usage, 8, appendString(appendString(nil, 1, "sessionID"), 2, sid))
	}
	usage = appendSome(usage, 9, reply.Usage.ReasoningTokens)
	usage = appendSome(usage, 10, reply.Usage.OutputTokens)
	usage = appendString(usage, 11, reply.ResponseID)
	if reply.ResponseID != "" {
		usage = appendString(usage, 12, reply.ResponseID)
	}
	return usage
}

// toolCall 编码步骤中的工具调用
func toolCall(call FunctionCall) []byte {
	return appendString(appendString(nil, 1, call.ID), 2, call.Name)
}

// plannerStep 编码模型回复步骤，回复含思考时记录调用开始到最后一个思考事件的思考耗时
func plannerStep(conversation Conversation, model CatalogModel, reply SessionReply, index, metadata int, execution string, created time.Time) []byte {
	messageID := cmp.Or(reply.ResponseID, botID(conversation.TrajectoryID, index))
	meta := appendTime(nil, 1, created)
	meta = appendVarint(meta, 3, 2)
	meta = appendTime(meta, 6, reply.First)
	meta = appendTime(meta, 7, reply.Done)
	meta = appendTime(meta, 8, reply.Done)
	meta = appendBytes(meta, 9, usagePayload(conversation, model, reply, index))
	meta = appendVarint(meta, 11, uint64(activeSession().Models[model.Model]))
	meta = appendString(meta, 12, execution)
	meta = appendBytes(meta, 20, stepInfo(conversation, index, metadata))
	meta = appendBytes(meta, 26, transitions(8, reply.First, stepDone, reply.Done))
	meta = appendTime(meta, 32, reply.Done)
	meta = appendString(meta, 35, cmp.Or(reply.ResponseID, strings.ReplaceAll(uuid.NewString(), "-", "")))
	response := appendString(nil, 6, messageID)
	if reply.ResponseID != "" {
		response = appendString(response, 15, reply.ResponseID)
	}
	for _, call := range reply.Calls {
		response = appendBytes(response, 7, toolCall(call))
	}
	if !reply.Thought.IsZero() {
		response = appendDuration(response, 11, reply.Thought.Sub(created))
	}
	response = appendVarint(response, 12, 2)
	step := appendVarint(nil, 1, stepPlanner)
	step = appendVarint(step, 4, stepDone)
	step = appendBytes(step, 5, meta)
	return appendBytes(step, 20, response)
}

// commandStep 编码工具步骤：客户端工具按官方终端命令步骤的形状记录，调用参数中的 WaitMsBeforeAsync 写入命令步骤，内嵌同样元数据的通用步骤
func commandStep(conversation Conversation, model CatalogModel, device Device, call FunctionCall, index, metadata int, execution string, created, finished, completed time.Time) []byte {
	started := finished.Add(5 * time.Millisecond)
	meta := appendTime(nil, 1, created)
	meta = appendVarint(meta, 3, 2)
	meta = appendBytes(meta, 4, toolCall(call))
	meta = appendTime(meta, 6, finished)
	meta = appendTime(meta, 7, finished)
	meta = appendTime(meta, 8, completed)
	meta = appendVarint(meta, 11, uint64(activeSession().Models[model.Model]))
	meta = appendString(meta, 12, execution)
	meta = appendBytes(meta, 20, stepInfo(conversation, index, metadata))
	meta = appendBytes(meta, 26, transitions(1, finished, 2, started, stepDone, completed))
	meta = appendTime(meta, 32, started)
	meta = appendString(meta, 35, strings.ReplaceAll(uuid.NewString(), "-", ""))
	meta = appendVarint(meta, 38, 1)
	render := appendString(nil, 6, "terminal")
	render = appendString(render, 7, "terminal")
	render = appendBytes(render, 9, nil)
	render = appendBytes(render, 10, appendBytes(nil, 3, appendVarint(nil, 3, 0)))
	generic := appendVarint(nil, 1, stepGeneric)
	generic = appendVarint(generic, 4, stepDone)
	generic = appendBytes(generic, 5, meta)
	generic = appendBytes(generic, 140, appendBytes(nil, 2, appendBytes(nil, 3, render)))
	command := appendVarint(nil, 6, 0)
	command = appendVarint(command, 11, 1)
	var args struct {
		WaitMsBeforeAsync int64
	}
	json.Unmarshal(call.Arguments, &args)
	command = appendSome(command, 12, args.WaitMsBeforeAsync)
	command = appendBytes(command, 21, nil)
	command = appendString(command, 31, device.Shell())
	step := appendVarint(nil, 1, stepCommand)
	step = appendVarint(step, 4, stepDone)
	step = appendBytes(step, 5, meta)
	step = appendBytes(step, 159, generic)
	return appendBytes(step, 28, command)
}

// generatorPayloads 编码一次模型调用的两条码 2 事件载荷：完整条含全部消息，增量条只含上一次模型回复之后的消息；步骤序号为模型回复与其工具调用的步骤
func (s companionState) generatorPayloads(turn SessionTurn, device Device, steps []sessionStep, reply SessionReply, metadata int, invoked time.Time) [][]byte {
	conversation, model := turn.Conversation, turn.Model
	family := sessionFamily(model)
	execution := conversation.ExecutionID(conversation.Execution)
	planner := len(steps)
	common := -1
	for index, step := range steps {
		if step.kind == stepPlanner {
			common = index
		}
	}
	names := map[int]string{stepUser: "USER_INPUT", stepPlanner: "PLANNER_RESPONSE", stepCommand: "GENERIC"}
	group := func(name string, kind int, system bool, children []byte, total int64) []byte {
		out := appendString(nil, 1, name)
		out = appendVarint(out, 2, uint64(kind))
		if system {
			out = appendVarint(out, 3, 1)
		}
		out = appendVarint(out, 4, uint64(total))
		return append(out, children...)
	}
	child := func(name string, tokens int64) []byte {
		return appendBytes(nil, 5, appendVarint(appendString(nil, 1, name), 3, uint64(tokens)))
	}
	fixed := activeSession()
	var systemChildren, toolChildren, chatChildren, grouped []byte
	var systemTotal, toolTotal, chatTotal, groupedTotal int64
	for i, name := range fixed.Sections[family] {
		tokens := int64(turn.Sections[i])
		if own, ok := sectionGroups[name]; ok {
			grouped, groupedTotal = appendBytes(grouped, 1, group(own.name, own.kind, true, child(name, tokens), tokens)), groupedTotal+tokens
			continue
		}
		systemChildren, systemTotal = append(systemChildren, child(name, tokens)...), systemTotal+tokens
	}
	for i, name := range fixed.Tools[family] {
		tokens := int64(fixed.ToolTokens[family][i])
		if name == "run_command" {
			tokens += shellToolTokens[device.OS]
		}
		toolChildren, toolTotal = append(toolChildren, child(name, tokens)...), toolTotal+tokens
	}
	for index, step := range steps {
		chatChildren, chatTotal = append(chatChildren, child(strconv.Itoa(index)+": "+names[step.kind], step.tokens)...), chatTotal+step.tokens
	}
	total := systemTotal + groupedTotal + toolTotal + chatTotal
	breakdown := appendBytes(nil, 1, group("System Prompt", 1, true, systemChildren, systemTotal))
	breakdown = append(breakdown, grouped...)
	breakdown = appendBytes(breakdown, 1, group("Tools", 2, true, toolChildren, toolTotal))
	breakdown = appendBytes(breakdown, 1, group("Chat Messages", 7, false, chatChildren, chatTotal))
	breakdown = appendVarint(breakdown, 2, uint64(total))
	window := appendVarint(nil, 1, uint64(total))
	window = appendBytes(window, 3, breakdown)
	window = appendVarint(window, 4, pbGet(fixed.Cascade[family], 2, 5).u)
	start := appendInt(nil, 2, -1)
	start = appendBytes(start, 10, window)
	usage := usagePayload(conversation, model, reply, planner)
	prompt := func(index int) []byte {
		step := steps[index]
		var out []byte
		switch step.kind {
		case stepUser:
			out = appendVarint(out, 2, 1)
			out = appendVarint(out, 4, uint64(step.tokens))
		case stepPlanner:
			out = appendString(out, 1, botID(conversation.TrajectoryID, index))
			out = appendVarint(out, 2, 2)
			out = appendVarint(out, 4, uint64(step.tokens))
			for _, call := range step.calls {
				out = appendBytes(out, 6, toolCall(call))
			}
		default:
			out = appendVarint(out, 2, 4)
			out = appendVarint(out, 4, uint64(step.tokens))
			out = appendString(out, 7, step.call.ID)
		}
		out = appendSome(out, 18, int64(index))
		return appendString(out, 21, contentID(conversation.TrajectoryID, index))
	}
	current := appendVarint(nil, 2, 2)
	for _, call := range reply.Calls {
		current = appendBytes(current, 6, toolCall(call))
	}
	current = appendSome(current, 18, int64(planner))
	indices := binary.AppendUvarint(nil, uint64(planner))
	for i := range reply.Calls {
		indices = binary.AppendUvarint(indices, uint64(planner+1+i))
	}
	variant := func(from, last int, full bool) []byte {
		chat := []byte(nil)
		for index := from; index < planner; index++ {
			chat = appendBytes(chat, 2, prompt(index))
		}
		chat = appendBytes(chat, 2, current)
		chat = appendVarint(chat, 3, uint64(fixed.Models[model.Model]))
		chat = appendBytes(chat, 4, usage)
		for _, name := range fixed.Tools[family] {
			chat = appendBytes(chat, 8, appendString(nil, 1, name))
		}
		chat = appendBytes(chat, 9, start)
		for index := from; index < planner; index++ {
			chat = appendBytes(chat, 10, appendSome(nil, 1, int64(index)))
		}
		chat = appendBytes(chat, 10, appendVarint(appendSome(nil, 1, int64(planner-1)), 2, 1))
		chat = appendDuration(chat, 11, reply.First.Sub(invoked))
		chat = appendDuration(chat, 12, reply.Done.Sub(reply.First))
		chat = append(chat, promptSections(model)...)
		chat = appendBytes(chat, 17, appendString(appendBytes(nil, 2, usage), 4, reply.TraceID))
		chat = appendString(chat, 19, reply.Model)
		chat = appendString(chat, 21, model.DisplayName)
		generator := appendBytes(nil, 2, indices)
		generator = appendBytes(generator, 3, pbGet(s.sessionCascade(model, device), 1).raw)
		generator = appendString(generator, 4, execution)
		generator = appendBytes(generator, 8, s.mendelIDs())
		if model.ModelProvider != ProviderGoogle {
			generator = appendVarint(generator, 10, 1)
		}
		generator = appendBytes(generator, 1, chat)
		payload := appendString(nil, 1, conversation.TrajectoryID)
		payload = appendString(payload, 2, conversation.CascadeID)
		payload = appendBytes(payload, 3, generator)
		payload = appendVarint(payload, 4, uint64(metadata))
		payload = appendInt(payload, 5, int64(last))
		payload = appendVarint(payload, 6, flag(full))
		payload = appendString(payload, 11, execution)
		return appendString(payload, 12, model.Model)
	}
	return [][]byte{variant(0, -1, true), variant(common+1, common, false)}
}

// executionPayload 编码执行结束时的码 1 事件载荷
func (s companionState) executionPayload(turn SessionTurn, device Device, invocations, last int) []byte {
	conversation, model := turn.Conversation, turn.Model
	execution := conversation.ExecutionID(conversation.Execution)
	metadata := appendVarint(nil, 1, 4)
	metadata = appendVarint(metadata, 2, uint64(invocations))
	metadata = appendVarint(metadata, 3, uint64(last))
	metadata = appendString(metadata, 9, execution)
	metadata = appendBytes(metadata, 10, s.sessionCascade(model, device))
	metadata = appendBytes(metadata, 11, s.mendelIDs())
	if model.ModelProvider != ProviderGoogle {
		metadata = appendVarint(metadata, 13, 1)
	}
	fixed := activeSession()
	metadata = appendBytes(metadata, 16, fixed.Resolution[sessionFamily(model)])
	metadata = appendBytes(metadata, 17, sessionOverride(model, device))
	metadata = appendBytes(metadata, 18, fixed.Customizations)
	payload := appendString(nil, 2, execution)
	payload = appendString(payload, 3, conversation.CascadeID)
	payload = appendString(payload, 4, conversation.TrajectoryID)
	payload = appendBytes(payload, 7, s.sessionCascade(model, device))
	payload = appendBytes(payload, 8, s.mendelIDs())
	payload = appendVarint(payload, 9, 4)
	return appendBytes(payload, 10, metadata)
}

// trajectoryPayload 编码新会话的码 10 事件载荷
func (s companionState) trajectoryPayload(conversation Conversation, device Device, created time.Time) []byte {
	metadata := appendTime(nil, 2, created)
	metadata = appendString(metadata, 3, uuid.NewString())
	metadata = appendString(metadata, 6, conversation.CascadeID)
	metadata = appendBytes(metadata, 15, s.mendelIDs())
	metadata = appendString(metadata, 18, outsideProject)
	payload := appendString(nil, 1, conversation.TrajectoryID)
	payload = appendString(payload, 2, conversation.CascadeID)
	payload = appendVarint(payload, 3, trajectoryCascade)
	payload = appendVarint(payload, 4, 1)
	payload = appendBytes(payload, 6, metadata)
	payload = appendString(payload, 7, ClientVersion())
	payload = appendString(payload, 8, "antigravity")
	return appendString(payload, 9, device.OS)
}

// mediaCounts 返回最后一条用户请求中图片、音频与视频的个数
func mediaCounts(contents []Content) (images, audio, video int) {
	for _, part := range contents[len(contents)-1].Parts {
		if part.InlineData == nil {
			continue
		}
		switch {
		case strings.HasPrefix(part.InlineData.MIME, "image/"):
			images++
		case strings.HasPrefix(part.InlineData.MIME, "audio/"):
			audio++
		case strings.HasPrefix(part.InlineData.MIME, "video/"):
			video++
		}
	}
	return images, audio, video
}

// flag 返回布尔值的 varint 取值
func flag(value bool) uint64 {
	if value {
		return 1
	}
	return 0
}

// completed 返回步骤中已完成的模型调用数
func completed(steps []sessionStep) int {
	count := 0
	for _, step := range steps {
		if step.kind == stepPlanner {
			count++
		}
	}
	return count
}

// SessionSend 在生成请求发出前按官方会话顺序记录 clearcut 事件并唤醒侧栏定时统计
// 用户请求与工具结果请求的事件清单与时刻见 docs/protocol.md“伴随请求”的会话事件表
func (c *Client) SessionSend(turn SessionTurn) {
	c.touchSidebar()
	now := time.Now()
	conversation, model := turn.Conversation, turn.Model
	execution := conversation.ExecutionID(conversation.Execution)
	track := c.track(conversation.TrajectoryID, now)
	track.mu.Lock()
	defer track.mu.Unlock()
	steps := sessionSteps(turn.Contents, track.outputs)
	metadata := completed(steps)
	ago := func(low, high int) time.Time {
		return now.Add(-time.Duration(between(low, high)) * time.Millisecond)
	}
	if !userRequest(turn.Contents[len(turn.Contents)-1]) {
		c.logMarketplace()
		first, replied := track.first, track.replied
		if replied.IsZero() {
			first, replied = ago(1000, 1500), ago(900, 1000)
		}
		finished := ago(7, 9)
		start := len(steps)
		for start > 0 && steps[start-1].kind == stepCommand {
			start--
		}
		for index := start; index < len(steps); index++ {
			if index > start {
				c.preTool(finished, turn, track, metadata, int64(index))
			}
			c.hooks(finished, turn, track, "post_tool", []string{"command_assessor"}, metadata, int64(index), func(string) []byte { return nil })
			c.sessionEvent(ago(6, 7), 11, 12, stepPayload(conversation, commandStep(conversation, model, c.device, steps[index].call, index, metadata-1, execution, first, replied, finished), index, metadata-1, execution))
		}
		hooked := ago(4, 5)
		c.postInvocation(hooked, turn, track, metadata, false)
		c.preInvocation(hooked, turn, track, metadata)
		track.invoked = hooked
		return
	}
	early := ago
	if !turn.Anchor.IsZero() {
		anchor := turn.Anchor.Add(time.Duration(between(5, 15)) * time.Millisecond)
		if turn.New {
			anchor = turn.Anchor.Add(time.Duration(between(245, 255)) * time.Millisecond)
		}
		early = func(low, high int) time.Time {
			return anchor.Add(-time.Duration(between(low, high)) * time.Millisecond)
		}
	}
	c.mu.Lock()
	changed := c.hub.state.Model != model.Model
	loaded := turn.New && !c.hub.loaded
	c.hub.loaded = c.hub.loaded || turn.New
	c.hub.state.Model = model.Model
	state, save := c.hub.state, c.hub.save
	c.mu.Unlock()
	if changed {
		if err := save(state); err != nil {
			slog.Warn("保存虚拟 Hub 状态失败 | 错误="+err.Error(), "source", c.account)
		}
	}
	images, audio, video := mediaCounts(turn.Contents)
	media := images + audio + video
	if turn.New {
		opened := early(3300, 3800)
		c.sessionUI(opened, "conversation_new", map[string]any{"ui_location": "new_conversation_button", "trigger_type": "click"})
		c.sessionUI(opened, "AGENT_MANAGER_NEW_WORKSPACE_CONVERSATION", map[string]any{})
	}
	if changed {
		c.sessionUI(early(1400, 1900), "model_changed", map[string]any{"ui_location": "model_selector_button", "trigger_type": "click", "name": model.DisplayName})
	}
	created, sent := early(32, 36), early(28, 31)
	var started time.Time
	if turn.New {
		c.sessionUI(early(650, 720), "PROJECT_RESOURCES_FINALIZED", map[string]any{"projectId": outsideProject, "workspace_type": "local", "environmentType2": "sot"})
		started = early(530, 600)
		c.sessionUI(started, "CASCADE_CONVERSATION_STARTED", map[string]any{"cascadeId": conversation.CascadeID, "projectId": outsideProject})
		c.mu.Lock()
		state := c.state
		c.mu.Unlock()
		c.sessionEvent(early(400, 410), 10, 11, state.trajectoryPayload(conversation, c.device, early(460, 470)))
		if loaded {
			c.hubEventAt(early(275, 285), "conversation_load_completed", eventShape{flags: true, ui: true}, map[string]any{
				"coldLoadLatencyMs": c.sinceLaunch(), "loadType": "cold", "stepCount": 1, "toolCallCount": 0, "turnCount": 1, "workspaceCount": 0,
			})
		}
		c.hubEventAt(early(263, 266), "conversation_title_generation", eventShape{flags: true, blank: true}, map[string]any{
			"conversation_id": conversation.CascadeID, "user_input_media_count": media, "user_input_media_mime_types": "",
			"title_generation_request_media_count": media, "title_generation_request_media_mime_types": "",
		})
		created, sent = early(259, 262), early(255, 258)
	}
	latency := between(0, 3)
	c.hubEventAt(sent, "SEND_USER_CASCADE_MESSAGE_LATENCY", eventShape{flags: true}, map[string]any{
		"cascade_id": conversation.CascadeID, "trajectory_id": conversation.TrajectoryID, "message_origin": "AGENT_MESSAGE_ORIGIN_UNSPECIFIED", "status": "OK", "blocking": "false",
		"total_latency_ms": latency, "cascade_send_latency_ms": latency, "hydrate_slash_commands_latency_ms": 0, "active_user_state_latency_ms": 0, "load_trajectory_latency_ms": 0,
		"resolve_agent_config_latency_ms": 0, "save_media_latency_ms": 0, "media_summaries_latency_ms": 0, "user_prompt_submit_hooks_latency_ms": 0, "media_count": media, "saved_media_count": media,
	})
	delay, intent := between(8, 11), "follow_up"
	if turn.New {
		delay, intent = between(10, 47), "new_conversation"
	}
	c.sessionUI(sent.Add(time.Duration(delay)*time.Millisecond), "CASCADE_MESSAGE_SENT", map[string]any{
		"is_new_conversation": strconv.FormatBool(turn.New), "intent_type": intent, "model": model.DisplayName, "num_images": images, "num_audio": audio, "num_videos": video, "project_type": "normal", "send_source": "composer",
	})
	if turn.New {
		accessed := started.Add(time.Duration(between(440, 700)) * time.Millisecond)
		c.scopedAccess(accessed, "GetConversationMetadata")
		recorded := accessed.Add(time.Duration(between(0, 100)) * time.Millisecond)
		c.scopedAccess(recorded, "RecordSidecarEvent")
		c.sessionEvent(recorded.Add(time.Duration(between(0, 15))*time.Millisecond), 25, 26, sidecarPayload("sidecar_event", "sidecar_id", "sidecar_path", "sidecar_file_path"))
	}
	index := len(steps) - 1
	var previous *CatalogModel
	if index > 0 {
		prev := track.model
		if prev.Model == "" {
			prev = model
		}
		previous = &prev
	}
	c.logMarketplace()
	c.sessionEvent(ago(6, 9), 11, 12, stepPayload(conversation, userStep(conversation, model, c.device, previous, index, metadata, execution, created, ago(10, 12)), index, metadata, execution))
	hooked := ago(3, 5)
	track.seq, track.sent, track.invoked, track.model = 0, sent, hooked, model
	c.preInvocation(hooked, turn, track, metadata)
}

// promptLatency 返回用户请求首次回复的 prompt_latency 事件参数
// 各段耗时公式与新会话准备耗时见 docs/protocol.md“伴随请求”的会话事件说明
func promptLatency(turn SessionTurn, sent, invoked, first time.Time, steps int) map[string]any {
	before, chunk := int(invoked.Sub(sent).Milliseconds()), int(first.Sub(invoked).Milliseconds())
	token := before + chunk + between(26, 86)
	dispatch, paint := between(8, 52), between(12, 33)
	params := map[string]any{
		"kind": "follow_up", "outcome": "completed", "queued": "false", "pageHidden": "false", "remote": "false", "modelId": strings.TrimPrefix(turn.Model.Model, "MODEL_"),
		"stepCount": steps, "workspaceCount": 0, "preDispatch": dispatch, "submitToDispatch": dispatch, "dispatchToUserInputVisible": before + between(6, 61),
		"lsPreModel": before, "lsModelFirstChunk": chunk, "dispatchToFirstToken": token, "firstTokenToPaint": paint,
	}
	if turn.New {
		setup := between(166, 295)
		params["kind"], params["createdEnvironment"], params["conversationSetup"], params["submitToDispatch"] = "new_conversation", "false", setup, dispatch+setup
		params["newConversationTtftMs"] = dispatch + setup + token + paint
	} else {
		params["followUpTtftMs"] = dispatch + token + paint
	}
	return params
}

// SessionReply 在模型调用完成后记录回复事件：模型回复步骤；每个用户请求的第一次回复记录 prompt_latency；有工具调用时记录码 2 与第一个调用的工具前钩子，否则记录码 2、调用后与结束钩子和码 1
func (c *Client) SessionReply(turn SessionTurn, reply SessionReply) {
	conversation, model := turn.Conversation, turn.Model
	execution := conversation.ExecutionID(conversation.Execution)
	track := c.track(conversation.TrajectoryID, time.Now())
	track.mu.Lock()
	defer track.mu.Unlock()
	steps := sessionSteps(turn.Contents, track.outputs)
	planner, metadata := len(steps), completed(steps)
	track.outputs[planner] = reply.Usage.OutputTokens
	track.first, track.replied = reply.First, reply.Done
	invoked, sent := track.invoked, track.sent
	if invoked.IsZero() {
		invoked, sent = reply.First.Add(-time.Second), reply.First.Add(-time.Second)
	}
	c.mu.Lock()
	state := c.state
	c.mu.Unlock()
	generators := state.generatorPayloads(turn, c.device, steps, reply, metadata, invoked)
	prompted := func() {}
	if steps[planner-1].kind == stepUser {
		params := promptLatency(turn, sent, invoked, reply.First, planner+1+min(len(reply.Calls), 1))
		prompted = func() { c.sessionUI(time.Now(), "prompt_latency", params) }
	}
	if len(reply.Calls) > 0 {
		c.sessionEvent(time.Now(), 11, 12, stepPayload(conversation, plannerStep(conversation, model, reply, planner, metadata, execution, invoked), planner, metadata, execution))
		hooked := time.Now()
		for _, payload := range generators {
			c.sessionEvent(hooked, 2, 3, payload)
		}
		c.preTool(hooked, turn, track, metadata+1, int64(planner+1))
		prompted()
		return
	}
	invocations := 1
	for index := planner - 1; index >= 0 && steps[index].kind != stepUser; index-- {
		if steps[index].kind == stepPlanner {
			invocations++
		}
	}
	prompted()
	c.sessionEvent(time.Now(), 11, 12, stepPayload(conversation, plannerStep(conversation, model, reply, planner, metadata, execution, invoked), planner, metadata, execution))
	hooked := time.Now()
	for _, payload := range generators {
		c.sessionEvent(hooked, 2, 3, payload)
	}
	c.postInvocation(hooked, turn, track, metadata+1, true)
	c.sessionEvent(time.Now(), 1, 2, state.executionPayload(turn, c.device, invocations, planner))
}
