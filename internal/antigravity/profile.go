package antigravity

import (
	crand "crypto/rand"
	"crypto/sha256"
	"math"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"
)

// profileVersion 为机器档案的当前结构版本
const profileVersion = 1

// MachineProfile 表示账户持久化的 Windows x64 机器档案，只保存会发往上游或决定上游取值的字段
type MachineProfile struct {
	Version        int     `json:"version"`
	RegionAnchored bool    `json:"region_anchored,omitempty"`
	Region         string  `json:"region"`
	IANATimeZone   string  `json:"iana_time_zone"`
	Locale         string  `json:"locale"`
	FormFactor     string  `json:"form_factor"`
	PerfTier       string  `json:"perf_tier"`
	OSMajor        string  `json:"os_major"`
	OSBuild        int     `json:"os_build"`
	PhysWidth      int     `json:"phys_width"`
	PhysHeight     int     `json:"phys_height"`
	DPIScale       float64 `json:"dpi_scale"`
	ScreenWidth    int     `json:"screen_width"`
	ScreenHeight   int     `json:"screen_height"`
	IsMaximized    bool    `json:"is_maximized"`
	ViewportWidth  int     `json:"viewport_width"`
	ViewportHeight int     `json:"viewport_height"`
	ViewportCohort string  `json:"viewport_cohort"`
	ThemeKind      string  `json:"theme_kind"`
	ThemeMode      string  `json:"theme_mode"`
	Shell          string  `json:"shell"`
	BootBaseline   float64 `json:"boot_baseline"`
	BaseDBPages    int     `json:"base_db_pages"`
	LoadedProjects int     `json:"loaded_projects"`
	KnownProjects  int     `json:"known_projects"`
}

// StartupTimings 表示一次 language_server 与界面启动按机器档案采样的各阶段耗时（毫秒）
type StartupTimings struct {
	StoreLoadMs int
	DurationMs  int
	Regions     map[string]int
	SubscribeMs int
}

// weighted 为带权重的抽样项
type weighted[T any] struct {
	val    T
	weight float64
}

// regionPreset 为一个地区的时区、界面语言与文化名池分布，见 ProtocolLab/antigravity/research/machine-profile.md
type regionPreset struct {
	code    string
	weight  float64
	tzs     []weighted[string]
	locales []weighted[string]
	culture string
}

// displayPreset 为物理分辨率与对应的 Windows 缩放比例分布
type displayPreset struct {
	width  int
	height int
	dpis   []weighted[float64]
}

// regionPresets 为各地区的静态分布表，来源与区间见 ProtocolLab/antigravity/research/machine-profile.md
var regionPresets = []regionPreset{
	{
		code: "US", weight: 24, culture: "en",
		tzs:     []weighted[string]{{"America/New_York", 46}, {"America/Chicago", 24}, {"America/Los_Angeles", 22}, {"America/Denver", 8}},
		locales: []weighted[string]{{"en-US", 96}, {"es-419", 4}},
	},
	{
		code: "CN", weight: 11, culture: "zh",
		tzs:     []weighted[string]{{"Asia/Shanghai", 100}},
		locales: []weighted[string]{{"zh-CN", 82}, {"en-US", 18}},
	},
	{
		code: "IN", weight: 10, culture: "in",
		tzs:     []weighted[string]{{"Asia/Kolkata", 100}},
		locales: []weighted[string]{{"en-US", 65}, {"en-GB", 35}},
	},
	{
		code: "JP", weight: 7, culture: "jp",
		tzs:     []weighted[string]{{"Asia/Tokyo", 100}},
		locales: []weighted[string]{{"ja", 85}, {"en-US", 15}},
	},
	{
		code: "DE", weight: 6, culture: "de",
		tzs:     []weighted[string]{{"Europe/Berlin", 100}},
		locales: []weighted[string]{{"de", 75}, {"en-US", 20}, {"en-GB", 5}},
	},
	{
		code: "GB", weight: 6, culture: "en",
		tzs:     []weighted[string]{{"Europe/London", 100}},
		locales: []weighted[string]{{"en-GB", 85}, {"en-US", 15}},
	},
	{
		code: "TW", weight: 5, culture: "zh",
		tzs:     []weighted[string]{{"Asia/Taipei", 100}},
		locales: []weighted[string]{{"zh-TW", 82}, {"en-US", 18}},
	},
	{
		code: "BR", weight: 5, culture: "br",
		tzs:     []weighted[string]{{"America/Sao_Paulo", 90}, {"America/Manaus", 10}},
		locales: []weighted[string]{{"pt-BR", 82}, {"en-US", 18}},
	},
	{
		code: "KR", weight: 4, culture: "kr",
		tzs:     []weighted[string]{{"Asia/Seoul", 100}},
		locales: []weighted[string]{{"ko", 85}, {"en-US", 15}},
	},
	{
		code: "FR", weight: 4, culture: "fr",
		tzs:     []weighted[string]{{"Europe/Paris", 100}},
		locales: []weighted[string]{{"fr", 80}, {"en-US", 20}},
	},
	{
		code: "SG", weight: 4, culture: "en",
		tzs:     []weighted[string]{{"Asia/Singapore", 100}},
		locales: []weighted[string]{{"en-US", 60}, {"en-GB", 25}, {"zh-CN", 15}},
	},
	{
		code: "CA", weight: 3, culture: "en",
		tzs:     []weighted[string]{{"America/Toronto", 60}, {"America/Vancouver", 25}, {"America/Edmonton", 15}},
		locales: []weighted[string]{{"en-US", 85}, {"fr", 15}},
	},
	{
		code: "AU", weight: 3, culture: "en",
		tzs:     []weighted[string]{{"Australia/Sydney", 50}, {"Australia/Melbourne", 35}, {"Australia/Brisbane", 15}},
		locales: []weighted[string]{{"en-GB", 75}, {"en-US", 25}},
	},
	{
		code: "NL", weight: 2, culture: "nl",
		tzs:     []weighted[string]{{"Europe/Amsterdam", 100}},
		locales: []weighted[string]{{"nl", 70}, {"en-US", 30}},
	},
	{
		code: "HK", weight: 2, culture: "zh",
		tzs:     []weighted[string]{{"Asia/Hong_Kong", 100}},
		locales: []weighted[string]{{"zh-TW", 55}, {"en-GB", 25}, {"en-US", 20}},
	},
	{
		code: "ES", weight: 2, culture: "es",
		tzs:     []weighted[string]{{"Europe/Madrid", 100}},
		locales: []weighted[string]{{"es", 80}, {"en-US", 20}},
	},
	{
		code: "PL", weight: 1, culture: "en",
		tzs:     []weighted[string]{{"Europe/Warsaw", 100}},
		locales: []weighted[string]{{"pl", 75}, {"en-US", 25}},
	},
	{
		code: "SE", weight: 1, culture: "en",
		tzs:     []weighted[string]{{"Europe/Stockholm", 100}},
		locales: []weighted[string]{{"sv", 65}, {"en-US", 35}},
	},
}

// cultureUserNames 为各地区的常见 Windows 本地用户名池，与邮箱无关
var cultureUserNames = map[string][]string{
	"en": {"alex", "chris", "sam", "david", "mike", "jordan", "sarah", "ryan", "kevin", "daniel", "emily", "james", "matt", "nick", "ben", "ethan"},
	"zh": {"chen", "wei", "lin", "wang", "li", "zhang", "liu", "kevin", "jason", "eric", "alex", "leo"},
	"in": {"rohit", "amit", "priya", "arjun", "rahul", "neha", "vikram", "ananya", "dev", "kiran"},
	"jp": {"kenji", "yuki", "taro", "haru", "ren", "kenta", "sato", "tanaka", "sho", "yuto"},
	"kr": {"minsu", "jihoo", "hyun", "jun", "seo", "kim", "park", "lee", "jiwon", "tae"},
	"de": {"lukas", "max", "felix", "leon", "jonas", "paul", "tim", "jan", "niko", "tobias"},
	"fr": {"lucas", "leo", "hugo", "louis", "adam", "jules", "theo", "marc", "claire", "nathan"},
	"br": {"lucas", "pedro", "gabriel", "rafael", "bruno", "matheus", "thiago", "felipe", "diego", "andre"},
	"nl": {"daan", "sem", "milan", "luuk", "bram", "lars", "thijs", "ruben", "stijn", "tim"},
	"es": {"mateo", "diego", "pablo", "carlos", "javier", "sergio", "alvaro", "david", "daniel", "adri"},
}

// genericUserNames 为常见的通用与品牌预装 Windows 用户名
var genericUserNames = []string{"User", "Admin", "Owner", "PC", "Dell", "Lenovo", "ASUS", "HP", "dev", "Work"}

// offsetFallbackZones 为不在主要地区表中的固定偏移到 IANA 时区与语言回退映射
var offsetFallbackZones = map[int][2]string{
	-12 * 3600:    {"Etc/GMT+12", "en-US"},
	-11 * 3600:    {"Pacific/Pago_Pago", "en-US"},
	-10 * 3600:    {"Pacific/Honolulu", "en-US"},
	-9 * 3600:     {"America/Anchorage", "en-US"},
	-8 * 3600:     {"America/Los_Angeles", "en-US"},
	-7 * 3600:     {"America/Denver", "en-US"},
	-6 * 3600:     {"America/Chicago", "en-US"},
	-5 * 3600:     {"America/New_York", "en-US"},
	-4 * 3600:     {"America/Halifax", "en-US"},
	-3 * 3600:     {"America/Sao_Paulo", "pt-BR"},
	-2 * 3600:     {"Etc/GMT+2", "en-US"},
	-1 * 3600:     {"Atlantic/Azores", "pt-PT"},
	0:             {"Europe/London", "en-GB"},
	1 * 3600:      {"Europe/Berlin", "de"},
	2 * 3600:      {"Europe/Helsinki", "en-GB"},
	3 * 3600:      {"Europe/Istanbul", "tr"},
	4 * 3600:      {"Asia/Dubai", "en-US"},
	5 * 3600:      {"Asia/Karachi", "en-US"},
	5*3600 + 1800: {"Asia/Kolkata", "en-US"},
	6 * 3600:      {"Asia/Dhaka", "en-US"},
	7 * 3600:      {"Asia/Bangkok", "th"},
	8 * 3600:      {"Asia/Shanghai", "zh-CN"},
	9 * 3600:      {"Asia/Tokyo", "ja"},
	10 * 3600:     {"Australia/Brisbane", "en-GB"},
	11 * 3600:     {"Australia/Sydney", "en-GB"},
	12 * 3600:     {"Pacific/Auckland", "en-GB"},
	13 * 3600:     {"Pacific/Apia", "en-US"},
}

// newCryptoRand 以加密随机数构造伪随机数生成器
func newCryptoRand() *rand.Rand {
	var seed [32]byte
	_, _ = crand.Read(seed[:])
	return rand.New(rand.NewChaCha8(seed))
}

// newSeededRand 以文本的 SHA-256 为种子构造可复现的随机数生成器
func newSeededRand(seed string) *rand.Rand {
	return rand.New(rand.NewChaCha8(sha256.Sum256([]byte(seed))))
}

// draw 按权重从候选项中抽样
func draw[T any](rng *rand.Rand, items []weighted[T]) T {
	total := 0.0
	for _, item := range items {
		total += item.weight
	}
	point := rng.Float64() * total
	acc := 0.0
	for _, item := range items {
		acc += item.weight
		if point < acc {
			return item.val
		}
	}
	return items[len(items)-1].val
}

// findRegion 按 ISO-3166-1 两位地区码查找地区分布
func findRegion(code string) (regionPreset, bool) {
	upper := strings.ToUpper(strings.TrimSpace(code))
	for _, item := range regionPresets {
		if item.code == upper {
			return item, true
		}
	}
	return regionPreset{}, false
}

// drawRegion 按地区码取对应分布；未知或为空时按全球权重抽样
func drawRegion(rng *rand.Rand, code string) regionPreset {
	if preset, ok := findRegion(code); ok {
		return preset
	}
	items := make([]weighted[regionPreset], len(regionPresets))
	for i, item := range regionPresets {
		items[i] = weighted[regionPreset]{val: item, weight: item.weight}
	}
	return draw(rng, items)
}

// sampleUserName 按地区文化池抽样与邮箱无关的 Windows 用户名（地区常见名、微软账户 5 字符截断、通用名）
func sampleUserName(rng *rand.Rand, culture string) string {
	pool := cultureUserNames[culture]
	if len(pool) == 0 {
		pool = cultureUserNames["en"]
	}
	base := pool[rng.IntN(len(pool))]
	roll := rng.Float64()
	switch {
	case roll < 0.35:
		if len(base) > 5 {
			return base[:5]
		}
		return base
	case roll < 0.75:
		if rng.Float64() < 0.35 {
			return strings.ToUpper(base[:1]) + base[1:]
		}
		return base
	default:
		return genericUserNames[rng.IntN(len(genericUserNames))]
	}
}

// sampleDisplay 按机型与性能档条件抽样物理分辨率与缩放比例，避免慢速机配 4K 或高性能本配 1366×768
func sampleDisplay(rng *rand.Rand, formFactor, perfTier string) (displayPreset, float64) {
	var options []weighted[displayPreset]
	if formFactor == "desktop" {
		switch perfTier {
		case "fast":
			options = []weighted[displayPreset]{
				{displayPreset{2560, 1440, []weighted[float64]{{1.0, 58}, {1.25, 36}, {1.5, 6}}}, 46},
				{displayPreset{3840, 2160, []weighted[float64]{{1.5, 58}, {2.0, 22}, {1.25, 12}, {1.75, 8}}}, 28},
				{displayPreset{3440, 1440, []weighted[float64]{{1.0, 92}, {1.25, 8}}}, 14},
				{displayPreset{1920, 1080, []weighted[float64]{{1.0, 84}, {1.25, 16}}}, 12},
			}
		case "mid":
			options = []weighted[displayPreset]{
				{displayPreset{1920, 1080, []weighted[float64]{{1.0, 82}, {1.25, 18}}}, 52},
				{displayPreset{2560, 1440, []weighted[float64]{{1.0, 58}, {1.25, 36}, {1.5, 6}}}, 34},
				{displayPreset{3440, 1440, []weighted[float64]{{1.0, 95}, {1.25, 5}}}, 8},
				{displayPreset{3840, 2160, []weighted[float64]{{1.5, 60}, {2.0, 25}, {1.25, 15}}}, 6},
			}
		default: // slow
			options = []weighted[displayPreset]{
				{displayPreset{1920, 1080, []weighted[float64]{{1.0, 85}, {1.25, 15}}}, 84},
				{displayPreset{2560, 1440, []weighted[float64]{{1.0, 70}, {1.25, 30}}}, 10},
				{displayPreset{1600, 900, []weighted[float64]{{1.0, 100}}}, 6},
			}
		}
	} else {
		switch perfTier {
		case "fast":
			options = []weighted[displayPreset]{
				{displayPreset{2560, 1600, []weighted[float64]{{1.5, 55}, {1.75, 25}, {1.25, 20}}}, 42},
				{displayPreset{2880, 1800, []weighted[float64]{{1.75, 55}, {2.0, 45}}}, 24},
				{displayPreset{1920, 1200, []weighted[float64]{{1.25, 55}, {1.5, 30}, {1.0, 15}}}, 22},
				{displayPreset{2560, 1440, []weighted[float64]{{1.25, 45}, {1.5, 45}, {1.0, 10}}}, 12},
			}
		case "mid":
			options = []weighted[displayPreset]{
				{displayPreset{1920, 1080, []weighted[float64]{{1.25, 55}, {1.5, 28}, {1.0, 17}}}, 54},
				{displayPreset{1920, 1200, []weighted[float64]{{1.25, 50}, {1.5, 35}, {1.0, 15}}}, 24},
				{displayPreset{2560, 1600, []weighted[float64]{{1.5, 55}, {1.75, 25}, {1.25, 20}}}, 14},
				{displayPreset{2560, 1440, []weighted[float64]{{1.25, 45}, {1.5, 45}, {1.0, 10}}}, 8},
			}
		default: // slow
			options = []weighted[displayPreset]{
				{displayPreset{1920, 1080, []weighted[float64]{{1.25, 55}, {1.0, 30}, {1.5, 15}}}, 72},
				{displayPreset{1366, 768, []weighted[float64]{{1.0, 100}}}, 20},
				{displayPreset{1920, 1200, []weighted[float64]{{1.25, 65}, {1.0, 35}}}, 8},
			}
		}
	}
	disp := draw(rng, options)
	return disp, draw(rng, disp.dpis)
}

// sampleHardwareProfile 抽样与地区无关的 Windows 机型、性能档、系统版本、显示、主题、Shell 与启动基线
func sampleHardwareProfile(rng *rand.Rand) MachineProfile {
	p := MachineProfile{Version: profileVersion}
	p.FormFactor = draw(rng, []weighted[string]{{"laptop", 65}, {"desktop", 35}})
	p.PerfTier = draw(rng, []weighted[string]{{"fast", 22}, {"mid", 58}, {"slow", 20}})

	switch p.PerfTier {
	case "fast":
		p.OSMajor = draw(rng, []weighted[string]{{"win11", 90}, {"win10", 10}})
		p.Shell = draw(rng, []weighted[string]{{"powershell", 76}, {"pwsh", 24}})
		p.BootBaseline = math.Round((0.55+rng.Float64()*0.25)*100) / 100
	case "mid":
		p.OSMajor = draw(rng, []weighted[string]{{"win11", 78}, {"win10", 22}})
		p.Shell = draw(rng, []weighted[string]{{"powershell", 84}, {"pwsh", 16}})
		p.BootBaseline = math.Round((0.90+rng.Float64()*0.35)*100) / 100
	default:
		p.OSMajor = draw(rng, []weighted[string]{{"win11", 56}, {"win10", 44}})
		p.Shell = draw(rng, []weighted[string]{{"powershell", 94}, {"pwsh", 6}})
		p.BootBaseline = math.Round((1.45+rng.Float64()*0.75)*100) / 100
	}

	if p.OSMajor == "win11" {
		p.OSBuild = draw(rng, []weighted[int]{{26200, 52}, {26300, 34}, {26100, 7}, {22631, 5}, {22621, 2}})
	} else {
		p.OSBuild = draw(rng, []weighted[int]{{19045, 91}, {19044, 9}})
	}

	disp, dpi := sampleDisplay(rng, p.FormFactor, p.PerfTier)
	p.PhysWidth, p.PhysHeight, p.DPIScale = disp.width, disp.height, dpi
	p.ScreenWidth = int(math.Round(float64(disp.width) / dpi))
	p.ScreenHeight = int(math.Round(float64(disp.height) / dpi))
	maxProb := 0.72
	if p.FormFactor == "desktop" {
		maxProb = 0.60
	}
	p.IsMaximized = rng.Float64() < maxProb
	const taskbarHeight = 48
	const titleBarHeight = 32
	if p.IsMaximized {
		p.ViewportWidth = p.ScreenWidth
		p.ViewportHeight = max(480, p.ScreenHeight-taskbarHeight-titleBarHeight)
	} else {
		wf := 0.68 + rng.Float64()*0.24
		hf := 0.72 + rng.Float64()*0.20
		p.ViewportWidth = min(p.ScreenWidth, max(720, int(math.Round(float64(p.ScreenWidth)*wf))))
		p.ViewportHeight = min(p.ScreenHeight-taskbarHeight, max(500, int(math.Round(float64(p.ScreenHeight-taskbarHeight)*hf))))
	}
	if p.ViewportWidth < 640 {
		p.ViewportCohort = "narrow"
	} else {
		p.ViewportCohort = "desktop"
	}

	p.ThemeKind = draw(rng, []weighted[string]{{"default", 88}, {"builtin_preset", 12}})
	p.ThemeMode = draw(rng, []weighted[string]{{"dark", 72}, {"light", 28}})
	p.BaseDBPages = 14 + rng.IntN(9) // 57,344 至 90,112 字节，4096 页对齐
	p.LoadedProjects = draw(rng, []weighted[int]{{1, 55}, {2, 28}, {3, 12}, {4, 5}})
	p.KnownProjects = p.LoadedProjects + draw(rng, []weighted[int]{{0, 50}, {1, 30}, {2, 15}, {3, 5}})
	return p
}

// resolveZoneConsistent 按已有时区与可选地区推出自洽的地区码、IANA 时区名与界面语言，保证 IANA 时区当前偏移与原时区一致
func resolveZoneConsistent(rng *rand.Rand, existingTZ, region string) (regionCode, ianaTZ, locale, culture string) {
	now := time.Now()
	if strings.Contains(existingTZ, "/") {
		if _, err := time.LoadLocation(existingTZ); err == nil {
			// 先看指定地区是否包含该时区
			if preset, ok := findRegion(region); ok {
				for _, tz := range preset.tzs {
					if tz.val == existingTZ {
						return preset.code, existingTZ, draw(rng, preset.locales), preset.culture
					}
				}
			}
			// 再从全部地区表匹配该时区
			for _, preset := range regionPresets {
				for _, tz := range preset.tzs {
					if tz.val == existingTZ {
						return preset.code, existingTZ, draw(rng, preset.locales), preset.culture
					}
				}
			}
			// 合法 IANA 时区但不在表内：按当前偏移找语言，保留原 IANA 时区
			loc, _ := time.LoadLocation(existingTZ)
			_, sec := now.In(loc).Zone()
			if fb, ok := offsetFallbackZones[sec]; ok {
				return strings.ToUpper(strings.TrimSpace(region)), existingTZ, fb[1], "en"
			}
			return "US", existingTZ, "en-US", "en"
		}
	}

	// 固定偏移形式（如 +08:00、-05:00）
	if parsed, err := time.Parse("-07:00", existingTZ); err == nil {
		_, targetSec := parsed.Zone()
		// 1. 若账户地区下存在当前偏移等于 targetSec 的时区，优先选用
		if preset, ok := findRegion(region); ok {
			var matched []weighted[string]
			for _, tz := range preset.tzs {
				if loc, err := time.LoadLocation(tz.val); err == nil {
					if _, sec := now.In(loc).Zone(); sec == targetSec {
						matched = append(matched, tz)
					}
				}
			}
			if len(matched) > 0 {
				return preset.code, draw(rng, matched), draw(rng, preset.locales), preset.culture
			}
		}
		// 2. 在全部地区表中按权重挑选当前偏移等于 targetSec 的地区与时区
		type candidate struct {
			preset regionPreset
			tz     string
		}
		var cands []weighted[candidate]
		for _, preset := range regionPresets {
			for _, tz := range preset.tzs {
				if loc, err := time.LoadLocation(tz.val); err == nil {
					if _, sec := now.In(loc).Zone(); sec == targetSec {
						cands = append(cands, weighted[candidate]{val: candidate{preset: preset, tz: tz.val}, weight: preset.weight * tz.weight})
					}
				}
			}
		}
		if len(cands) > 0 {
			chosen := draw(rng, cands)
			return chosen.preset.code, chosen.tz, draw(rng, chosen.preset.locales), chosen.preset.culture
		}
		// 3. 回退到完整偏移映射表（匹配当前偏移或标准偏移）
		if fb, ok := offsetFallbackZones[targetSec]; ok {
			return "US", fb[0], fb[1], "en"
		}
	}

	// 空值或非法时区：按地区或全球分布抽样
	preset := drawRegion(rng, region)
	return preset.code, draw(rng, preset.tzs), draw(rng, preset.locales), preset.culture
}

// EffectiveProfile 返回设备关联的机器档案；未填充时按设备安装 ID 与时区确定性补齐一份只读副本
func (d Device) EffectiveProfile() MachineProfile {
	if d.Profile != nil && d.Profile.Version == profileVersion {
		return *d.Profile
	}
	rng := newSeededRand("fallback:" + d.InstallationID + ":" + d.TimeZone)
	p := sampleHardwareProfile(rng)
	p.Region, p.IANATimeZone, p.Locale, _ = resolveZoneConsistent(rng, d.TimeZone, "")
	return p
}

// IsRegionAnchored 报告设备档案的地区与时区是否已锚定（老账户迁移后或首次 fetchUserInfo 锚定后为真）
func (d Device) IsRegionAnchored() bool {
	return d.Profile != nil && d.Profile.Version == profileVersion && d.Profile.RegionAnchored
}

// ApplyRegion 在新账户首次拿到上游 regionCode 时按地区重采样时区、界面语言与 Windows 用户名并标记已锚定，保留安装 ID 与硬件档案
func (d Device) ApplyRegion(region string) (Device, bool) {
	region = strings.ToUpper(strings.TrimSpace(region))
	if region == "" || d.IsRegionAnchored() {
		return d, false
	}
	rng := newCryptoRand()
	base := d.EffectiveProfile()
	preset := drawRegion(rng, region)
	tz := draw(rng, preset.tzs)
	locale := draw(rng, preset.locales)
	userName := sampleUserName(rng, preset.culture)

	next := base
	next.Version = profileVersion
	next.RegionAnchored = true
	next.Region = preset.code
	next.IANATimeZone = tz
	next.Locale = locale

	d.OS = "windows"
	d.Arch = "amd64"
	d.TimeZone = tz
	d.UserName = userName
	d.AppDataDir = `C:\Users\` + userName + `\.gemini\antigravity`
	d.Profile = &next
	return d, true
}

// Normalize 规范化加载自磁盘的设备档案：非 Windows 记录换成一台完整的新 Windows x64 机器档案（新安装 ID，沿用原时区），Windows 老记录保留 6 个旧字段并按已有时区偏移补齐缺失机器档案，已规范的记录返回 false 不写盘
func (d Device) Normalize(region string) (Device, bool) {
	if d.OS == "windows" && d.Profile != nil && d.Profile.Version == profileVersion {
		return d, false
	}
	if d.OS != "windows" {
		rng := newCryptoRand()
		replaced := newWindowsDeviceWithRNG(rng, region, d.TimeZone)
		return replaced, true
	}
	// Windows 老账户迁移：冻结 os、arch、user_name、app_data_dir、time_zone、installation_id，按已有时区偏移补齐机器档案
	rng := newSeededRand("migrate:" + d.InstallationID + ":" + d.UserName + ":" + d.TimeZone)
	p := sampleHardwareProfile(rng)
	p.Region, p.IANATimeZone, p.Locale, _ = resolveZoneConsistent(rng, d.TimeZone, region)
	p.RegionAnchored = true
	d.Profile = &p
	return d, true
}

// ViewportSnapshotParams 返回 2.38+ window_viewport_snapshot 事件的机器相关参数
func (d Device) ViewportSnapshotParams() map[string]any {
	p := d.EffectiveProfile()
	return map[string]any{
		"viewport_width":     p.ViewportWidth,
		"viewport_height":    p.ViewportHeight,
		"screen_width":       p.ScreenWidth,
		"screen_height":      p.ScreenHeight,
		"device_pixel_ratio": dprParam(p.DPIScale),
		"is_maximized":       strconv.FormatBool(p.IsMaximized),
		"mode":               "agentManager",
		"project_4k_mode":    "default",
	}
}

// ThemeActiveParams 返回 2.39+ theme_active_state 事件的机器相关参数
func (d Device) ThemeActiveParams() map[string]any {
	p := d.EffectiveProfile()
	return map[string]any{
		"theme_kind":      p.ThemeKind,
		"theme_mode":      p.ThemeMode,
		"mode":            "agentManager",
		"project_4k_mode": "default",
	}
}

// ViewportCohort 返回侧栏与界面环境上报的视口分档（desktop 或 narrow）
func (d Device) ViewportCohort() string {
	return d.EffectiveProfile().ViewportCohort
}

// Shell 返回终端工具使用的 Windows Shell（powershell 或 pwsh）
func (d Device) Shell() string {
	return d.EffectiveProfile().Shell
}

// Locale 返回设备机器档案的界面语言（BCP-47，如 en-US、zh-CN）
func (d Device) Locale() string {
	return d.EffectiveProfile().Locale
}

// ProjectCounts 返回侧栏统计使用的已加载与已知项目数
func (d Device) ProjectCounts() (loaded, known int) {
	p := d.EffectiveProfile()
	return p.LoadedProjects, p.KnownProjects
}

// SummaryDBBytes 返回按 4096 字节 SQLite 页对齐、随会话数单调增长的摘要库字节数
func (d Device) SummaryDBBytes(conversations int) int {
	p := d.EffectiveProfile()
	pages := p.BaseDBPages + max(0, conversations)*2
	return 4096 * pages
}

// SearchIndexDBBytes 返回按 4096 字节 SQLite 页对齐、随会话数单调增长的搜索索引库字节数
func (d Device) SearchIndexDBBytes(conversations int) int {
	p := d.EffectiveProfile()
	pages := max(searchIndexPages, p.BaseDBPages-2+max(0, conversations)*2)
	return 4096 * pages
}

// SampleStartup 按机器档案的启动基线加小幅抖动采样一次启动各阶段耗时，同账户多次启动相关、不同账户有区分
func (d Device) SampleStartup() StartupTimings {
	p := d.EffectiveProfile()
	base := p.BootBaseline
	if base <= 0 {
		base = 1.0
	}
	scale := func(mean float64, spread float64, floor int) int {
		factor := 1.0 + (rand.Float64()*2-1)*spread
		v := int(math.Round(mean * base * factor))
		if v < floor {
			return floor
		}
		return v
	}
	// 各阶段均值校准自官方 Windows language_server 启动现场
	regions := map[string]int{
		"SetUpHttpServeMux":                scale(130, 0.12, 25),
		"SetUpSummariesStore":              scale(35, 0.14, 6),
		"SetUpStateStore":                  scale(25, 0.14, 4),
		"SetUpClients":                     scale(12, 0.15, 2),
		"SetUpCascadeManager":              scale(28, 0.14, 3),
		"StartSidecarManager":              scale(45, 0.16, 1),
		"SetUpMcpManager":                  scale(6, 0.20, 0),
		"PopulateBuiltins":                 scale(18, 0.16, 1),
		"SetUpProjectsStore":               scale(4, 0.20, 0),
		"SetUpTrajectorySaver":             scale(1, 0.30, 0),
		"WatchPluginEnablementForDataDirs": scale(3, 0.20, 0),
		"WatchPluginEnablementForMcp":      scale(4, 0.20, 0),
	}
	duration := scale(24, 0.12, 10)
	for _, ms := range regions {
		duration += ms
	}
	return StartupTimings{
		StoreLoadMs: scale(62, 0.12, 18),
		DurationMs:  duration,
		Regions:     regions,
		SubscribeMs: scale(1650, 0.12, 700),
	}
}

// dprParam 返回缩放比例在 Clearcut 参数中的编码值：整数比例用 int，小数比例用无尾零字符串
func dprParam(scale float64) any {
	if math.Abs(scale-math.Round(scale)) < 1e-6 {
		return int(math.Round(scale))
	}
	return strconv.FormatFloat(scale, 'f', -1, 64)
}
