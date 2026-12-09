package tokencount

import (
	"bytes"
	"image"
	"image/png"
	"testing"

	"github.com/Mag1cFall/Antigravity2API/internal/antigravity"
)

// TestMediaCountsImageAndPDF 验证图片与 PDF 计数结果一致，非 PDF 大载荷不跑 PDF 正则
func TestMediaCountsImageAndPDF(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 56, 56))); err != nil {
		t.Fatal(err)
	}
	img := antigravity.WireBlob{MIMEType: "image/png", Data: buf.Bytes()}
	if got := Media(antigravity.ProviderGoogle, img); got != geminiImageTokens {
		t.Fatalf("google image = %d, want %d", got, geminiImageTokens)
	}
	if got := Media(antigravity.ProviderAnthropic, img); got != 4 {
		t.Fatalf("anthropic image = %d, want 4", got)
	}
	pdf := antigravity.WireBlob{MIMEType: "application/pdf", Data: []byte("/Type /Page\n/Type /Page\n")}
	if got := Media(antigravity.ProviderGoogle, pdf); got != 2*geminiPDFPage {
		t.Fatalf("google pdf = %d, want %d", got, 2*geminiPDFPage)
	}
	if got := Media(antigravity.ProviderAnthropic, pdf); got != claudePDFFile+2*claudePDFPage {
		t.Fatalf("anthropic pdf = %d, want %d", got, claudePDFFile+2*claudePDFPage)
	}
	if got := Text(antigravity.ProviderGoogle, ""); got != 0 {
		t.Fatalf("empty text = %d, want 0", got)
	}
}

func BenchmarkMediaLargeImage(b *testing.B) {
	// 10 MB 模拟大图，非 PDF 不应扫描 PDF 正则
	blob := antigravity.WireBlob{MIMEType: "image/jpeg", Data: bytes.Repeat([]byte("a"), 10<<20)}
	b.ResetTimer()
	for range b.N {
		if got := Media(antigravity.ProviderGoogle, blob); got != geminiImageTokens {
			b.Fatalf("got %d", got)
		}
	}
}
