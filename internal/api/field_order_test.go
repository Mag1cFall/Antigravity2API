package api

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOfficialOrderMarshalKeyOrder(t *testing.T) {
	samples := sampleOrderedPayloads()
	rawChat, err := json.Marshal(officialOrder(samples[0].protocol, samples[0].payload))
	if err != nil {
		t.Fatalf("chat marshal: %v", err)
	}
	sChat := string(rawChat)
	if !strings.HasPrefix(sChat, `{"id":"chatcmpl-12345","object":"chat.completion.chunk","created":1765200000,"model":"gemini-4-hydrogen"`) {
		t.Fatalf("unexpected chat key order: %s", sChat)
	}
	rawResp, err := json.Marshal(officialOrder(samples[1].protocol, samples[1].payload))
	if err != nil {
		t.Fatalf("responses marshal: %v", err)
	}
	sResp := string(rawResp)
	if !strings.HasPrefix(sResp, `{"id":"resp_12345","object":"response","created_at":1765200000,"status":"completed"`) {
		t.Fatalf("unexpected responses key order: %s", sResp)
	}
}

func sampleOrderedPayloads() []struct {
	name     string
	protocol string
	payload  any
} {
	return []struct {
		name     string
		protocol string
		payload  any
	}{
		{
			name:     "chat_chunk",
			protocol: "chat",
			payload: map[string]any{
				"usage":   map[string]any{"prompt_tokens": 1200, "completion_tokens": 48, "total_tokens": 1248},
				"model":   "gemini-4-hydrogen",
				"object":  "chat.completion.chunk",
				"created": 1765200000,
				"id":      "chatcmpl-12345",
				"choices": []map[string]any{{
					"finish_reason": nil,
					"index":         0,
					"delta":         map[string]any{"role": "assistant", "content": "hello world", "reasoning_content": "thinking"},
				}},
			},
		},
		{
			name:     "responses_full",
			protocol: "responses",
			payload: map[string]any{
				"status":     "completed",
				"object":     "response",
				"id":         "resp_12345",
				"created_at": 1765200000,
				"model":      "gemini-4-hydrogen",
				"output": []map[string]any{
					{
						"id":     "rs_1",
						"type":   "reasoning",
						"status": "completed",
						"summary": []map[string]any{
							{"type": "summary_text", "text": "step one summary"},
						},
					},
					{
						"id":     "msg_1",
						"type":   "message",
						"role":   "assistant",
						"status": "completed",
						"content": []map[string]any{
							{"type": "output_text", "text": "Here is the final answer.", "annotations": []any{}},
						},
					},
				},
				"usage": map[string]any{
					"input_tokens":         1200,
					"output_tokens":        80,
					"total_tokens":         1280,
					"input_tokens_details": map[string]any{"cached_tokens": 400},
				},
			},
		},
	}
}

func BenchmarkOfficialOrderMarshal(b *testing.B) {
	samples := sampleOrderedPayloads()
	for _, s := range samples {
		b.Run(s.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				out, err := json.Marshal(officialOrder(s.protocol, s.payload))
				if err != nil || len(out) == 0 {
					b.Fatalf("marshal failed: %v", err)
				}
			}
		})
	}
}
