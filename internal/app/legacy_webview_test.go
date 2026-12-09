package app

import (
	"os"
	"path/filepath"
	"testing"
)

// TestRemoveLegacyWebviewData 验证启动清理删除早期桌面版写在运行数据目录里的 webview 目录，运行数据目录中的其余文件不动
func TestRemoveLegacyWebviewData(t *testing.T) {
	runtimeDir := filepath.Join(t.TempDir(), "runtime")
	legacy := filepath.Join(runtimeDir, "webview", "EBWebView", "Default")
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	kept := []string{filepath.Join(runtimeDir, "requests.db"), filepath.Join(runtimeDir, "states.db"), filepath.Join(runtimeDir, "webview.json")}
	for _, path := range append([]string{filepath.Join(legacy, "Cookies")}, kept...) {
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		removeLegacyWebviewData(runtimeDir)
	}
	if _, err := os.Stat(filepath.Join(runtimeDir, "webview")); !os.IsNotExist(err) {
		t.Errorf("legacy webview directory still exists: %v", err)
	}
	for _, path := range kept {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s should remain: %v", path, err)
		}
	}
}
