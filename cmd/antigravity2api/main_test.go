package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestServeOpenUIEnvAndFlags 验证 OPEN_UI（进程环境与 .env）控制无参启动是否打开管理端，显式 --open-ui 优先，未设置或无效时保持 openDefault
func TestServeOpenUIEnvAndFlags(t *testing.T) {
	unsetOpenUI := func(t *testing.T) {
		t.Helper()
		if prev, ok := os.LookupEnv("OPEN_UI"); ok {
			_ = os.Unsetenv("OPEN_UI")
			t.Cleanup(func() { _ = os.Setenv("OPEN_UI", prev) })
		}
	}

	t.Run("process env false disables default open without args", func(t *testing.T) {
		t.Chdir(t.TempDir())
		t.Setenv("OPEN_UI", "false")
		_, _, openUI, err := parseServeOptions(nil, true)
		if err != nil {
			t.Fatal(err)
		}
		if openUI {
			t.Fatal("OPEN_UI=false 且无启动参数时仍打开管理端")
		}
	})

	t.Run("unset keeps openDefault", func(t *testing.T) {
		t.Chdir(t.TempDir())
		unsetOpenUI(t)
		_, _, openUI, err := parseServeOptions(nil, true)
		if err != nil || !openUI {
			t.Fatalf("无参未设 OPEN_UI: openUI=%v err=%v", openUI, err)
		}
		_, _, openUI, err = parseServeOptions([]string{"--listen", "127.0.0.1:18392"}, false)
		if err != nil || openUI {
			t.Fatalf("带参数未设 OPEN_UI: openUI=%v err=%v", openUI, err)
		}
	})

	t.Run("process env true enables open even when openDefault is false", func(t *testing.T) {
		t.Chdir(t.TempDir())
		t.Setenv("OPEN_UI", "true")
		_, _, openUI, err := parseServeOptions([]string{"--listen", "127.0.0.1:18392"}, false)
		if err != nil || !openUI {
			t.Fatalf("OPEN_UI=true 且 openDefault=false: openUI=%v err=%v", openUI, err)
		}
	})

	t.Run("explicit --open-ui overrides OPEN_UI", func(t *testing.T) {
		t.Chdir(t.TempDir())
		t.Setenv("OPEN_UI", "false")
		_, _, openUI, err := parseServeOptions([]string{"--open-ui"}, false)
		if err != nil || !openUI {
			t.Fatalf("OPEN_UI=false + --open-ui: openUI=%v err=%v", openUI, err)
		}
		_, _, openUI, err = parseServeOptions([]string{"--open-ui=true"}, false)
		if err != nil || !openUI {
			t.Fatalf("OPEN_UI=false + --open-ui=true: openUI=%v err=%v", openUI, err)
		}

		t.Setenv("OPEN_UI", "true")
		_, _, openUI, err = parseServeOptions([]string{"--open-ui=false"}, true)
		if err != nil || openUI {
			t.Fatalf("OPEN_UI=true + --open-ui=false: openUI=%v err=%v", openUI, err)
		}
	})

	t.Run("dotenv OPEN_UI=false disables default open and process env overrides dotenv", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("OPEN_UI=false\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Chdir(dir)
		unsetOpenUI(t)
		_, _, openUI, err := parseServeOptions(nil, true)
		if err != nil || openUI {
			t.Fatalf(".env OPEN_UI=false 无参启动: openUI=%v err=%v", openUI, err)
		}

		t.Setenv("OPEN_UI", "true")
		_, _, openUI, err = parseServeOptions(nil, false)
		if err != nil || !openUI {
			t.Fatalf("进程环境 OPEN_UI=true 覆盖 .env false: openUI=%v err=%v", openUI, err)
		}
	})

	t.Run("invalid OPEN_UI falls back to openDefault and records invalid", func(t *testing.T) {
		t.Chdir(t.TempDir())
		t.Setenv("OPEN_UI", "maybe")
		cfg, _, openUI, err := parseServeOptions(nil, true)
		if err != nil || !openUI {
			t.Fatalf("无效 OPEN_UI 应回退 openDefault: openUI=%v err=%v", openUI, err)
		}
		found := false
		for _, item := range cfg.Invalid {
			if item.Key == "OPEN_UI" {
				found = true
			}
		}
		if !found {
			t.Fatalf("无效 OPEN_UI 未记入 cfg.Invalid: %+v", cfg.Invalid)
		}
	})
}
