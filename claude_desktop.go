package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
)

// Claude Desktop installers come from Anthropic's download host or from the
// AIBJ mirror of the same files. Either way the helper checks Anthropic's
// code signature before installing, so the source only affects speed.
const (
	claudeOfficialAPI = "https://api.anthropic.com/api/desktop/"
	claudeOfficialCDN = "downloads.claude.ai"
	claudeMirrorBase  = "https://aibj.me/downloads/claude-desktop/"
	claudeMirrorIndex = claudeMirrorBase + "latest.json"
)

type claudeSource string

const (
	claudeFromMirror   claudeSource = "mirror"
	claudeFromOfficial claudeSource = "official"
)

var claudeSources = []struct {
	source claudeSource
	label  string
}{
	{claudeFromMirror, "AIBJ 国内镜像（推荐，速度较快）"},
	{claudeFromOfficial, "Claude 官网（需要能访问 claude.ai 的网络）"},
}

func parseClaudeSource(s string) (claudeSource, error) {
	switch claudeSource(strings.ToLower(s)) {
	case "", claudeFromMirror:
		return claudeFromMirror, nil
	case claudeFromOfficial:
		return claudeFromOfficial, nil
	}
	return "", errors.New("下载来源仅支持 mirror 或 official")
}

// The platform key matches Anthropic's redirect API: win32/x64/msix, darwin/universal/dmg.
func claudeDesktopPlatform(goos, goarch string) (string, error) {
	switch {
	case goos == "darwin":
		return "darwin/universal/dmg", nil
	case goos == "windows" && goarch == "amd64":
		return "win32/x64/msix", nil
	case goos == "windows" && goarch == "arm64":
		return "win32/arm64/msix", nil
	}
	return "", errors.New("Claude 桌面版仅支持 macOS 和 x64、ARM64 版 Windows")
}

type claudeDesktopRelease struct {
	version, link, source string
	sha256                string // Mirror only; the code signature is checked either way.
}

var (
	claudeDesktopVersion = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,6}\.[0-9]{1,6}$`)
	claudeDesktopFile    = regexp.MustCompile(`^Claude-[0-9a-f]{40}\.(msix|dmg)$`)
)

// Accept only Anthropic's own release layout: /releases/<os>/<arch>/<version>/Claude-<sha1>.<ext>.
func officialClaudeLink(platform, link string) (claudeDesktopRelease, error) {
	u, err := url.Parse(link)
	parts := strings.Split(platform, "/")
	if err != nil || u.Scheme != "https" || u.Host != claudeOfficialCDN || u.RawQuery != "" || u.User != nil {
		return claudeDesktopRelease{}, errors.New("Claude 官网返回的下载地址无效")
	}
	segs := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if len(segs) != 5 || segs[0] != "releases" || segs[1] != parts[0] || segs[2] != parts[1] ||
		!claudeDesktopVersion.MatchString(segs[3]) || !claudeDesktopFile.MatchString(segs[4]) || path.Ext(segs[4]) != "."+parts[2] {
		return claudeDesktopRelease{}, errors.New("Claude 官网返回的下载地址无效")
	}
	return claudeDesktopRelease{segs[3], link, "Claude 官网", ""}, nil
}

// The mirror index lists the same release files under the mirror's own path.
type mirrorIndex struct {
	Version string
	Files   map[string]string
	SHA256  map[string]string
}

func latestClaudeDesktop(ctx context.Context, transport http.RoundTripper, source claudeSource, platform string) (claudeDesktopRelease, error) {
	client := &http.Client{Transport: transport, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	get := func(link string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
		if err != nil {
			return nil, err
		}
		res, err := client.Do(req)
		if err != nil {
			return nil, errors.New("网络请求未完成")
		}
		return res, nil
	}
	if source == claudeFromOfficial {
		res, err := get(claudeOfficialAPI + platform + "/latest/redirect")
		if err != nil {
			return claudeDesktopRelease{}, fmt.Errorf("无法连接 Claude 官网：%w。可改选 AIBJ 国内镜像", err)
		}
		res.Body.Close()
		if res.StatusCode < 300 || res.StatusCode > 308 {
			return claudeDesktopRelease{}, fmt.Errorf("Claude 官网返回 HTTP %d。可改选 AIBJ 国内镜像", res.StatusCode)
		}
		return officialClaudeLink(platform, res.Header.Get("Location"))
	}
	res, err := get(claudeMirrorIndex)
	if err != nil {
		return claudeDesktopRelease{}, fmt.Errorf("无法连接 AIBJ 国内镜像：%w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return claudeDesktopRelease{}, fmt.Errorf("AIBJ 国内镜像返回 HTTP %d。可改选 Claude 官网", res.StatusCode)
	}
	var index mirrorIndex
	if json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&index) != nil || !claudeDesktopVersion.MatchString(index.Version) {
		return claudeDesktopRelease{}, errors.New("AIBJ 国内镜像的版本信息无效")
	}
	file := index.Files[platform]
	if !claudeDesktopFile.MatchString(file) || path.Ext(file) != "."+strings.Split(platform, "/")[2] {
		return claudeDesktopRelease{}, errors.New("AIBJ 国内镜像暂无此系统的安装包。可改选 Claude 官网")
	}
	sum := strings.ToLower(index.SHA256[platform])
	if len(sum) != 64 || strings.Trim(sum, "0123456789abcdef") != "" {
		return claudeDesktopRelease{}, errors.New("AIBJ 国内镜像缺少安装包校验值")
	}
	return claudeDesktopRelease{index.Version, claudeMirrorBase + index.Version + "/" + strings.ReplaceAll(platform, "/", "-") + "/" + file, "AIBJ 国内镜像", sum}, nil
}
