package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/gofrs/flock"
)

const cleanupWait = 20 * time.Second

func lockInstaller(name string) (string, func(), error) {
	root, err := os.UserCacheDir()
	if err != nil {
		return "", nil, err
	}
	dir := filepath.Join(root, "AIBJ", "CodexConnect", "downloads")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", nil, err
	}
	path := filepath.Join(dir, name)
	lock := flock.New(path + ".lock")
	ok, err := lock.TryLock()
	if err != nil {
		return "", nil, err
	}
	if !ok {
		return "", nil, errors.New("另一个助手正在处理同一个安装包，请稍后再试")
	}
	return path, func() { lock.Unlock() }, nil
}

func installerDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// The official URLs are mutable. A local digest only checks the retained
// bytes; the origin must also confirm this is still the current version.
func (d installerDownload) current(ctx context.Context, cached string) bool {
	var v installerVersion
	b, _, err := readOptional(cached + ".json")
	if err != nil || json.Unmarshal(b, &v) != nil || v.URL != d.link ||
		!strongETag.MatchString(v.ETag) || v.Total <= 0 || v.Total > maxInstallerSize || v.SHA256 == "" {
		return false
	}
	info, err := os.Lstat(cached)
	if err != nil || !info.Mode().IsRegular() || info.Size() != v.Total {
		return false
	}
	d.report(0, "正在核对本地 "+d.product+" 安装包是否为最新版…")
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, d.link, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Cache-Control", "no-cache")
	res, err := d.client.Do(req)
	if err != nil {
		return false
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK || res.Header.Get("ETag") != v.ETag || res.ContentLength != v.Total {
		return false
	}
	got, err := installerDigest(cached)
	return err == nil && got == v.SHA256
}

func (d installerDownload) retain(cached string) error {
	sum, err := installerDigest(d.part)
	if err != nil {
		return err
	}
	v := d.version
	v.SHA256 = sum
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.Rename(d.part, cached); err != nil {
		return err
	}
	return atomicFile(cached+".json", b)
}

func offerInstallerCleanup(ctx context.Context, dir string) error {
	name := "Codex.dmg"
	if runtime.GOOS == "windows" {
		name = filepath.Base(desktopMSIXURL(runtime.GOARCH))
	}
	return cleanupInstaller(ctx, filepath.Join(dir, name), askInstallerCleanup)
}

// Each install uses a private hard link. Only delete the cache entry if it
// still points to that exact file after the user has explicitly agreed.
func cleanupInstaller(ctx context.Context, staged string, ask func(string, time.Duration) bool) error {
	return cleanupProduct(ctx, "ChatGPT", staged, ask)
}

func cleanupProduct(ctx context.Context, product, staged string, ask func(string, time.Duration) bool) error {
	info, err := os.Lstat(staged)
	if err != nil || !info.Mode().IsRegular() || ctx.Err() != nil {
		return nil
	}
	question := fmt.Sprintf("%s 已安装。是否清理下载的安装包（%.1f MB）？\n\n保留后，下次安装同一版本时可直接使用。%d 秒内未确认将保留安装包。", product, float64(info.Size())/1e6, int(cleanupWait.Seconds()))
	if !ask(question, cleanupWait) || ctx.Err() != nil {
		return nil
	}
	cached, unlock, err := lockInstaller(filepath.Base(staged))
	if err != nil {
		return err
	}
	defer unlock()
	now, err := os.Lstat(cached)
	if err != nil || !os.SameFile(info, now) {
		return nil
	}
	if err := os.Remove(cached); err != nil {
		return err
	}
	if err := os.Remove(cached + ".json"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
