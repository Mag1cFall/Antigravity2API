package prompt

import (
	"strings"
	"testing"

	"github.com/Mag1cFall/Antigravity2API/internal/antigravity"
)

// TestRejectedPrefilterMatchesRegexp 验证快速预筛与完整正则对大小写、多空白、Unicode 折叠字符（K/ſ）及无命中文本完全等价
func TestRejectedPrefilterMatchesRegexp(t *testing.T) {
	current := rejected.Load()
	if current.system.prefilter == nil || current.user.prefilter == nil {
		t.Fatal("内置拒绝句列表应启用 ASCII 预筛")
	}
	cases := []struct {
		name   string
		rules  ruleSet
		input  string
		expect bool
	}{
		{"system-hit", current.system, "Hello. You are Claude Code. Keep this.", true},
		{"system-case-ws", current.system, "YOU   ARE   OPENCODE! Next.", true},
		{"system-unicode-kelvin", current.system, "Dual-use security tools (C2 framewor\u212as, credential testing, exploit development) require clear authorization context.", true},
		{"system-unicode-longs", current.system, "You are Claude Code in \u017fome text.", true},
		{"system-miss", current.system, "Normal system instruction without rejected phrases.", false},
		{"user-hit", current.user, "You are Codex, a coding agent based on GPT-5. Solve this.", true},
		{"user-miss", current.user, "Please refactor the database connection pool.", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := dropRejected(tc.input, tc.rules)
			changed := got != tc.input
			if changed != tc.expect {
				t.Fatalf("changed=%v want=%v got=%q", changed, tc.expect, got)
			}
		})
	}
	// 单独验证含 k/s 折叠字符的短语命中
	custom, err := ParseRejected("[user]\nsky desk\n")
	if err != nil {
		t.Fatal(err)
	}
	if !matches(custom.user, "\u017f\u212ay de\u017f\u212a") {
		t.Fatal("预筛漏掉了 Unicode 折叠字符 K/ſ")
	}
}

// BenchmarkCompose1MB 衡量 100 轮约 1 MB 对话的 Compose 耗时
func BenchmarkCompose1MB(b *testing.B) {
	composer, err := New(TierAggressive, Custom{})
	if err != nil {
		b.Fatal(err)
	}
	payload := strings.Repeat("func handle(ctx context.Context) error { return nil }\n", 180) // ~10 KB/turn
	contents := make([]antigravity.Content, 0, 100)
	times := make([]string, 0, 100)
	for i := range 100 {
		role := antigravity.RoleUser
		if i%2 == 1 {
			role = antigravity.RoleAssistant
		}
		contents = append(contents, antigravity.Content{Role: role, Parts: []antigravity.Part{{Text: payload}}})
		times = append(times, "2026-12-09T02:00:00+08:00")
	}
	req := antigravity.GenerateRequest{System: strings.Repeat("Follow clean coding practices. ", 200), Contents: contents}
	model := antigravity.CatalogModel{ID: "gemini-4-neon", DisplayName: "Gemini 4 Neon"}
	device := antigravity.Device{OS: "windows", AppDataDir: `C:\Users\u\.gemini\antigravity`}
	b.ResetTimer()
	for range b.N {
		if _, err := composer.Compose(req, model, "conv-1", times, device, "", nil); err != nil {
			b.Fatal(err)
		}
	}
}
