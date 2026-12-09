package antigravity

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestStreamGenerateContentCapsBufferedResponse 验证长 SSE 响应流不在内存中无界缓冲，exchange.Response 上限为 ExchangeBodyLimit 且保留完整字节数
func TestStreamGenerateContentCapsBufferedResponse(t *testing.T) {
	chunkText := strings.Repeat("x", 4096)
	line := "data: {\"response\":{\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"" + chunkText + "\"}]}}]}}\n\n"
	finish := "data: {\"response\":{\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"done\"}]},\"finishReason\":\"STOP\"}]}}\n\n"
	const chunks = 512 // > 2 MiB SSE stream

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		for range chunks {
			_, _ = w.Write([]byte(line))
		}
		_, _ = w.Write([]byte(finish))
	}))
	defer server.Close()

	client := &Client{base: server.URL, http: server.Client()}
	envelope := Envelope{payload: []byte(strings.Repeat("p", ExchangeBodyLimit*2))}
	events, exchange, err := client.StreamGenerateContent(context.Background(), envelope)
	if err != nil {
		t.Fatal(err)
	}
	var gotBytes int
	var finished bool
	for event := range events {
		if event.Kind == EventText {
			gotBytes += len(event.Text)
		}
		if event.Kind == EventFinish && event.FinishReason == "STOP" {
			finished = true
		}
	}
	if !finished || gotBytes != chunks*len(chunkText)+len("done") {
		t.Fatalf("finished=%v gotBytes=%d", finished, gotBytes)
	}
	if len(exchange.Request) != ExchangeBodyLimit || exchange.RequestSize != int64(ExchangeBodyLimit*2) {
		t.Fatalf("request len=%d size=%d", len(exchange.Request), exchange.RequestSize)
	}
	wantRespSize := int64(chunks*len(line) + len(finish))
	if len(exchange.Response) != ExchangeBodyLimit || exchange.ResponseSize != wantRespSize {
		t.Fatalf("response len=%d size=%d wantSize=%d", len(exchange.Response), exchange.ResponseSize, wantRespSize)
	}
}
