package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Allow space for the installed application and extraction in addition to the cached installer.
const offlineInstallSpace = 6 << 30

var errAlreadyOffline = errors.New("已是当前版本的 Claude 离线版")

var errOfflineSpace = errors.New("磁盘空间不足，安装 Claude 离线版需要约 9 GB 可用空间")

const offlineQuestion = "当前网络无法下载 Claude 组件，对话无法开始。是否改装离线版（约 2.5 GB）？"

type claudeRuntime struct {
	Version  string
	Manifest struct {
		Version   string
		Platforms map[string]struct {
			Checksum string
			Bundle   struct{ Checksum string }
		}
	}
}

// Look for the embedded release manifest without loading the entire archive.
// Limit memory and preserve enough overlap for a manifest crossing a read.
func runtimeManifest(r io.Reader) (claudeRuntime, bool) {
	const overlap = 64 << 10
	buf := make([]byte, (1<<20)+overlap)
	n := 0
	marker := []byte(`{"version":"`)
	for {
		read, err := io.ReadFull(r, buf[n:])
		n += read
		for b := buf[:n]; len(b) > 0; {
			start := bytes.Index(b, marker)
			if start < 0 {
				break
			}
			b = b[start:]
			var m claudeRuntime
			if json.NewDecoder(bytes.NewReader(b[:min(len(b), overlap)])).Decode(&m) == nil &&
				claudeDesktopVersion.MatchString(m.Version) && m.Version == m.Manifest.Version && len(m.Manifest.Platforms) > 0 {
				return m, true
			}
			b = b[len(marker):]
		}
		if err != nil {
			return claudeRuntime{}, false
		}
		n = copy(buf, buf[n-overlap:n])
	}
}

func populatedFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

func preseeded(resources string) bool {
	entries, err := os.ReadDir(filepath.Join(resources, "preseed", "claude-code"))
	return err == nil && len(entries) > 0
}

func verifiedRuntime(dir, hash string) bool {
	f, err := os.Open(filepath.Join(dir, ".verified"))
	if err != nil {
		return false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 128))
	return err == nil && validDigest(hash) && strings.TrimSpace(string(data)) == hash
}

func runtimeReady(resources, data, goos, arch string) bool {
	if preseeded(resources) {
		return true
	}
	f, err := os.Open(filepath.Join(resources, "app.asar"))
	if err != nil {
		return false
	}
	defer f.Close()
	m, ok := runtimeManifest(f)
	if !ok {
		return false
	}
	platform, err := claudeOfflinePlatform(goos, arch)
	if err != nil {
		return false
	}
	parts := strings.Split(platform, "/")
	entry := m.Manifest.Platforms[parts[0]+"-"+parts[1]]
	hash := entry.Checksum
	if goos == "darwin" {
		hash = entry.Bundle.Checksum
	}
	if !validDigest(hash) {
		return false
	}
	cli := filepath.Join(data, "claude-code", m.Version, hash[:12])
	if !verifiedRuntime(cli, hash) {
		return false
	}
	vm := filepath.Join(data, "vm_bundles", "claudevm.bundle")
	if goos == "windows" {
		return populatedFile(filepath.Join(cli, "claude.exe")) && populatedFile(filepath.Join(vm, "rootfs.vhdx"))
	}
	guest := filepath.Join(data, "claude-code-vm", m.Version)
	return populatedFile(filepath.Join(cli, "claude.app", "Contents", "MacOS", "claude")) && verifiedRuntime(guest, m.Manifest.Platforms["linux-"+parts[1]].Checksum) &&
		populatedFile(filepath.Join(guest, "claude")) && populatedFile(filepath.Join(vm, "rootfs.img"))
}

const componentURL = "https://downloads.claude.ai/claude-code-releases/stable"

func httpComponentProbe(ctx context.Context, transport http.RoundTripper) bool {
	client := http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, componentURL, nil)
	if err != nil {
		return false
	}
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return false
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 128))
	return err == nil && claudeDesktopVersion.MatchString(strings.TrimSpace(string(b)))
}

func componentsBlocked(ctx context.Context, probe func(context.Context) bool) bool {
	for i := 0; i < 2; i++ {
		attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
		ok := probe(attempt)
		cancel()
		if ok || ctx.Err() != nil {
			return false
		}
	}
	return true
}

func needsOffline(ctx context.Context, data string, installed bool) bool {
	if installed {
		resources, err := claudeResources()
		if err != nil || runtimeReady(resources, data, runtime.GOOS, runtime.GOARCH) {
			return false
		}
	}
	fmt.Fprintln(os.Stderr, "正在检查 Claude 组件下载连接…")
	return componentsBlocked(ctx, probeClaudeComponents)
}

// MSIX versions have a fourth component. A desktop release without it uses 0.
func compareDesktopVersions(a, b string) (int, error) {
	parse := func(s string) ([4]int, error) {
		var out [4]int
		parts := strings.Split(s, ".")
		if len(parts) == 3 || len(parts) == 4 {
			for i, p := range parts {
				n, err := strconv.ParseUint(p, 10, 32)
				if err != nil {
					return out, errors.New("无法识别 Claude 版本")
				}
				out[i] = int(n)
			}
			return out, nil
		}
		return out, errors.New("无法识别 Claude 版本")
	}
	x, err := parse(a)
	if err != nil {
		return 0, err
	}
	y, err := parse(b)
	if err != nil {
		return 0, err
	}
	for i := range x {
		if x[i] < y[i] {
			return -1, nil
		}
		if x[i] > y[i] {
			return 1, nil
		}
	}
	return 0, nil
}

func registeredClaudeVersion(name string) (string, error) {
	parts := strings.Split(name, "_")
	if len(parts) != 5 || parts[0] != "Claude" || parts[4] != "pzs8sxrjxfjjc" || strings.Count(parts[1], ".") != 3 {
		return "", errors.New("无法识别已安装的 Claude 版本")
	}
	_, err := compareDesktopVersions(parts[1], "0.0.0")
	return parts[1], err
}

func offlineUpgradeAllowed(installed, available string, allowSame bool) error {
	if installed == "" {
		return nil
	}
	cmp, err := compareDesktopVersions(installed, available)
	if err != nil {
		return err
	}
	if cmp > 0 || (!allowSame && cmp == 0) {
		return errors.New("暂无可替换的新版 Claude 离线包，已保留当前版本。请在网络恢复或新版发布后重试")
	}
	return nil
}
