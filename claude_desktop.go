package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"aibj.cc/tools/aibj-connect/internal/claudemirror"
	"aibj.cc/tools/aibj-connect/internal/updatekey"
)

// Claude Desktop installers come from Anthropic's download host or from the
// AIBJ mirror of the same files. Either way the helper checks Anthropic's
// code signature before installing, so the source only affects speed.
const (
	claudeOfficialAPI = "https://api.anthropic.com/api/desktop/"
	claudeOfficialCDN = "downloads.claude.ai"
	claudeMirrorBase  = "https://dl.nfcshare.cn/claude-desktop/"
	claudeMirrorIndex = claudeMirrorBase + "latest.json"
)

type claudeSource string

const (
	claudeFromMirror   claudeSource = "mirror"
	claudeFromOfficial claudeSource = "official"
	claudeOffline      claudeSource = "offline"
)

var claudeSources = []struct {
	source claudeSource
	label  string
}{
	{claudeFromMirror, "AIBJ 镜像（推荐，国内可访问）"},
	{claudeFromOfficial, "Claude 官网（需能访问 claude.ai，自备梯子）"},
}

func parseClaudeSource(s string) (claudeSource, error) {
	switch claudeSource(strings.ToLower(s)) {
	case "", claudeFromMirror:
		return claudeFromMirror, nil
	case claudeFromOfficial, claudeOffline:
		return claudeSource(strings.ToLower(s)), nil
	}
	return "", errors.New("下载来源仅支持 mirror、official 或 offline")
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
	size                  int64
	sha256                string // Mirror only; the code signature is checked either way.
}

var (
	claudeDesktopVersion = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,6}\.[0-9]{1,6}$`)
	claudeStandardFile   = regexp.MustCompile(`^Claude-[0-9a-f]{40}\.(msix|dmg)$`)
)

// Accept only Anthropic's own release layout: /releases/<os>/<arch>/<version>/Claude-<sha1>.<ext>.
func officialClaudeLink(platform, link string) (claudeDesktopRelease, error) {
	u, err := url.Parse(link)
	parts := strings.Split(platform, "/")
	if len(parts) != 3 || err != nil || u.Scheme != "https" || u.Host != claudeOfficialCDN || u.RawQuery != "" || u.User != nil {
		return claudeDesktopRelease{}, errors.New("Claude 官网返回的下载地址无效")
	}
	segs := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if len(segs) != 5 || segs[0] != "releases" || segs[1] != parts[0] || segs[2] != parts[1] ||
		!claudeDesktopVersion.MatchString(segs[3]) || !claudeStandardFile.MatchString(segs[4]) || path.Ext(segs[4]) != "."+parts[2] {
		return claudeDesktopRelease{}, errors.New("Claude 官网返回的下载地址无效")
	}
	return claudeDesktopRelease{version: segs[3], link: link, source: "Claude 官网"}, nil
}

func claudeOfflinePlatform(goos, arch string) (string, error) {
	if goos == "windows" {
		goos = "win32"
	}
	if arch == "amd64" {
		arch = "x64"
	}
	if (goos != "win32" && goos != "darwin") || (arch != "arm64" && arch != "x64") {
		return "", errors.New("此系统没有 Claude 离线版")
	}
	return goos + "/" + arch + "/offline", nil
}

func mirrorRelease(raw []byte, platform, public string) (claudeDesktopRelease, error) {
	index, err := claudemirror.Verify(raw, public)
	if err != nil {
		return claudeDesktopRelease{}, err
	}
	f, ok := index.Files[platform]
	if !ok {
		return claudeDesktopRelease{}, errors.New("AIBJ 镜像暂无此系统的安装包")
	}
	// The upstream basename is only unique within a platform.
	link := claudeMirrorBase + strings.ReplaceAll(platform, "/", "-") + "/" + f.Name
	return claudeDesktopRelease{version: index.Version, link: link, source: "AIBJ 镜像", size: f.Size, sha256: f.SHA256}, nil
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
			return claudeDesktopRelease{}, fmt.Errorf("无法连接 Claude 官网：%w。可改选 AIBJ 镜像", err)
		}
		res.Body.Close()
		if res.StatusCode < 300 || res.StatusCode > 308 {
			return claudeDesktopRelease{}, fmt.Errorf("Claude 官网返回 HTTP %d。可改选 AIBJ 镜像", res.StatusCode)
		}
		return officialClaudeLink(platform, res.Header.Get("Location"))
	}
	res, err := get(claudeMirrorIndex)
	if err != nil {
		return claudeDesktopRelease{}, fmt.Errorf("无法连接 AIBJ 镜像：%w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return claudeDesktopRelease{}, fmt.Errorf("AIBJ 镜像返回 HTTP %d", res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, (64<<10)+1))
	if err != nil || len(raw) > 64<<10 {
		return claudeDesktopRelease{}, errors.New("无法读取 Claude 安装包索引")
	}
	return mirrorRelease(raw, platform, updatekey.Public)
}
