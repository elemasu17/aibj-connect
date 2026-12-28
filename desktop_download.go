package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"time"
)

const (
	desktopDownloadBase = "https://persistent.oaistatic.com/codex-app-prod/"
	maxInstallerSize    = 4 << 30 // Claude's offline installers exceed 2 GiB.
	installerIdleLimit  = time.Minute
)

type desktopProgress func(percent int, message string)

// Both launchers and the command-line wrappers stage the completed file in a
// private directory on the cache volume. The cache owns the persistent link.
func stageDesktopInstaller(ctx context.Context, dir string, report desktopProgress) (string, error) {
	switch runtime.GOOS {
	case "windows":
		return downloadDesktopMSIX(ctx, nil, runtime.GOARCH, dir, report)
	case "darwin":
		return downloadInstaller(ctx, nil, desktopDownloadBase+"Codex.dmg", dir, report, nil)
	default:
		return "", errors.New("仅支持 macOS 和 Windows")
	}
}

type installerVersion struct {
	URL    string
	ETag   string
	Total  int64
	SHA256 string `json:",omitempty"`
}

// Only a strong entity tag identifies the exact bytes needed for If-Range.
var strongETag = regexp.MustCompile(`^"[!#-~]*"$`)

func savedInstaller(part, link string) (installerVersion, int64) {
	var v installerVersion
	info, err := os.Lstat(part)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return installerVersion{}, 0
	}
	b, _, err := readOptional(part + ".json")
	if err != nil || json.Unmarshal(b, &v) != nil || v.URL != link || !strongETag.MatchString(v.ETag) ||
		v.Total > maxInstallerSize || info.Size() >= v.Total {
		return installerVersion{}, 0
	}
	return v, info.Size()
}

func discardInstaller(part string) error {
	for _, path := range []string{part + ".json", part} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func downloadInstaller(ctx context.Context, transport http.RoundTripper, link, dir string, report desktopProgress, verify func(string) error) (string, error) {
	return downloadProduct(ctx, transport, "ChatGPT", "OpenAI", link, dir, report, verify)
}

// product names the download in progress messages and source names its server.
func downloadProduct(ctx context.Context, transport http.RoundTripper, product, source, link, dir string, report desktopProgress, verify func(string) error) (string, error) {
	name := filepath.Base(link)
	path := filepath.Join(dir, name)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return "", errors.New("安装包临时目录不可用")
	}
	cached, unlock, err := lockInstaller(name)
	if err != nil {
		return "", err
	}
	defer unlock()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("无法创建安装包文件，请重新运行助手")
	}
	client := &http.Client{
		Transport: transport,
		// fetch resets a one-minute idle timer on every read. Large offline
		// installers may legitimately take hours on a slow connection.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	d := installerDownload{client: client, link: link, part: cached + ".part", report: report, product: product, source: source}
	hit := d.current(ctx, cached)
	file := cached
	if hit {
		report(100, "已找到最新版 "+product+"，正在使用本地安装包…")
	} else {
		if err := d.run(ctx); err != nil {
			return "", err
		}
		defer discardInstaller(d.part)
		file = d.part
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if verify != nil {
		if err := verify(file); err != nil {
			return "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !hit {
		if err := d.retain(cached); err != nil {
			return "", err
		}
	}
	if err := os.Link(cached, path); err != nil {
		return "", err
	}
	return path, nil
}

type installerDownload struct {
	client          *http.Client
	link, part      string
	report          desktopProgress
	version         installerVersion
	product, source string
}

var (
	errDownloadInterrupted = errors.New("下载中断")
	errInvalidRange        = errors.New("安装包续传范围或版本不符")
)

func (d *installerDownload) run(ctx context.Context) error {
	v, offset := savedInstaller(d.part, d.link)
	for retries := 0; ; {
		err := d.fetch(ctx, v, offset)
		if err == nil {
			return nil
		}
		if offset > 0 && errors.Is(err, errInvalidRange) {
			// A stale range gets one clean request without Range or If-Range.
			if err := discardInstaller(d.part); err != nil {
				return err
			}
			v, offset = installerVersion{}, 0
			continue
		}
		v, offset = savedInstaller(d.part, d.link)
		if offset == 0 {
			discardInstaller(d.part)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if retries == 2 || offset == 0 || !errors.Is(err, errDownloadInterrupted) {
			return err
		}
		d.report(int(offset*100/v.Total), fmt.Sprintf("下载中断，正在重试（%d/2）…", retries+1))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second << retries):
			retries++
		}
	}
}

func (d *installerDownload) fetch(ctx context.Context, v installerVersion, offset int64) error {
	// A lost network can leave the socket open. Don't wait out the full
	// package timeout before retrying a stalled transfer.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	idle := time.AfterFunc(installerIdleLimit, cancel)
	defer idle.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.link, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept-Encoding", "identity")
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		req.Header.Set("If-Range", v.ETag)
	}
	res, err := d.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w：%w", errDownloadInterrupted, err)
	}
	defer res.Body.Close()
	if encoding := res.Header.Get("Content-Encoding"); encoding != "" && encoding != "identity" {
		return errors.New("安装包编码异常")
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	switch res.StatusCode {
	case http.StatusOK:
		// If-Range mismatch or no range support: consume this full response,
		// never append it to the local prefix.
		if res.ContentLength <= 0 || res.ContentLength > maxInstallerSize || res.Header.Get("Content-Range") != "" {
			return errors.New("安装包大小异常")
		}
		if err := discardInstaller(d.part); err != nil {
			return err
		}
		offset = 0
		v = installerVersion{URL: d.link, ETag: res.Header.Get("ETag"), Total: res.ContentLength}
	case http.StatusPartialContent:
		want := fmt.Sprintf("bytes %d-%d/%d", offset, v.Total-1, v.Total)
		if offset == 0 || res.Header.Get("ETag") != v.ETag || res.Header.Get("Content-Range") != want || res.ContentLength != v.Total-offset {
			return errInvalidRange
		}
		flags = os.O_WRONLY | os.O_APPEND
	case http.StatusRequestedRangeNotSatisfiable:
		return errInvalidRange
	case http.StatusRequestTimeout, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return fmt.Errorf("%w：%s 下载服务器返回 HTTP %d", errDownloadInterrupted, d.source, res.StatusCode)
	default:
		return fmt.Errorf("%s 下载服务器返回 HTTP %d", d.source, res.StatusCode)
	}

	out, err := os.OpenFile(d.part, flags, 0600)
	if err != nil {
		return err
	}
	defer out.Close()
	if info, err := out.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() != offset {
		return errInvalidRange
	}
	if offset == 0 && strongETag.MatchString(v.ETag) {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if err := atomicFile(d.part+".json", b); err != nil {
			return err
		}
	}
	if err := d.copy(ctx, out, res.Body, offset, v.Total, idle); err != nil {
		return err
	}
	d.version = v
	return out.Close()
}

func (d installerDownload) copy(ctx context.Context, out io.Writer, body io.Reader, offset, total int64, idle *time.Timer) error {
	last := -1
	action := "正在下载"
	if offset > 0 {
		action = "正在续传"
	}
	progress := func(n int64) {
		if percent := int(n * 100 / total); percent != last {
			d.report(percent, fmt.Sprintf("%s %s  %d%%  （%.1f / %.1f MB）", action, d.product, percent, float64(n)/1e6, float64(total)/1e6))
			last = percent
		}
	}
	if offset > 0 {
		progress(offset)
	}
	buf := make([]byte, 128*1024)
	for n := offset; n < total; {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("%w：%w", errDownloadInterrupted, err)
		}
		idle.Reset(installerIdleLimit)
		size, readErr := body.Read(buf[:min(int64(len(buf)), total-n)])
		if size > 0 {
			if _, err := out.Write(buf[:size]); err != nil {
				return err
			}
			n += int64(size)
			progress(n)
		}
		if readErr != nil && n < total {
			if readErr == io.EOF {
				readErr = io.ErrUnexpectedEOF
			}
			return fmt.Errorf("%w：%w", errDownloadInterrupted, readErr)
		}
	}
	return nil
}
