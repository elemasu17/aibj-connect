package main

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type msixTransport func(*http.Request) (*http.Response, error)

func (f msixTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fakeMSIX(t *testing.T, arch, publisher string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	file, err := z.Create("AppxManifest.xml")
	if err != nil {
		t.Fatal(err)
	}
	_, err = fmt.Fprintf(file, "\ufeff"+`<Package xmlns="http://schemas.microsoft.com/appx/manifest/foundation/windows10"><Identity Name="OpenAI.Codex" Publisher="%s" ProcessorArchitecture="%s" /></Package>`, publisher, arch)
	if err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const msixPublisher = "CN=50BDFD77-8903-4850-9FFE-6E8522F64D5B"

func TestDesktopMSIXDownload(t *testing.T) {
	for arch, name := range map[string]string{"amd64": "x64", "arm64": "arm64"} {
		t.Run(arch, func(t *testing.T) {
			pkg := fakeMSIX(t, name, msixPublisher)
			file := "ChatGPT-" + name + ".msix"
			isolateInstallerCache(t)
			dir := t.TempDir()
			fetch := msixTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() != "https://persistent.oaistatic.com/codex-app-prod/"+file || req.Method != "GET" {
					t.Fatalf("bad request %v", req)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(pkg)), ContentLength: int64(len(pkg))}, nil
			})
			last := -1
			path, err := downloadDesktopMSIX(context.Background(), fetch, arch, dir, func(n int, text string) {
				if n < last || n > 100 || text == "" {
					t.Fatal(n, text)
				}
				last = n
			})
			if err != nil || path != filepath.Join(dir, file) || last != 100 {
				t.Fatalf("path=%q progress=%d err=%v", path, last, err)
			}
			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, pkg) {
				t.Fatal("MSIX changed")
			}
		})
	}
}

func TestDesktopMSIXDownloadStopsBeforeHandoff(t *testing.T) {
	good := fakeMSIX(t, "x64", msixPublisher)
	for _, tc := range []struct {
		name   string
		status int
		body   []byte
		length int64
	}{
		{"redirect", 302, good, 0},
		{"server error", 503, good, 0},
		{"partial response", 206, good, 0},
		{"html", 200, []byte("login page"), 0},
		{"truncated", 200, good, int64(len(good) + 3)},
		{"oversize", 200, good, (2 << 30) + 1},
		{"unknown length", 200, good, -1},
		{"other publisher", 200, fakeMSIX(t, "x64", "CN=Another"), 0},
		{"wrong arch", 200, fakeMSIX(t, "arm64", msixPublisher), 0},
		{"canceled", 200, make([]byte, 300000), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateInstallerCache(t)
			dir := t.TempDir()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			fetch := msixTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				size := tc.length
				if size == 0 {
					size = int64(len(tc.body))
				}
				return &http.Response{StatusCode: tc.status, Header: http.Header{"Location": []string{"https://example.invalid/untrusted.msix"}}, Body: io.NopCloser(bytes.NewReader(tc.body)), ContentLength: size}, nil
			})
			path, err := downloadDesktopMSIX(ctx, fetch, "amd64", dir, func(int, string) {
				if tc.name == "canceled" {
					cancel()
				}
			})
			if err == nil || path != "" || calls != 1 {
				t.Fatalf("path=%q calls=%d err=%v", path, calls, err)
			}
			if tc.name == "canceled" && err != context.Canceled {
				t.Fatal(err)
			}
			if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
				t.Fatalf("partial files retained %v: %v", files, err)
			}
		})
	}
	if desktopMSIXURL("386") != "" {
		t.Fatal("unsupported architecture accepted")
	}
}

func TestWindowsMediaLinks(t *testing.T) {
	media, err := os.ReadFile("media-README.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		if !strings.Contains(string(media), desktopMSIXURL(arch)) {
			t.Fatal("offline instructions missing", arch)
		}
	}
}
