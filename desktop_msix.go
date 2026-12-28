package main

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"strings"
)

// Only the native x64 and ARM64 helpers are shipped. Never accept a download
// URL or executable path from the command line, a redirect or the response.
func desktopMSIXURL(arch string) string {
	switch arch {
	case "amd64":
		return desktopDownloadBase + "ChatGPT-x64.msix"
	case "arm64":
		return desktopDownloadBase + "ChatGPT-arm64.msix"
	default:
		return ""
	}
}

func downloadDesktopMSIX(ctx context.Context, transport http.RoundTripper, arch, dir string, report desktopProgress) (string, error) {
	link := desktopMSIXURL(arch)
	if link == "" {
		return "", errors.New("助手支持 x64 和 ARM64 版 Windows")
	}
	return downloadInstaller(ctx, transport, link, dir, report, func(path string) error {
		report(100, "正在核对安装包和数字签名…")
		return checkMSIXIdentity(path, arch)
	})
}

// Inspect the manifest without unpacking any application files. Windows
// verifies the actual signature separately before App Installer is opened.
func checkMSIXIdentity(path, arch string) error {
	return checkPackageIdentity(path, arch, "OpenAI.Codex", "CN=50BDFD77-8903-4850-9FFE-6E8522F64D5B")
}

// checkPackageIdentity requires one Identity element with this name, publisher and architecture.
func checkPackageIdentity(path, arch, name, publisher string) error {
	return checkMSIXRelease(path, arch, name, publisher, "", false)
}

func checkMSIXRelease(path, arch, name, publisher, version string, offline bool) error {
	z, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer z.Close()
	var manifest *zip.File
	var preseed bool
	for _, f := range z.File {
		if f.UncompressedSize64 > 0 && strings.HasPrefix(strings.ToLower(f.Name), "app/resources/preseed/claude-code/") {
			preseed = true
		}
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
			Version   string `xml:"Version,attr"`
			Name      string `xml:"Name,attr"`
			Publisher string `xml:"Publisher,attr"`
			Arch      string `xml:"ProcessorArchitecture,attr"`
		} `xml:"Identity"`
	}
	if err := xml.Unmarshal(data, &pkg); err != nil || len(pkg.Identity) != 1 {
		return errors.New("无法识别安装包清单")
	}
	id := pkg.Identity[0]
	if version != "" && (id.Version != version+".0" || preseed != offline) {
		return errors.New("Claude 安装包的版本或预装组件不符")
	}
	// The publisher's hash forms the package family ID, such as 2p2nqsd0c76g0.
	if id.Name != name || id.Publisher != publisher ||
		!(arch == "amd64" && id.Arch == "x64" || arch == "arm64" && id.Arch == "arm64") {
		return errors.New("安装包的应用、发布者或处理器架构不符")
	}
	return nil
}
