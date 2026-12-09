package antigravity

import (
	"encoding/json"
	"testing"
	"time"
)

// TestSchemaEnumNumbersPreservesExampleAndDefault 验证 XHigh 数字枚举只转换 Schema 节点自己的 type，不改写 example、default、const 等数据字段中的 type
func TestSchemaEnumNumbersPreservesExampleAndDefault(t *testing.T) {
	schema := json.RawMessage(`{
		"type":"OBJECT",
		"properties":{
			"type":{"type":"STRING","default":"STRING"},
			"example":{"type":"STRING"},
			"items":{"type":"ARRAY","items":{"type":"INTEGER"}},
			"choice":{"anyOf":[{"type":"BOOLEAN"},{"type":"NULL"}]}
		},
		"additionalProperties":{"type":"NUMBER"},
		"example":{"type":"STRING","nested":{"type":"INTEGER"}},
		"default":{"type":"ARRAY"},
		"const":{"type":"STRING"}
	}`)
	env, err := BuildEnvelope(
		"proj-1",
		CatalogModel{ID: "gemini-4-neon-xhigh", Model: "MODEL_PLACEHOLDER_M535", ModelProvider: ProviderGoogle, ThinkingLevel: 100, MaxOutputTokens: 262144},
		NewConversation("c", "tr", []Content{{Role: RoleUser, Parts: []Part{{Text: "hi"}}}}),
		"",
		[]Content{{Role: RoleUser, Parts: []Part{{Text: "hi"}}}},
		Tools{Functions: []FunctionDeclaration{{
			Name:       "inspect",
			Parameters: schema,
			Response:   json.RawMessage(`{"type":"OBJECT","properties":{"kind":{"type":"STRING"}},"example":{"type":"STRING"}}`),
			Behavior:   "NON_BLOCKING",
		}}},
		GenerationConfig{
			MediaResolution: "MEDIA_RESOLUTION_HIGH",
			SafetySettings:  []SafetySetting{{Category: "HARM_CATEGORY_HARASSMENT", Threshold: "BLOCK_NONE"}},
		},
		time.Now(),
	)
	if err != nil {
		t.Fatal(err)
	}
	env.EnabledCreditTypes = []string{CreditGoogleOneAI}

	raw, err := (&Client{device: Device{OS: "windows", Arch: "amd64"}}).encode(env)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, raw)
	}
	credits := parsed["enabledCreditTypes"].([]any)
	if len(credits) != 1 || credits[0] != float64(1) {
		t.Fatalf("enabledCreditTypes = %#v, want [1]", credits)
	}
	req := parsed["request"].(map[string]any)
	gc := req["generationConfig"].(map[string]any)
	if gc["mediaResolution"] != float64(3) {
		t.Fatalf("mediaResolution = %#v, want 3", gc["mediaResolution"])
	}
	safety := req["safetySettings"].([]any)[0].(map[string]any)
	if safety["category"] != float64(3) || safety["threshold"] != float64(4) {
		t.Fatalf("safetySettings = %#v, want category=3 threshold=4", safety)
	}
	fn := req["tools"].([]any)[0].(map[string]any)["functionDeclarations"].([]any)[0].(map[string]any)
	if fn["behavior"] != float64(2) {
		t.Fatalf("behavior = %#v, want 2", fn["behavior"])
	}

	params := fn["parameters"].(map[string]any)
	if params["type"] != float64(6) {
		t.Fatalf("params.type = %#v, want 6", params["type"])
	}
	props := params["properties"].(map[string]any)
	if props["type"].(map[string]any)["type"] != float64(1) {
		t.Fatalf("properties.type.type = %#v, want 1", props["type"])
	}
	if props["type"].(map[string]any)["default"] != "STRING" {
		t.Fatalf("properties.type.default = %#v, want \"STRING\"", props["type"])
	}
	if props["example"].(map[string]any)["type"] != float64(1) {
		t.Fatalf("properties.example.type = %#v, want 1", props["example"])
	}
	if params["additionalProperties"].(map[string]any)["type"] != float64(2) {
		t.Fatalf("additionalProperties.type = %#v, want 2", params["additionalProperties"])
	}
	if props["items"].(map[string]any)["items"].(map[string]any)["type"] != float64(3) {
		t.Fatalf("items.items.type = %#v, want 3", props["items"])
	}
	anyOf := props["choice"].(map[string]any)["anyOf"].([]any)
	if anyOf[0].(map[string]any)["type"] != float64(4) || anyOf[1].(map[string]any)["type"] != float64(7) {
		t.Fatalf("anyOf = %#v, want [4, 7]", anyOf)
	}

	// 核心断言：example、default、const 中的数据原样保留为字符串，不被改写为数字枚举
	ex := params["example"].(map[string]any)
	if ex["type"] != "STRING" || ex["nested"].(map[string]any)["type"] != "INTEGER" {
		t.Fatalf("params.example mutated: %#v, want type=STRING nested.type=INTEGER", ex)
	}
	def := params["default"].(map[string]any)
	if def["type"] != "ARRAY" {
		t.Fatalf("params.default mutated: %#v, want type=ARRAY", def)
	}
	cst := params["const"].(map[string]any)
	if cst["type"] != "STRING" {
		t.Fatalf("params.const mutated: %#v, want type=STRING", cst)
	}
	respEx := fn["response"].(map[string]any)["example"].(map[string]any)
	if respEx["type"] != "STRING" {
		t.Fatalf("response.example mutated: %#v, want type=STRING", respEx)
	}
}
