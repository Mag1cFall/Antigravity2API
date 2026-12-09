package antigravity

import (
	"math"
	"strings"
	"testing"
	"time"
)

// TestMachineProfileDistribution 验证离线生成 1,000 份新 Windows 机器档案的跨字段自洽性、分布区间与启动耗时相关性
func TestMachineProfileDistribution(t *testing.T) {
	const count = 1000
	regions := []string{"US", "CN", "IN", "JP", "DE", "GB", "TW", "BR", "KR", "FR", "SG", "CA", "AU", "NL", "HK", "ES", "PL", "SE"}

	var laptop, win11, dark, defaultTheme, powershell, pwsh int
	var x1, x2 []float64
	installIDs := make(map[string]bool, count)
	userNames := make(map[string]int)

	for i := range count {
		reg := regions[i%len(regions)]
		d := NewDeviceForRegion(reg)
		if d.OS != "windows" || d.Arch != "amd64" {
			t.Fatalf("#%d: os/arch = %s/%s, want windows/amd64", i, d.OS, d.Arch)
		}
		if installIDs[d.InstallationID] {
			t.Fatalf("#%d: duplicate installation_id %s", i, d.InstallationID)
		}
		installIDs[d.InstallationID] = true
		if d.Profile == nil || d.Profile.Version != profileVersion {
			t.Fatalf("#%d: missing profile", i)
		}
		p := *d.Profile
		if d.AppDataDir != `C:\Users\`+d.UserName+`\.gemini\antigravity` {
			t.Fatalf("#%d: app_data_dir %q mismatch user_name %q", i, d.AppDataDir, d.UserName)
		}
		if d.TimeZone != p.IANATimeZone || !strings.Contains(d.TimeZone, "/") {
			t.Fatalf("#%d: non-IANA tz %q / %q", i, d.TimeZone, p.IANATimeZone)
		}
		if _, err := time.LoadLocation(d.TimeZone); err != nil {
			t.Fatalf("#%d: invalid IANA tz %q: %v", i, d.TimeZone, err)
		}
		// 地区与时区、语言一致
		preset, ok := findRegion(reg)
		if !ok {
			t.Fatalf("missing region preset %s", reg)
		}
		tzMatch := false
		for _, item := range preset.tzs {
			if item.val == p.IANATimeZone {
				tzMatch = true
			}
		}
		if !tzMatch {
			t.Fatalf("#%d: region %s got mismatched tz %s", i, reg, p.IANATimeZone)
		}
		locMatch := false
		for _, item := range preset.locales {
			if item.val == p.Locale {
				locMatch = true
			}
		}
		if !locMatch {
			t.Fatalf("#%d: region %s got mismatched locale %s", i, reg, p.Locale)
		}
		// 性能档与分辨率一致
		if p.PerfTier == "slow" && (p.PhysWidth >= 3440 || p.PhysHeight >= 1800) {
			t.Fatalf("#%d: slow tier got high-res display %dx%d", i, p.PhysWidth, p.PhysHeight)
		}
		if p.PerfTier == "fast" && p.FormFactor == "laptop" && p.PhysWidth == 1366 {
			t.Fatalf("#%d: fast laptop got 1366x768", i)
		}
		// 逻辑屏幕与视口自洽
		wantW := int(math.Round(float64(p.PhysWidth) / p.DPIScale))
		wantH := int(math.Round(float64(p.PhysHeight) / p.DPIScale))
		if p.ScreenWidth != wantW || p.ScreenHeight != wantH {
			t.Fatalf("#%d: logical screen %dx%d != round(%dx%d/%.2f)", i, p.ScreenWidth, p.ScreenHeight, p.PhysWidth, p.PhysHeight, p.DPIScale)
		}
		if p.ViewportWidth <= 0 || p.ViewportWidth > p.ScreenWidth || p.ViewportHeight <= 0 || p.ViewportHeight > p.ScreenHeight {
			t.Fatalf("#%d: viewport %dx%d out of screen %dx%d", i, p.ViewportWidth, p.ViewportHeight, p.ScreenWidth, p.ScreenHeight)
		}
		if p.Shell != "powershell" && p.Shell != "pwsh" {
			t.Fatalf("#%d: unexpected shell %q", i, p.Shell)
		}
		if p.KnownProjects < p.LoadedProjects || p.LoadedProjects < 1 {
			t.Fatalf("#%d: projects loaded=%d known=%d", i, p.LoadedProjects, p.KnownProjects)
		}
		// 数据库大小为 4096 倍数且单调增长
		db0, db5 := d.SummaryDBBytes(0), d.SummaryDBBytes(5)
		idx0, idx5 := d.SearchIndexDBBytes(0), d.SearchIndexDBBytes(5)
		if db0%4096 != 0 || db5%4096 != 0 || db5 <= db0 || idx0%4096 != 0 || idx5%4096 != 0 || idx5 <= idx0 {
			t.Fatalf("#%d: invalid db sizes summary=(%d,%d) idx=(%d,%d)", i, db0, db5, idx0, idx5)
		}

		if p.FormFactor == "laptop" {
			laptop++
		}
		if p.OSMajor == "win11" {
			win11++
		}
		if p.ThemeMode == "dark" {
			dark++
		}
		if p.ThemeKind == "default" {
			defaultTheme++
		}
		if p.Shell == "powershell" {
			powershell++
		} else {
			pwsh++
		}
		userNames[d.UserName]++

		s1, s2 := d.SampleStartup(), d.SampleStartup()
		x1 = append(x1, float64(s1.DurationMs))
		x2 = append(x2, float64(s2.DurationMs))
	}

	checkRange := func(name string, got int, lowPct, highPct float64) {
		pct := float64(got) * 100 / count
		if pct < lowPct || pct > highPct {
			t.Errorf("%s = %.1f%%, want [%.1f%%, %.1f%%]", name, pct, lowPct, highPct)
		}
	}
	checkRange("laptop", laptop, 58, 72)
	checkRange("win11", win11, 69, 83)
	checkRange("dark", dark, 65, 79)
	checkRange("default_theme", defaultTheme, 82, 94)
	checkRange("powershell", powershell, 78, 90)
	checkRange("pwsh", pwsh, 10, 22)
	if len(userNames) < 25 {
		t.Errorf("distinct user_names = %d, want >= 25", len(userNames))
	}

	// 同账户两次启动耗时应显著正相关
	r := pearson(x1, x2)
	if r < 0.80 {
		t.Errorf("startup duration correlation r = %.3f, want >= 0.80", r)
	}
}

// TestDeviceIANADST 验证 IANA 时区按冬夏令时自动切换偏移
func TestDeviceIANADST(t *testing.T) {
	d := Device{OS: "windows", Arch: "amd64", TimeZone: "America/New_York"}
	winter := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC).In(d.Location()).Format("-07:00")
	summer := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC).In(d.Location()).Format("-07:00")
	if winter != "-05:00" || summer != "-04:00" {
		t.Fatalf("America/New_York offsets winter=%s summer=%s, want -05:00/-04:00", winter, summer)
	}
}

// TestDeviceNormalizeLegacyAndNonWindows 验证老 Windows 账户冻结 6 字段并按偏移补齐，非 Windows 账户替换为完整新 Windows 档案
func TestDeviceNormalizeLegacyAndNonWindows(t *testing.T) {
	// 1. Windows 老账户（固定偏移 +08:00，地区为 US）
	legacy := Device{
		OS:             "windows",
		Arch:           "amd64",
		UserName:       "olduser",
		AppDataDir:     `C:\Users\olduser\.gemini\antigravity`,
		TimeZone:       "+08:00",
		InstallationID: "11111111-2222-4333-8444-555555555555",
	}
	migrated, changed := legacy.Normalize("US")
	if !changed {
		t.Fatal("legacy windows device should change on first Normalize")
	}
	if migrated.OS != legacy.OS || migrated.Arch != legacy.Arch || migrated.UserName != legacy.UserName ||
		migrated.AppDataDir != legacy.AppDataDir || migrated.TimeZone != legacy.TimeZone || migrated.InstallationID != legacy.InstallationID {
		t.Fatalf("legacy fields mutated: got %+v, want %+v", migrated, legacy)
	}
	if migrated.Profile == nil || !migrated.Profile.RegionAnchored {
		t.Fatalf("migrated profile not anchored: %+v", migrated.Profile)
	}
	loc, err := time.LoadLocation(migrated.Profile.IANATimeZone)
	if err != nil {
		t.Fatalf("invalid migrated IANA tz %q: %v", migrated.Profile.IANATimeZone, err)
	}
	if _, off := time.Now().In(loc).Zone(); off != 8*3600 {
		t.Fatalf("migrated IANA tz %q offset = %d, want +28800", migrated.Profile.IANATimeZone, off)
	}
	// 第二次 Normalize 不再变更
	if _, changed2 := migrated.Normalize("US"); changed2 {
		t.Fatal("second Normalize on migrated device should not report changed")
	}
	// 迁移后的老账户调用 ApplyRegion 不改写时区与用户名
	if _, applied := migrated.ApplyRegion("JP"); applied {
		t.Fatal("ApplyRegion must not mutate migrated legacy account")
	}

	// 2. 非 Windows 老账户（linux）替换为新 Windows x64 机器档案，保留原时区
	linuxDev := Device{
		OS:             "linux",
		Arch:           "amd64",
		UserName:       "tux",
		AppDataDir:     "/home/tux/.gemini/antigravity",
		TimeZone:       "Europe/Berlin",
		InstallationID: "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee",
	}
	replaced, changed := linuxDev.Normalize("DE")
	if !changed {
		t.Fatal("linux device should be replaced on first Normalize")
	}
	if replaced.OS != "windows" || replaced.Arch != "amd64" {
		t.Fatalf("replaced os/arch = %s/%s, want windows/amd64", replaced.OS, replaced.Arch)
	}
	if replaced.InstallationID == linuxDev.InstallationID || replaced.InstallationID == "" {
		t.Fatalf("replaced installation_id = %q, want fresh UUID", replaced.InstallationID)
	}
	if replaced.TimeZone != "Europe/Berlin" {
		t.Fatalf("replaced time_zone = %q, want preserved Europe/Berlin", replaced.TimeZone)
	}
	if !strings.HasPrefix(replaced.AppDataDir, `C:\Users\`) || replaced.AppDataDir != `C:\Users\`+replaced.UserName+`\.gemini\antigravity` {
		t.Fatalf("replaced app_data_dir = %q inconsistent with user_name %q", replaced.AppDataDir, replaced.UserName)
	}
	if _, changed2 := replaced.Normalize("DE"); changed2 {
		t.Fatal("second Normalize on replaced device should not report changed")
	}
}

// TestDeviceApplyRegion 验证新登录账户在首次拿到 regionCode 时锚定地区并分配新 Profile 指针
func TestDeviceApplyRegion(t *testing.T) {
	dev := NewLoginDevice()
	if dev.IsRegionAnchored() {
		t.Fatal("fresh login device should not be region anchored yet")
	}
	origInstall := dev.InstallationID
	origPtr := dev.Profile
	anchored, ok := dev.ApplyRegion("JP")
	if !ok {
		t.Fatal("ApplyRegion should succeed once on fresh login device")
	}
	if anchored.InstallationID != origInstall {
		t.Fatalf("installation_id changed: %s -> %s", origInstall, anchored.InstallationID)
	}
	if anchored.Profile == origPtr {
		t.Fatal("ApplyRegion must allocate a new Profile pointer so struct equality detects mutation")
	}
	if anchored.TimeZone != "Asia/Tokyo" || anchored.Profile.Region != "JP" {
		t.Fatalf("expected JP/Asia/Tokyo, got %s/%s", anchored.Profile.Region, anchored.TimeZone)
	}
	if _, ok2 := anchored.ApplyRegion("US"); ok2 {
		t.Fatal("second ApplyRegion should be a no-op")
	}
}

func pearson(a, b []float64) float64 {
	var ma, mb float64
	for i := range a {
		ma += a[i]
		mb += b[i]
	}
	ma /= float64(len(a))
	mb /= float64(len(b))
	var num, da, db float64
	for i := range a {
		xa, xb := a[i]-ma, b[i]-mb
		num += xa * xb
		da += xa * xa
		db += xb * xb
	}
	return num / math.Sqrt(da*db)
}
