package requestdb

import (
	"testing"
	"time"
)

// TestPrice 验证按模型 ID 取当前单价：带思考档位后缀的 ID 取所属模型的单价（Gemini API 定价页 Gemini 4 Carbon 自 2026-12-01 起每百万 token 输入 4、缓存 0.20、输出 20 美元），价目表中没有的模型报告没有单价
func TestPrice(t *testing.T) {
	at := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	for _, model := range []string{"gemini-4-carbon", "gemini-4-carbon-high"} {
		if input, cached, output, ok := Price(model, at); !ok || input != 4 || cached != 0.20 || output != 20 {
			t.Errorf("%s = %v %v %v %v", model, input, cached, output, ok)
		}
	}
	if _, _, _, ok := Price("model-without-price", at); ok {
		t.Error("model-without-price has a price")
	}
}
