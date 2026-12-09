package antigravity

import (
	"embed"
	"encoding/json"
	"io/fs"
	"slices"
	"strings"
	"sync/atomic"
)

// DefaultClientVersion 为默认模拟的官方客户端版本
const DefaultClientVersion = "2.39.0"

// VersionProfile 表示一个官方客户端版本的身份与特性档案，字段随 profiles/<版本>/profile.json 载入
type VersionProfile struct {
	Version             string            `json:"version"`
	Electron            string            `json:"electron"`
	Chrome              string            `json:"chrome"`
	Changelists         map[string]string `json:"changelists"`
	HasViewportSnapshot bool              `json:"has_viewport_snapshot"`
	HasThemeActiveState bool              `json:"has_theme_active_state"`
}

// Changelist 返回该版本在指定系统与架构下的 language_server 构建号，缺省时回退到 windows/amd64
func (p VersionProfile) Changelist(osName, arch string) string {
	if cl := p.Changelists[osName+"/"+arch]; cl != "" {
		return cl
	}
	return p.Changelists["windows/amd64"]
}

//go:embed profiles/*/profile.json
var versionProfileFiles embed.FS

var (
	versionProfiles   map[string]VersionProfile
	supportedVersions []string
	activeVersion     atomic.Pointer[VersionProfile]
)

func init() {
	versionProfiles = make(map[string]VersionProfile)
	names, err := fs.Glob(versionProfileFiles, "profiles/*/profile.json")
	if err != nil {
		panic(err)
	}
	for _, name := range names {
		data, err := versionProfileFiles.ReadFile(name)
		if err != nil {
			panic(err)
		}
		var profile VersionProfile
		if err := json.Unmarshal(data, &profile); err != nil {
			panic(err)
		}
		versionProfiles[profile.Version] = profile
		supportedVersions = append(supportedVersions, profile.Version)
	}
	slices.SortFunc(supportedVersions, func(a, b string) int { return strings.Compare(b, a) })
	def, ok := versionProfiles[DefaultClientVersion]
	if !ok {
		panic("missing default client version profile: " + DefaultClientVersion)
	}
	activeVersion.Store(&def)
}

// SupportedVersions 返回支持模拟的官方客户端版本列表，按版本号降序排列
func SupportedVersions() []string {
	return slices.Clone(supportedVersions)
}

// IsSupportedVersion 报告 version 是否在支持的官方客户端版本档案中
func IsSupportedVersion(version string) bool {
	_, ok := versionProfiles[version]
	return ok
}

// ProfileOf 返回指定版本的身份与特性档案
func ProfileOf(version string) (VersionProfile, bool) {
	p, ok := versionProfiles[version]
	return p, ok
}

// ActiveVersion 返回当前生效的官方客户端版本档案
func ActiveVersion() VersionProfile {
	return *activeVersion.Load()
}

// ClientVersion 返回当前生效的官方客户端版本号
func ClientVersion() string {
	return activeVersion.Load().Version
}

// SetClientVersion 切换当前生效的官方客户端版本档案，下一次请求按新版本发出；版本不受支持时返回 false
func SetClientVersion(version string) bool {
	p, ok := versionProfiles[version]
	if !ok {
		return false
	}
	activeVersion.Store(&p)
	return true
}
