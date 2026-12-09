package antigravity

import (
	"strconv"
	"strings"
	"testing"
)

// TestVersionProfilesSwitching 验证 2.39.0 与 2.38.0 双版本档案加载、切换生效及 2.34.0 已移除
func TestVersionProfilesSwitching(t *testing.T) {
	t.Cleanup(func() { SetClientVersion(DefaultClientVersion) })

	if DefaultClientVersion != "2.39.0" {
		t.Fatalf("DefaultClientVersion = %q, want 2.39.0", DefaultClientVersion)
	}
	if IsSupportedVersion("2.34.0") {
		t.Fatal("2.34.0 must not be supported")
	}
	if !IsSupportedVersion("2.39.0") || !IsSupportedVersion("2.38.0") {
		t.Fatalf("SupportedVersions = %v, want 2.39.0 and 2.38.0", SupportedVersions())
	}

	d := NewDevice("")
	SetClientVersion("2.39.0")
	if ua := d.UserAgent(); !strings.Contains(ua, "2.39.0") || !strings.Contains(ua, "cl=1038497264") {
		t.Fatalf("2.39.0 UA = %q", ua)
	}
	if d.SpacedJSON() {
		t.Fatal("2.39.0 cl=1038497264 (even) should not space JSON")
	}
	if !ActiveVersion().HasThemeActiveState {
		t.Fatal("2.39.0 should enable theme_active_state")
	}

	if !SetClientVersion("2.38.0") {
		t.Fatal("SetClientVersion(2.38.0) returned false")
	}
	if ua := d.UserAgent(); !strings.Contains(ua, "2.38.0") || !strings.Contains(ua, "cl=1035709027") {
		t.Fatalf("2.38.0 UA = %q", ua)
	}
	if !d.SpacedJSON() {
		t.Fatal("2.38.0 cl=1035709027 (odd) should space JSON")
	}
	if ActiveVersion().HasThemeActiveState {
		t.Fatal("2.38.0 should not enable theme_active_state")
	}
}

// TestPreloginTemplateAndRewrite 验证 2.39.0/2.38.0 登录前模板的 paramInstall 解析、设备改写、去 VM 固定值与 4096 页对齐
func TestPreloginTemplateAndRewrite(t *testing.T) {
	for _, ver := range []string{"2.39.0", "2.38.0"} {
		tpl, ok := preloginTemplates[ver]
		if !ok || len(tpl.batches) != 3 {
			t.Fatalf("%s: expected 3 prelogin batches, got ok=%v len=%d", ver, ok, len(tpl.batches))
		}
		if !isUUID(tpl.install) {
			t.Fatalf("%s: template install = %q, want UUID", ver, string(tpl.install))
		}
		// 单独验证批次 1 的 Hub 事件能通过 paramInstall 提取出同一个 installation_id
		nodes, err := pbParse(tpl.batches[0].data)
		if err != nil {
			t.Fatalf("%s: pbParse batch 0: %v", ver, err)
		}
		var fromParam []byte
		for _, n := range nodes {
			if n.num == 3 && n.wire == 2 {
				if id := paramInstall(n.raw); id != nil {
					fromParam = id
					break
				}
			}
		}
		if string(fromParam) != string(tpl.install) {
			t.Fatalf("%s: paramInstall = %q, want %q", ver, string(fromParam), string(tpl.install))
		}

		// 用两台不同性能档与屏幕的机器改写批次 1，验证 installation_id、耗时、db_size_bytes 与视口/主题正确写入
		d1 := NewDeviceForRegion("US")
		d2 := NewDeviceForRegion("JP")
		// 确保两台机器的基线与页数不同以断言区分度
		p1, p2 := *d1.Profile, *d2.Profile
		p1.BootBaseline, p1.BaseDBPages = 0.60, 14
		p2.BootBaseline, p2.BaseDBPages = 2.00, 22
		d1.Profile, d2.Profile = &p1, &p2

		out1 := rewritePrelogin(tpl.batches[0].data, tpl.install, d1, 1000, []byte("11111111-1111-4111-8111-111111111111"))
		out2 := rewritePrelogin(tpl.batches[0].data, tpl.install, d2, 1000, []byte("22222222-2222-4222-8222-222222222222"))

		e1 := extractPreloginEventParams(t, out1)
		e2 := extractPreloginEventParams(t, out2)

		if got := e1["hub_store_load_succeeded"]["installation_id"]; got != d1.InstallationID {
			t.Fatalf("%s: rewritten installation_id = %q, want %q", ver, got, d1.InstallationID)
		}
		db1, _ := strconv.Atoi(e1["summary_store_json_vs_sqlite"]["db_size_bytes"])
		db2, _ := strconv.Atoi(e2["summary_store_json_vs_sqlite"]["db_size_bytes"])
		if db1 == 57496 || db2 == 57496 || db1%4096 != 0 || db2%4096 != 0 || db1 == db2 {
			t.Fatalf("%s: db_size_bytes invalid: db1=%d db2=%d", ver, db1, db2)
		}
		dur1, _ := strconv.Atoi(e1["LS_BINARY_STARTUP"]["durationMs"])
		dur2, _ := strconv.Atoi(e2["LS_BINARY_STARTUP"]["durationMs"])
		if dur1 <= 0 || dur2 <= 0 || dur1 >= dur2 {
			t.Fatalf("%s: expected fast machine duration (%d) < slow machine duration (%d)", ver, dur1, dur2)
		}
		if got := e1["window_viewport_snapshot"]["viewport_width"]; got != strconv.Itoa(d1.Profile.ViewportWidth) {
			t.Fatalf("%s: viewport_width = %q, want %d", ver, got, d1.Profile.ViewportWidth)
		}
		_, hasTheme := e1["theme_active_state"]
		if ver == "2.39.0" && !hasTheme {
			t.Fatal("2.39.0 prelogin should contain theme_active_state")
		}
		if ver == "2.38.0" && hasTheme {
			t.Fatal("2.38.0 prelogin must not contain theme_active_state")
		}
	}
}

func extractPreloginEventParams(t *testing.T, batch []byte) map[string]map[string]string {
	t.Helper()
	out := map[string]map[string]string{}
	nodes, err := pbParse(batch)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		if n.num != 3 || n.wire != 2 {
			continue
		}
		ef, _ := pbParse(n.raw)
		for _, f := range ef {
			if f.num != 6 || f.wire != 2 {
				continue
			}
			exts, _ := pbParse(f.raw)
			for _, ex := range exts {
				if ex.num != 6 || ex.wire != 2 {
					continue
				}
				metas, _ := pbParse(ex.raw)
				var ename string
				params := map[string]string{}
				for _, m := range metas {
					if m.num == 1 && m.wire == 2 {
						ename = string(m.raw)
					} else if m.num == 2 && m.wire == 2 {
						pf, _ := pbParse(m.raw)
						var k, v string
						for _, p := range pf {
							if p.num == 1 && p.wire == 2 {
								k = string(p.raw)
							} else if p.num == 2 && p.wire == 2 {
								v = string(p.raw)
							}
						}
						if k != "" {
							params[k] = v
						}
					}
				}
				if ename != "" {
					out[ename] = params
				}
			}
		}
	}
	return out
}
