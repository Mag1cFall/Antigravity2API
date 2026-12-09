package app

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/minio/selfupdate"
	"golang.org/x/mod/semver"
)

// releaseRepo 是 GitHub 仓库网页地址，版本号取 releases/latest 的跳转，发行说明取 releases.atom，发行包取 releases/download
const releaseRepo = "https://github.com/Mag1cFall/Antigravity2API"

// releaseCheckInterval 是最新发行版本的缓存时长
const releaseCheckInterval = time.Hour

// releaseCheckTimeout 是读取一次最新发行版本的总时限
const releaseCheckTimeout = 10 * time.Second

// Version 返回构建时记录的模块版本，标签构建为发行版本号
func Version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}

// githubRelease 是最新正式发行版本：版本号、GitHub 渲染的 HTML 发行说明、发布页地址与发布时间
type githubRelease struct {
	TagName     string
	Body        string
	HTMLURL     string
	PublishedAt time.Time
}

// releaseFeed 是 releases.atom 中用到的字段
type releaseFeed struct {
	Entries []struct {
		Updated time.Time `xml:"updated"`
		Link    struct {
			Href string `xml:"href,attr"`
		} `xml:"link"`
		Content string `xml:"content"`
	} `xml:"entry"`
}

// updateStatus 是 GET /api/update 的响应
type updateStatus struct {
	Current     string          `json:"current"`
	Latest      string          `json:"latest,omitempty"`
	Available   bool            `json:"available"`
	Mode        string          `json:"mode"`
	Notes       string          `json:"notes,omitempty"`
	URL         string          `json:"url,omitempty"`
	PublishedAt time.Time       `json:"published_at,omitzero"`
	CheckedAt   time.Time       `json:"checked_at,omitzero"`
	Error       string          `json:"error,omitempty"`
	Updating    bool            `json:"updating"`
	Progress    *updateProgress `json:"progress,omitempty"`
	// LogDir 是服务日志目录的绝对路径
	LogDir string `json:"log_dir"`
}

// updateProgress 是在线更新的阶段（download、install、restart）与发行包的已下载和总字节数，总字节数未知时为 0
type updateProgress struct {
	Stage      string `json:"stage"`
	Downloaded int64  `json:"downloaded"`
	Total      int64  `json:"total"`
}

// updateConflict 是当前状态不允许更新时的错误，管理 API 以 409 返回
type updateConflict string

// Error 返回冲突原因
func (e updateConflict) Error() string { return string(e) }

// selfUpdater 读取最新发行版本、下载发行包并安装到当前可执行文件
type selfUpdater struct {
	server     *server
	version    string
	mode       string
	releaseURL string
	executable string
	mu         sync.Mutex
	release    *githubRelease
	checked    time.Time
	checkErr   error
	updating   bool
	progress   updateProgress
}

// newSelfUpdater 按构建版本创建更新器，替换目标为当前可执行文件
func newSelfUpdater(s *server) *selfUpdater {
	version := Version()
	executable, _ := os.Executable()
	return &selfUpdater{server: s, version: version, mode: updateMode(version), releaseURL: releaseRepo, executable: executable}
}

// updateMode 返回更新方式：development 为源码构建，container 随镜像更新，binary 可原地替换
func updateMode(version string) string {
	if !semver.IsValid(version) || semver.Prerelease(version) != "" || semver.Build(version) != "" {
		return "development"
	}
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(marker); err == nil {
			return "container"
		}
	}
	return "binary"
}

// status 返回当前版本与最新发行版本，refresh 为 true 或缓存过期时重新读取；非 binary 方式不读取
func (u *selfUpdater) status(ctx context.Context, refresh bool) (updateStatus, error) {
	u.mu.Lock()
	stale := u.mode == "binary" && (refresh || time.Since(u.checked) >= releaseCheckInterval)
	u.mu.Unlock()
	if stale {
		release, err := u.fetchRelease(ctx)
		if ctx.Err() != nil {
			return updateStatus{}, ctx.Err()
		}
		if err != nil {
			slog.Warn("检查更新失败 | 错误="+err.Error(), "source", "service")
		}
		u.mu.Lock()
		u.checked, u.checkErr = time.Now(), err
		if err == nil {
			u.release = release
		}
		u.mu.Unlock()
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.statusLocked(), nil
}

// apply 下载并安装最新发行包，成功后进入 restart 阶段，重启由调用方在回复之后发起
func (u *selfUpdater) apply(ctx context.Context) (updateStatus, error) {
	u.mu.Lock()
	switch {
	case u.mode == "container":
		u.mu.Unlock()
		return updateStatus{}, updateConflict("Docker 部署随镜像更新")
	case u.mode != "binary":
		u.mu.Unlock()
		return updateStatus{}, updateConflict("源码构建不支持在线更新")
	case u.updating:
		u.mu.Unlock()
		return updateStatus{}, updateConflict("更新正在进行")
	}
	u.updating = true
	u.progress = updateProgress{Stage: "download"}
	u.mu.Unlock()
	release, err := u.fetchRelease(ctx)
	if err == nil && semver.Compare(release.TagName, u.version) <= 0 {
		err = updateConflict("当前已是最新版本 " + u.version)
	}
	if err == nil {
		slog.Info("在线更新 | 阶段=1/2 下载发行包 | 版本="+release.TagName, "source", "service")
		err = u.install(ctx, release)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if err != nil {
		u.updating = false
		slog.Error("在线更新失败 | 错误="+err.Error(), "source", "service")
		return updateStatus{}, err
	}
	u.release, u.checked, u.checkErr = release, time.Now(), nil
	u.progress.Stage = "restart"
	slog.Info("在线更新完成 | 版本="+release.TagName, "source", "service")
	return u.statusLocked(), nil
}

// statusLocked 在持有锁时生成更新状态
func (u *selfUpdater) statusLocked() updateStatus {
	status := updateStatus{Current: u.version, Mode: u.mode, CheckedAt: u.checked, Updating: u.updating}
	status.LogDir, _ = filepath.Abs(filepath.Join(u.server.boot.RuntimeDir, "logs"))
	if u.updating {
		progress := u.progress
		status.Progress = &progress
	}
	if u.checkErr != nil {
		status.Error = u.checkErr.Error()
	}
	if release := u.release; release != nil {
		status.Latest, status.Notes, status.URL, status.PublishedAt = release.TagName, release.Body, release.HTMLURL, release.PublishedAt
		status.Available = semver.Compare(release.TagName, u.version) > 0
	}
	return status
}

// fetchRelease 读取最新正式发行版本，总时限 releaseCheckTimeout
func (u *selfUpdater) fetchRelease(ctx context.Context) (*githubRelease, error) {
	ctx, cancel := context.WithTimeout(ctx, releaseCheckTimeout)
	defer cancel()
	release, err := u.latestRelease(ctx)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("GitHub 在 %d 秒内没有响应", int(releaseCheckTimeout/time.Second))
		}
		return nil, fmt.Errorf("读取最新发行版本: %w", err)
	}
	return release, nil
}

// latestRelease 从 releases/latest 的跳转目标取版本号与发布页地址，再从 releases.atom 中该版本的条目取发行说明与发布时间
func (u *selfUpdater) latestRelease(ctx context.Context) (*githubRelease, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, u.releaseURL+"/releases/latest", nil)
	if err != nil {
		return nil, err
	}
	client := u.server.httpClient()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	response.Body.Close()
	location, err := response.Location()
	if err != nil {
		return nil, fmt.Errorf("HTTP %d %s", response.StatusCode, http.StatusText(response.StatusCode))
	}
	release := &githubRelease{TagName: releaseTag(location.Path), HTMLURL: location.String()}
	if release.TagName == "" {
		return nil, fmt.Errorf("最新发行版本跳转到 %s，其中没有版本号", location)
	}
	response, err = u.get(ctx, u.releaseURL+"/releases.atom", "application/atom+xml")
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	var feed releaseFeed
	if err := xml.NewDecoder(response.Body).Decode(&feed); err != nil {
		return nil, fmt.Errorf("解析发行说明: %w", err)
	}
	for _, entry := range feed.Entries {
		if link, err := url.Parse(entry.Link.Href); err == nil && releaseTag(link.Path) == release.TagName {
			release.Body, release.PublishedAt = strings.TrimSpace(entry.Content), entry.Updated
		}
	}
	return release, nil
}

// releaseTag 返回 /<仓库>/releases/tag/<版本号> 路径中的版本号，其他路径为空
func releaseTag(path string) string {
	_, tag, _ := strings.Cut(path, "/releases/tag/")
	if strings.Contains(tag, "/") {
		return ""
	}
	return tag
}

// download 经 releases/download 下载 release 中名为 name 的发行包
func (u *selfUpdater) download(ctx context.Context, release *githubRelease, name string) ([]byte, error) {
	response, err := u.get(ctx, u.releaseURL+"/releases/download/"+release.TagName+"/"+name, "application/octet-stream")
	if err != nil {
		return nil, fmt.Errorf("下载 %s: %w", name, err)
	}
	u.mu.Lock()
	u.progress = updateProgress{Stage: "download", Total: max(response.ContentLength, 0)}
	u.mu.Unlock()
	archive, err := io.ReadAll(io.TeeReader(response.Body, downloadCounter{u}))
	response.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("下载 %s: %w", name, err)
	}
	u.setStage("install")
	return archive, nil
}

// setStage 记录在线更新进入的阶段
func (u *selfUpdater) setStage(stage string) {
	u.mu.Lock()
	u.progress.Stage = stage
	u.mu.Unlock()
}

// downloadCounter 把流经的字节数计入在线更新的已下载字节数
type downloadCounter struct{ updater *selfUpdater }

// Write 累加 p 的字节数
func (c downloadCounter) Write(p []byte) (int, error) {
	c.updater.mu.Lock()
	c.updater.progress.Downloaded += int64(len(p))
	c.updater.mu.Unlock()
	return len(p), nil
}

// get 按实时代理配置发出 GET，非 200 响应返回错误
func (u *selfUpdater) get(ctx context.Context, address string, accept string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", accept)
	response, err := u.server.httpClient().Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 512))
		response.Body.Close()
		return nil, fmt.Errorf("HTTP %d %s", response.StatusCode, strings.TrimSpace(string(body)))
	}
	return response, nil
}

// replaceExecutable 下载当前构建对应的发行包，取出可执行文件替换正在运行的可执行文件
func (u *selfUpdater) replaceExecutable(ctx context.Context, release *githubRelease) error {
	name := releasePackage(release.TagName)
	archive, err := u.download(ctx, release, name)
	if err != nil {
		return err
	}
	executable, _, err := openExecutable(archive, name, executableName())
	if err != nil {
		return err
	}
	defer executable.Close()
	slog.Info("在线更新 | 阶段=2/2 替换可执行文件 | 版本="+release.TagName, "source", "service")
	if err := selfupdate.Apply(executable, selfupdate.Options{TargetPath: u.executable}); err != nil {
		if rollback := selfupdate.RollbackError(err); rollback != nil {
			return fmt.Errorf("替换可执行文件: %w；恢复原文件失败: %v", err, rollback)
		}
		return fmt.Errorf("替换可执行文件: %w", err)
	}
	return nil
}

// removeReplaced 删除在线更新替换后留在可执行文件旁的旧版本：Wails 更新器改名的 <文件名>.old.<时间> 与 selfupdate 隐藏的 .<文件名>.old
func (u *selfUpdater) removeReplaced() {
	directory, name := filepath.Split(u.executable)
	entries, _ := os.ReadDir(directory)
	for _, entry := range entries {
		if file := entry.Name(); strings.HasPrefix(file, name+".old.") || file == "."+name+".old" {
			if err := os.Remove(filepath.Join(directory, file)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				slog.Warn("删除在线更新留下的旧版本失败 | 错误="+err.Error(), "source", "service")
			}
		}
	}
}

// removeLegacyWebviewData 删除 v0.1.0 至 v0.1.6 的 Windows 桌面版写在运行数据目录 directory 里的 WebView2 数据目录 webview
func removeLegacyWebviewData(directory string) {
	if err := os.RemoveAll(filepath.Join(directory, "webview")); err != nil {
		slog.Warn("删除旧版本留下的浏览器数据目录失败 | 错误="+err.Error(), "source", "service")
	}
}

// executableName 返回发行包中可执行文件的文件名
func executableName() string {
	if runtime.GOOS == "windows" {
		return "antigravity2api.exe"
	}
	return "antigravity2api"
}

// openExecutable 打开 zip 或 tar.gz 发行包中名为 binary 的可执行文件，边读边解压，返回其读取器与解压后的字节数
func openExecutable(archive []byte, name string, binary string) (io.ReadCloser, int64, error) {
	if strings.HasSuffix(name, ".zip") {
		reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
		if err != nil {
			return nil, 0, fmt.Errorf("读取发行包: %w", err)
		}
		for _, file := range reader.File {
			if path.Base(file.Name) != binary {
				continue
			}
			opened, err := file.Open()
			if err != nil {
				return nil, 0, fmt.Errorf("读取发行包: %w", err)
			}
			return opened, int64(file.UncompressedSize64), nil
		}
		return nil, 0, fmt.Errorf("发行包中没有 %s", binary)
	}
	compressed, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, 0, fmt.Errorf("读取发行包: %w", err)
	}
	reader := tar.NewReader(compressed)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil, 0, fmt.Errorf("发行包中没有 %s", binary)
		}
		if err != nil {
			return nil, 0, fmt.Errorf("读取发行包: %w", err)
		}
		if header.Typeflag == tar.TypeReg && path.Base(header.Name) == binary {
			return io.NopCloser(reader), header.Size, nil
		}
	}
}

// getUpdate 返回当前版本与最新发行版本，?refresh=1 时重新读取
func (s *server) getUpdate(w http.ResponseWriter, r *http.Request) {
	status, err := s.updater.status(r.Context(), r.URL.Query().Get("refresh") == "1")
	if err != nil {
		writeError(w, http.StatusBadGateway, "update_check_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, status)
}

// postUpdate 下载并安装最新发行版本，成功后写出 202 再重启到新版本；管理端断开时更新照常完成
func (s *server) postUpdate(w http.ResponseWriter, r *http.Request) {
	status, err := s.updater.apply(context.WithoutCancel(r.Context()))
	var conflict updateConflict
	switch {
	case errors.As(err, &conflict):
		writeError(w, http.StatusConflict, "update_conflict", err.Error())
	case err != nil:
		writeError(w, http.StatusBadGateway, "update_failed", err.Error())
	default:
		writeJSON(w, http.StatusAccepted, status)
		http.NewResponseController(w).Flush()
		s.deps.Restart()
	}
}
