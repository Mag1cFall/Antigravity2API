package antigravity

import (
	"crypto/sha256"
	"encoding/base32"
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/google/uuid"
)

// Device 表示账户对上游呈现的 Windows x64 设备档案，TimeZone 为 IANA 时区名或老账户沿用的 ±hh:mm 固定偏移
type Device struct {
	OS             string          `json:"os"`
	Arch           string          `json:"arch"`
	UserName       string          `json:"user_name"`
	AppDataDir     string          `json:"app_data_dir"`
	TimeZone       string          `json:"time_zone"`
	InstallationID string          `json:"installation_id"`
	Profile        *MachineProfile `json:"profile,omitempty"`
}

// newWindowsDeviceWithRNG 以给定随机数源生成一台完整的 Windows x64 机器档案；preserveTZ 非空时沿用原时区并按其偏移推导一致档案
func newWindowsDeviceWithRNG(rng *rand.Rand, region, preserveTZ string) Device {
	p := sampleHardwareProfile(rng)
	var culture string
	var tz string
	if preserveTZ != "" {
		p.Region, p.IANATimeZone, p.Locale, culture = resolveZoneConsistent(rng, preserveTZ, region)
		tz = preserveTZ
		p.RegionAnchored = true
	} else {
		preset := drawRegion(rng, region)
		tz = draw(rng, preset.tzs)
		p.Region = preset.code
		p.IANATimeZone = tz
		p.Locale = draw(rng, preset.locales)
		culture = preset.culture
		p.RegionAnchored = strings.TrimSpace(region) != ""
	}
	userName := sampleUserName(rng, culture)
	return Device{
		OS:             "windows",
		Arch:           "amd64",
		UserName:       userName,
		AppDataDir:     `C:\Users\` + userName + `\.gemini\antigravity`,
		TimeZone:       tz,
		InstallationID: uuid.NewString(),
		Profile:        &p,
	}
}

// NewLoginDevice 生成登录开始时的 Windows x64 设备档案，installation_id 在登录前与登录后保持一致
func NewLoginDevice() Device {
	return newWindowsDeviceWithRNG(newCryptoRand(), "", "")
}

// NewDevice 生成一台新 Windows x64 机器的设备档案，用户名与邮箱无关
func NewDevice(_ string) Device {
	return newWindowsDeviceWithRNG(newCryptoRand(), "", "")
}

// NewDeviceForRegion 按账户地区码生成一台自洽的 Windows x64 机器档案
func NewDeviceForRegion(region string) Device {
	return newWindowsDeviceWithRNG(newCryptoRand(), region, "")
}

// WithAccount 规范化登录或导入传入的设备档案：已生成的 Windows 档案保留与邮箱无关的用户名与目录，非 Windows 或缺失字段按规则补齐
func (d Device) WithAccount(_ string) Device {
	if d.OS == "windows" && d.Profile != nil && d.Profile.Version == profileVersion && d.UserName != "" && d.AppDataDir != "" {
		return d
	}
	normalized, _ := d.Normalize("")
	if normalized.InstallationID == "" {
		normalized.InstallationID = uuid.NewString()
	}
	if normalized.UserName == "" {
		rng := newCryptoRand()
		p := normalized.EffectiveProfile()
		culture := "en"
		if preset, ok := findRegion(p.Region); ok {
			culture = preset.culture
		}
		normalized.UserName = sampleUserName(rng, culture)
	}
	if normalized.AppDataDir == "" {
		normalized.AppDataDir = `C:\Users\` + normalized.UserName + `\.gemini\antigravity`
	}
	return normalized
}

// SpacedJSON 返回当前版本档案的官方 language_server 的 protojson 是否在结构逗号后加空格：构建号为奇数时加
func (d Device) SpacedJSON() bool {
	return d.spaced()
}

// spaceJSON 在紧凑 JSON 的每个结构逗号后加一个空格，对齐构建号为奇数的官方 protojson 输出
func spaceJSON(data []byte) []byte {
	out := make([]byte, 0, len(data)+len(data)/16)
	quoted, escaped := false, false
	for _, b := range data {
		out = append(out, b)
		switch {
		case escaped:
			escaped = false
		case quoted && b == '\\':
			escaped = true
		case b == '"':
			quoted = !quoted
		case !quoted && b == ',':
			out = append(out, ' ')
		}
	}
	return out
}

// spaced 返回当前版本档案系统的官方 language_server 的 protojson 是否在结构逗号后加空格：protobuf detrand 以构建号为种子，构建号为奇数时加
func (d Device) spaced() bool {
	changelist, _ := strconv.Atoi(ActiveVersion().Changelist(d.OS, d.Arch))
	return changelist%2 == 1
}

// UserAgent 返回当前版本官方客户端在档案的系统与架构上发送的 User-Agent
func (d Device) UserAgent() string {
	p := ActiveVersion()
	return fmt.Sprintf("antigravity/hub/%s (aidev_client; os_type=%s; arch=%s; cl=%s)", p.Version, d.OS, d.Arch, p.Changelist(d.OS, d.Arch))
}

// Hostname 返回由 installation_id 确定的主机名：Windows 为系统默认的 DESKTOP-加 7 位字母数字，macOS 为“用户名s-MacBook-Pro.local”，Linux 为“用户名-pc”
func (d Device) Hostname() string {
	switch d.OS {
	case "windows":
		sum := sha256.Sum256([]byte(d.InstallationID))
		return "DESKTOP-" + base32.StdEncoding.EncodeToString(sum[:])[:7]
	case "darwin":
		return d.UserName + "s-MacBook-Pro.local"
	}
	return d.UserName + "-pc"
}

// Location 返回档案时区，IANA 时区按当日夏令时规则解析，无法解析的值按 UTC
func (d Device) Location() *time.Location {
	if location, err := time.LoadLocation(d.TimeZone); err == nil {
		return location
	}
	offset, _ := time.Parse("-07:00", d.TimeZone)
	_, seconds := offset.Zone()
	return time.FixedZone(d.TimeZone, seconds)
}
