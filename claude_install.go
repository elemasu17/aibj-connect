package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Claude Code ships one signed native binary per platform as an npm package.
// The mainland mirror serves the same bytes and npm registry signatures, so the
// package is accepted only if npm's signature and the sha512 integrity match.
const (
	claudePackagePrefix = "@anthropic-ai/claude-code-"
	claudeChannel       = "stable"
	maxClaudeBinary     = 1 << 30
	// npm's current registry signing key, published at registry.npmjs.org/-/npm/v1/keys.
	npmKeyID  = "SHA256:DhQ8wR5APBvFHLF/+Tc+AYvPOdTpcIDqOhxsBHRwC7U"
	npmKeyPEM = "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEY6Ya7W++7aUPzvMTrezH6Ycx3c+HOKYCcNGybJZSCJq/fd7Qa8uuAKtdIkUQtQiEKERhAmE5lMMJhP8OkDOa2g=="
)

type claudeRegistry struct {
	name, meta string
	tarball    func(pkg, base, version string) string
}

// The mirror redirects tarballs to its CDN. The downloader refuses redirects,
// so request the CDN path directly. npmjs.org is the fallback outside China.
var claudeRegistries = []claudeRegistry{
	{"npmmirror", "https://registry.npmmirror.com", func(pkg, base, version string) string {
		return "https://cdn.npmmirror.com/packages/" + strings.Replace(pkg, "@", "%40", 1) + "/" + version + "/" + base + "-" + version + ".tgz"
	}},
	{"npmjs", "https://registry.npmjs.org", func(pkg, base, version string) string {
		return "https://registry.npmjs.org/" + pkg + "/-/" + base + "-" + version + ".tgz"
	}},
}

var claudeVersionPattern = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,6}$`)

func claudePlatform(goos, goarch string) (string, error) {
	osName := map[string]string{"darwin": "darwin", "windows": "win32"}[goos]
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[goarch]
	if osName == "" || arch == "" {
		return "", errors.New("Claude Code 安装仅支持 x64 和 ARM64 版 macOS 与 Windows")
	}
	return osName + "-" + arch, nil
}

type claudeRelease struct {
	pkg, version, integrity, link, source string
}

type npmManifest struct {
	Name    string
	Version string
	Dist    struct {
		Integrity  string
		Signatures []struct{ Keyid, Sig string }
	}
}

// Check the registry signature before trusting the version or the digest.
func (m npmManifest) verify(pkg string) ([]byte, error) {
	if m.Name != pkg || !claudeVersionPattern.MatchString(m.Version) {
		return nil, errors.New("Claude Code 版本信息无效")
	}
	digest, ok := strings.CutPrefix(m.Dist.Integrity, "sha512-")
	sum, err := base64.StdEncoding.DecodeString(digest)
	if !ok || err != nil || len(sum) != sha512.Size {
		return nil, errors.New("Claude Code 安装包缺少 sha512 校验值")
	}
	der, _ := base64.StdEncoding.DecodeString(npmKeyPEM)
	parsed, err := x509.ParsePKIXPublicKey(der)
	key, isECDSA := parsed.(*ecdsa.PublicKey)
	if err != nil || !isECDSA {
		return nil, errors.New("内置的 npm 签名公钥无效")
	}
	message := sha256.Sum256([]byte(m.Name + "@" + m.Version + ":" + m.Dist.Integrity))
	for _, s := range m.Dist.Signatures {
		sig, err := base64.StdEncoding.DecodeString(s.Sig)
		if s.Keyid == npmKeyID && err == nil && ecdsa.VerifyASN1(key, message[:], sig) {
			return sum, nil
		}
	}
	return nil, errors.New("Claude Code 安装包的 npm 签名校验失败")
}

func latestClaude(ctx context.Context, transport http.RoundTripper, platform string) (claudeRelease, []byte, error) {
	pkg := claudePackagePrefix + platform
	client := &http.Client{Transport: transport, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var failures []string
	for _, registry := range claudeRegistries {
		m, err := fetchManifest(ctx, client, registry.meta+"/"+pkg+"/"+claudeChannel)
		if err == nil {
			var sum []byte
			if sum, err = m.verify(pkg); err == nil {
				base := strings.TrimPrefix(pkg, "@anthropic-ai/")
				return claudeRelease{pkg, m.Version, m.Dist.Integrity, registry.tarball(pkg, base, m.Version), registry.name}, sum, nil
			}
		}
		if ctx.Err() != nil {
			return claudeRelease{}, nil, ctx.Err()
		}
		failures = append(failures, registry.name+"："+err.Error())
	}
	return claudeRelease{}, nil, errors.New("无法获取 Claude Code 版本信息（" + strings.Join(failures, "；") + "）")
}

func fetchManifest(ctx context.Context, client *http.Client, link string) (npmManifest, error) {
	var m npmManifest
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return m, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return m, errors.New("网络请求未完成")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return m, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&m) != nil {
		return m, errors.New("版本信息格式无效")
	}
	return m, nil
}

func fileSHA512(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha512.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}

// Download through the resumable installer cache, then check the tarball
// digest that the registry signature covers.
func downloadClaude(ctx context.Context, transport http.RoundTripper, release claudeRelease, sum []byte, dir string, report desktopProgress) (string, error) {
	return downloadProduct(ctx, transport, "Claude Code", release.source, release.link, dir, report, func(path string) error {
		report(100, "正在核对 Claude Code 安装包…")
		got, err := fileSHA512(path)
		if err != nil {
			return err
		}
		if string(got) != string(sum) {
			return errors.New("Claude Code 安装包校验值不符")
		}
		return nil
	})
}

func claudeExeName(goos string) string {
	if goos == "windows" {
		return "claude.exe"
	}
	return "claude"
}

// Copy only the native binary out of the package. Nothing else is unpacked.
func extractClaude(tgz, dest, exe string) error {
	f, err := os.Open(tgz)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return errors.New("Claude Code 安装包格式无效")
	}
	defer gz.Close()
	archive := tar.NewReader(gz)
	for {
		h, err := archive.Next()
		if err == io.EOF {
			return errors.New("Claude Code 安装包中没有可执行文件")
		}
		if err != nil {
			return errors.New("Claude Code 安装包格式无效")
		}
		if h.Name != "package/"+exe {
			continue
		}
		if h.Typeflag != tar.TypeReg || h.Size <= 0 || h.Size > maxClaudeBinary {
			return errors.New("Claude Code 安装包中的可执行文件异常")
		}
		out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0755)
		if err != nil {
			return err
		}
		n, err := io.Copy(out, io.LimitReader(archive, h.Size))
		if err == nil {
			err = out.Sync()
		}
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err == nil && n != h.Size {
			err = errors.New("Claude Code 可执行文件不完整")
		}
		if err != nil {
			os.Remove(dest)
		}
		return err
	}
}

var claudeVersionOutput = regexp.MustCompile(`^([0-9]+\.[0-9]+\.[0-9]+)\b`)

// Report the version of an existing launcher, or "" when it is missing or unusable.
func claudeVersion(path string) string {
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Env = append(os.Environ(), "DISABLE_AUTOUPDATER=1")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	if m := claudeVersionOutput.FindStringSubmatch(strings.TrimSpace(string(out))); m != nil {
		return m[1]
	}
	return ""
}

func claudeLauncher() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "bin", claudeExeName(runtime.GOOS)), nil
}

// ensureClaude installs the current stable release unless the launcher already
// runs it. A copy from Homebrew, npm or WinGet stays in charge of its own
// updates, and an unreachable registry keeps a working installation.
func ensureClaude(ctx context.Context, interactive bool, report desktopProgress) (string, error) {
	launcher, err := claudeLauncher()
	if err != nil {
		return "", err
	}
	platform, err := claudePlatform(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", err
	}
	installed := claudeVersion(launcher)
	if installed == "" {
		if other, err := exec.LookPath(claudeExeName(runtime.GOOS)); err == nil && filepath.IsAbs(other) {
			if version := claudeVersion(other); version != "" {
				fmt.Fprintf(os.Stderr, "已检测到 Claude Code %s（%s），跳过安装。\n", version, other)
				return other, nil
			}
		}
	}
	report(0, "正在查询 Claude Code 最新稳定版…")
	release, sum, err := latestClaude(ctx, nil, platform)
	if err != nil {
		if installed != "" {
			fmt.Fprintf(os.Stderr, "%v\n继续使用已安装的 Claude Code %s。\n", err, installed)
			return launcher, nil
		}
		return "", err
	}
	if installed == release.version {
		fmt.Fprintf(os.Stderr, "Claude Code %s 已是最新稳定版。\n", installed)
		return launcher, nil
	}
	if installed != "" {
		fmt.Fprintf(os.Stderr, "已安装 Claude Code %s，将更新到 %s。\n", installed, release.version)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(cache, 0700); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(cache, "aibj-claude-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	tgz, err := downloadClaude(ctx, nil, release, sum, stage, report)
	if err != nil {
		return "", fmt.Errorf("未能下载 Claude Code：%w\n再次运行「安装并配置」会尝试续传。", err)
	}
	if err := placeClaude(tgz, launcher, release.version); err != nil {
		return "", fmt.Errorf("未能安装 Claude Code：%w", err)
	}
	if got := claudeVersion(launcher); got != release.version {
		return "", errors.New("Claude Code 已写入，但无法运行。请检查安全软件是否拦截了 " + launcher)
	}
	fmt.Fprintf(os.Stderr, "已安装 Claude Code %s：%s\n", release.version, launcher)
	if interactive {
		if err := cleanupProduct(ctx, "Claude Code", tgz, askInstallerCleanup); err != nil {
			fmt.Fprintln(os.Stderr, "未能清理安装包，将继续配置。")
		}
	}
	return launcher, nil
}
