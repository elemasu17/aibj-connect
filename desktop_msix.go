package main

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// Only the native x64 and ARM64 helpers are shipped. Never accept a download
// URL or executable path from the command line, a redirect or the response.
func desktopMSIXURL(arch string) string {
	const base = "https://persistent.oaistatic.com/codex-app-prod/"
	switch arch {
	case "amd64":
		return base + "ChatGPT-x64.msix"
	case "arm64":
		return base + "ChatGPT-arm64.msix"
	default:
		return ""
	}
}

type desktopProgress func(percent int, message string)

func downloadDesktopMSIX(ctx context.Context, transport http.RoundTripper, arch, dir string, report desktopProgress) (string, error) {
	link := desktopMSIXURL(arch)
	if link == "" {
		return "", errors.New("助手支持 x64 和 ARM64 版 Windows")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return "", err
	}
	client := &http.Client{
		Transport:     transport,
		Timeout:       45 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("OpenAI 下载服务器返回 HTTP %d", res.StatusCode)
	}
	const maxSize = 2 << 30
	if res.ContentLength <= 0 || res.ContentLength > maxSize {
		return "", errors.New("安装包大小异常")
	}
	path := filepath.Join(dir, filepath.Base(link))
	partial := path + ".part"
	out, err := os.OpenFile(partial, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	defer os.Remove(partial)
	defer out.Close()
	total := res.ContentLength
	last := -1
	buf := make([]byte, 128*1024)
	for n := int64(0); n < total; {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		size, err := io.ReadFull(res.Body, buf[:min(int64(len(buf)), total-n)])
		if err != nil {
			return "", fmt.Errorf("下载中断：%w", err)
		}
		if _, err := out.Write(buf[:size]); err != nil {
			return "", err
		}
		n += int64(size)
		if percent := int(n * 100 / total); percent != last {
			report(percent, fmt.Sprintf("正在下载 ChatGPT  %d%%  （%.1f / %.1f MB）", percent, float64(n)/1e6, float64(total)/1e6))
			last = percent
		}
	}
	if err := out.Close(); err != nil {
		return "", err
	}
	report(100, "正在核对安装包和数字签名…")
	if err := checkMSIXIdentity(partial, arch); err != nil {
		return "", err
	}
	if err := os.Rename(partial, path); err != nil {
		return "", err
	}
	return path, nil
}

// Inspect the manifest without unpacking any application files. Windows
// verifies the actual signature separately before App Installer is opened.
func checkMSIXIdentity(path, arch string) error {
	z, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer z.Close()
	var manifest *zip.File
	for _, f := range z.File {
		if f.Name == "AppxManifest.xml" {
			if manifest != nil || f.UncompressedSize64 > 2<<20 {
				return errors.New("安装包清单异常")
			}
			manifest = f
		}
	}
	if manifest == nil {
		return errors.New("缺少安装包清单")
	}
	r, err := manifest.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, 2<<20))
	if err != nil {
		return err
	}
	var pkg struct {
		XMLName  xml.Name `xml:"Package"`
		Identity []struct {
			Name      string `xml:"Name,attr"`
			Publisher string `xml:"Publisher,attr"`
			Arch      string `xml:"ProcessorArchitecture,attr"`
		} `xml:"Identity"`
	}
	if err := xml.Unmarshal(data, &pkg); err != nil || len(pkg.Identity) != 1 {
		return errors.New("无法识别安装包清单")
	}
	id := pkg.Identity[0]
	// Publisher ID 2p2nqsd0c76g0 in the installed package family.
	if id.Name != "OpenAI.Codex" || id.Publisher != "CN=50BDFD77-8903-4850-9FFE-6E8522F64D5B" ||
		!(arch == "amd64" && id.Arch == "x64" || arch == "arm64" && id.Arch == "arm64") {
		return errors.New("安装包的应用、发布者或处理器架构不符")
	}
	return nil
}
