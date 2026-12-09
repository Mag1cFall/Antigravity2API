package prompt

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/Mag1cFall/Antigravity2API/internal/antigravity"
	"github.com/Mag1cFall/Antigravity2API/rules"
)

// ruleSet 保存一组拒绝句正则及字面短语的 ASCII 多模式快速预筛
type ruleSet struct {
	regexes     []*regexp.Regexp
	phraseRegex *regexp.Regexp
	prefilter   *asciiAC
}

// Rejected 是解析后的上游拒绝句规则：上游见到即以不带 reason 的 429 拒绝请求的文字，system 匹配客户端系统提示，user 匹配 user 轮
type Rejected struct {
	// Version 是列表 `! Version:` 头的值，没有时为空
	Version string
	// Rules 是规则条数
	Rules int
	// Digest 是各份列表原文的 SHA-256
	Digest string
	system ruleSet
	user   ruleSet
}

// rejected 是请求使用的拒绝句规则，初值为内置列表
var rejected atomic.Pointer[Rejected]

func init() {
	builtin, err := ParseRejected(string(rules.Rejected))
	if err != nil {
		panic(err)
	}
	rejected.Store(builtin)
}

// SetRejected 替换之后的请求使用的拒绝句规则
func SetRejected(r *Rejected) {
	rejected.Store(r)
}

// RejectedDigest 返回请求当前使用的拒绝句规则的摘要
func RejectedDigest() string {
	return rejected.Load().Digest
}

// ParseRejected 依次解析并合并多份拒绝句规则文本，列表语法见 docs/protocol.md「系统提示与 user 轮」
// 版本只取第一份文本中的首个 `! Version:` 头
func ParseRejected(texts ...string) (*Rejected, error) {
	result := &Rejected{}
	var system, user []string
	hash := sha256.New()
	for index, text := range texts {
		hash.Write(append([]byte(text), 0))
		section := &system
		for number, line := range strings.Split(text, "\n") {
			line = strings.TrimSpace(line)
			switch {
			case line == "":
			case strings.HasPrefix(line, "!"):
				if version, ok := strings.CutPrefix(strings.TrimSpace(line[1:]), "Version:"); ok && index == 0 && result.Version == "" {
					result.Version = strings.TrimSpace(version)
				}
			case line == "[system]":
				section = &system
			case line == "[user]":
				section = &user
			case len(line) > 2 && strings.HasPrefix(line, "/") && strings.HasSuffix(line, "/"):
				pattern, err := regexp.Compile(line[1 : len(line)-1])
				if err != nil {
					return nil, fmt.Errorf("第 %d 份列表第 %d 行: %w", index+1, number+1, err)
				}
				if section == &system {
					result.system.regexes = append(result.system.regexes, pattern)
				} else {
					result.user.regexes = append(result.user.regexes, pattern)
				}
				result.Rules++
			default:
				*section = append(*section, line)
				result.Rules++
			}
		}
	}
	if len(system) > 0 {
		result.system.phraseRegex = phrases(system...)
		result.system.prefilter = buildPrefilter(system)
	}
	if len(user) > 0 {
		result.user.phraseRegex = phrases(user...)
		result.user.prefilter = buildPrefilter(user)
	}
	result.Digest = hex.EncodeToString(hash.Sum(nil))
	return result, nil
}

// listMarker 匹配行首的缩进与列表符号
var listMarker = regexp.MustCompile(`^[ \t]*(?:[-*+]|\d+[.)])?[ \t]*`)

// phrases 把短语编译为一个正则：不区分大小写，短语中的空格可对应任意空白序列
func phrases(list ...string) *regexp.Regexp {
	alternatives := make([]string, len(list))
	for index, phrase := range list {
		words := strings.Fields(phrase)
		for position, word := range words {
			words[position] = regexp.QuoteMeta(word)
		}
		alternatives[index] = strings.Join(words, `\s+`)
	}
	return regexp.MustCompile(`(?i)` + strings.Join(alternatives, "|"))
}

// acNode 是 ASCII 忽略大小写多模式自动机的一个状态节点
type acNode struct {
	next  [128]int32
	match bool
}

// asciiAC 是针对纯 ASCII 锚点词编译的忽略大小写多模式 DFA，兼容 Go (?i) 的 Unicode 折叠（K→k、ſ→s）
type asciiAC struct {
	nodes []acNode
}

// buildPrefilter 为短语列表提取每条短语最长的纯 ASCII 词并构建多模式预筛；任一短语没有纯 ASCII 词时返回 nil
func buildPrefilter(list []string) *asciiAC {
	anchors := make([]string, 0, len(list))
	for _, phrase := range list {
		anchor := longestASCIIWord(phrase)
		if anchor == "" {
			return nil
		}
		anchors = append(anchors, anchor)
	}
	return newASCIIAC(anchors)
}

// longestASCIIWord 返回短语中最长的纯 ASCII 词的小写形式，没有时返回空串
func longestASCIIWord(phrase string) string {
	best := ""
	for _, word := range strings.Fields(phrase) {
		if len(word) <= len(best) || !isASCII(word) {
			continue
		}
		best = strings.ToLower(word)
	}
	return best
}

// isASCII 判断字符串是否全部由 7 位 ASCII 字节组成
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 128 {
			return false
		}
	}
	return true
}

// newASCIIAC 用 Aho-Corasick 算法把小写 ASCII 锚点词编译为单遍确定性自动机
func newASCIIAC(anchors []string) *asciiAC {
	nodes := []acNode{{}}
	for _, word := range anchors {
		state := int32(0)
		for i := 0; i < len(word); i++ {
			b := word[i]
			next := nodes[state].next[b]
			if next == 0 {
				next = int32(len(nodes))
				nodes = append(nodes, acNode{})
				nodes[state].next[b] = next
			}
			state = next
		}
		nodes[state].match = true
	}
	fail := make([]int32, len(nodes))
	queue := make([]int32, 0, len(nodes))
	for b := 0; b < 128; b++ {
		if child := nodes[0].next[b]; child != 0 {
			queue = append(queue, child)
		}
	}
	for head := 0; head < len(queue); head++ {
		cur := queue[head]
		f := fail[cur]
		if nodes[f].match {
			nodes[cur].match = true
		}
		for b := 0; b < 128; b++ {
			child := nodes[cur].next[b]
			if child != 0 {
				fail[child] = nodes[f].next[b]
				queue = append(queue, child)
			} else {
				nodes[cur].next[b] = nodes[f].next[b]
			}
		}
	}
	return &asciiAC{nodes: nodes}
}

// contains 判断 text 是否包含任一锚点词（ASCII 忽略大小写，含 Unicode K/ſ 折叠）
func (ac *asciiAC) contains(text string) bool {
	nodes := ac.nodes
	state := int32(0)
	for i := 0; i < len(text); i++ {
		b := text[i]
		if b < 128 {
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			state = nodes[state].next[b]
		} else if b == 0xc5 && i+1 < len(text) && text[i+1] == 0xbf {
			state = nodes[state].next['s']
			i++
		} else if b == 0xe2 && i+2 < len(text) && text[i+1] == 0x84 && text[i+2] == 0xaa {
			state = nodes[state].next['k']
			i += 2
		} else {
			state = 0
		}
		if nodes[state].match {
			return true
		}
	}
	return false
}

// dropUserRejected 返回删去 rules 所匹配整句后的 contents，只改 user 轮的文本，删句后为空的文本 part 一并去掉，没有匹配时原样返回
func dropUserRejected(contents []antigravity.Content, rules ruleSet) []antigravity.Content {
	if rules.phraseRegex == nil && len(rules.regexes) == 0 {
		return contents
	}
	var dropped []antigravity.Content
	for index, content := range contents {
		if content.Role != antigravity.RoleUser || !slices.ContainsFunc(content.Parts, func(part antigravity.Part) bool { return matches(rules, part.Text) }) {
			continue
		}
		if dropped == nil {
			dropped = slices.Clone(contents)
		}
		parts := make([]antigravity.Part, 0, len(content.Parts))
		for _, part := range content.Parts {
			if part.Text != "" {
				if part.Text = dropRejected(part.Text, rules); part.Text == "" {
					continue
				}
			}
			parts = append(parts, part)
		}
		dropped[index].Parts = parts
	}
	if dropped == nil {
		return contents
	}
	return dropped
}

// matches 判断 text 是否含 rules 中任一正则的匹配
func matches(rules ruleSet, text string) bool {
	if text == "" {
		return false
	}
	if rules.phraseRegex != nil && (rules.prefilter == nil || rules.prefilter.contains(text)) && rules.phraseRegex.MatchString(text) {
		return true
	}
	return slices.ContainsFunc(rules.regexes, func(pattern *regexp.Regexp) bool { return pattern.MatchString(text) })
}

// dropRejected 删去 text 中含 rules 所匹配文字的整句，其余原文不变；删去后只剩缩进与列表符号的行连同换行一起删去
func dropRejected(text string, rules ruleSet) string {
	if text == "" {
		return text
	}
	var spans [][2]int
	if rules.phraseRegex != nil && (rules.prefilter == nil || rules.prefilter.contains(text)) {
		for _, match := range rules.phraseRegex.FindAllStringIndex(text, -1) {
			spans = append(spans, sentence(text, match[0], match[1]))
		}
	}
	for _, pattern := range rules.regexes {
		for _, match := range pattern.FindAllStringIndex(text, -1) {
			spans = append(spans, sentence(text, match[0], match[1]))
		}
	}
	if len(spans) == 0 {
		return text
	}
	slices.SortFunc(spans, func(a, b [2]int) int { return a[0] - b[0] })
	var builder strings.Builder
	last := 0
	for index := 0; index < len(spans); {
		start, end := spans[index][0], spans[index][1]
		for index++; index < len(spans) && spans[index][0] <= end; index++ {
			end = max(end, spans[index][1])
		}
		lineStart := strings.LastIndexByte(text[:start], '\n') + 1
		lineEnd := len(text)
		if newline := strings.IndexByte(text[end:], '\n'); newline >= 0 {
			lineEnd = end + newline
		}
		if listMarker.FindString(text[lineStart:start]) == text[lineStart:start] && strings.TrimSpace(text[end:lineEnd]) == "" {
			start, end = lineStart, min(lineEnd+1, len(text))
		}
		start = max(start, last)
		builder.WriteString(text[last:start])
		last = end
	}
	builder.WriteString(text[last:])
	return builder.String()
}

// fullStops 为全角句末标点，其后不需要空白即结束一句
var fullStops = []string{"。", "！", "？"}

// sentence 返回包含 text[start:end] 的整句字节区间，句子边界规则见 docs/protocol.md「系统提示与 user 轮」
// 句末标点包含后接空白的 .!? 与全角 。！？，CRLF 行尾落在 \r 之前；匹配文字跨越多句时区间覆盖其中全部句子
func sentence(text string, start, end int) [2]int {
	lineStart := strings.LastIndexByte(text[:start], '\n') + 1
	from := lineStart + len(listMarker.FindString(text[lineStart:start]))
	for index := start - 1; index > from; index-- {
		if strings.ContainsRune(".!?", rune(text[index])) && (text[index+1] == ' ' || text[index+1] == '\t') || slices.ContainsFunc(fullStops, func(stop string) bool { return strings.HasSuffix(text[:index+1], stop) }) {
			from = index + 1
			break
		}
	}
	for from < start && (text[from] == ' ' || text[from] == '\t') {
		from++
	}
	to, matched := len(text), start+len(strings.TrimRight(text[start:end], " \t\r\n"))
	for index := start; index < len(text); index++ {
		if (text[index] == '\n' || strings.HasPrefix(text[index:], "\r\n")) && index >= end {
			to = index
			break
		}
		if stop := slices.IndexFunc(fullStops, func(stop string) bool { return strings.HasPrefix(text[index:], stop) }); stop >= 0 && index+len(fullStops[stop]) >= matched {
			to = index + len(fullStops[stop])
			break
		}
		if strings.ContainsRune(".!?", rune(text[index])) && index+1 >= matched && (index+1 == len(text) || strings.ContainsRune(" \t\r\n", rune(text[index+1]))) {
			to = index + 1
			for to < len(text) && (text[to] == ' ' || text[to] == '\t') {
				to++
			}
			break
		}
	}
	return [2]int{from, to}
}
