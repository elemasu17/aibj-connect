package main

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInstallerDownloadCache(t *testing.T) {
	for _, tc := range []string{"current", "updated", "damaged", "no validator", "wrong length", "wrong publisher"} {
		t.Run(tc, func(t *testing.T) {
			cache := isolateInstallerCache(t)
			data := fakeMSIX(t, "x64", msixPublisher)
			original := data
			tag := `"v1"`
			if tc == "no validator" {
				tag = ""
			}
			var methods []string
			fetch := msixTransport(func(req *http.Request) (*http.Response, error) {
				methods = append(methods, req.Method)
				checkInstallerRequest(t, req, 0)
				res := installerResponse(data, 0, tag)
				if req.Method == http.MethodHead {
					if req.Header.Get("Cache-Control") != "no-cache" {
						t.Fatal("stale version check")
					}
					res.Body = http.NoBody
					if tc == "wrong length" {
						res.ContentLength++
					}
				}
				return res, nil
			})
			download := func(dir string) (string, error) {
				return downloadDesktopMSIX(context.Background(), fetch, "amd64", dir, func(int, string) {})
			}
			dir := t.TempDir()
			if _, err := download(dir); err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			cached := filepath.Join(cache, "ChatGPT-x64.msix")
			if b, err := os.ReadFile(cached); err != nil || !bytes.Equal(b, original) {
				t.Fatal("missing retained package", err)
			}
			want := "GET HEAD GET"
			switch tc {
			case "current":
				want = "GET HEAD"
			case "updated":
				tag = `"v2"`
				data = append(data, 1)
			case "damaged":
				if err := os.WriteFile(cached, make([]byte, len(data)), 0600); err != nil {
					t.Fatal(err)
				}
			case "no validator":
				want = "GET GET"
			case "wrong publisher":
				tag = `"v2"`
				data = fakeMSIX(t, "x64", "CN=Another")
			}
			path, err := download(t.TempDir())
			if got := strings.Join(methods, " "); got != want {
				t.Fatalf("requests %s, want %s", got, want)
			}
			if tc == "wrong publisher" {
				if err == nil || path != "" {
					t.Fatal("unverified update accepted")
				}
				if b, err := os.ReadFile(cached); err != nil || !bytes.Equal(b, original) {
					t.Fatal("previous package lost", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, data) {
				t.Fatal("unexpected installer", err)
			}
		})
	}
}

func TestInstallerDownloadCleanup(t *testing.T) {
	for _, tc := range []string{"keep or timeout", "delete", "cancel", "newer file", "offline file"} {
		t.Run(tc, func(t *testing.T) {
			cache := isolateInstallerCache(t)
			dir := t.TempDir()
			fetch := msixTransport(func(*http.Request) (*http.Response, error) {
				return installerResponse(fakeMSIX(t, "arm64", msixPublisher), 0, `"v1"`), nil
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			path, err := downloadDesktopMSIX(ctx, fetch, "arm64", dir, func(int, string) {})
			if err != nil {
				t.Fatal(err)
			}
			cached := filepath.Join(cache, filepath.Base(path))
			if tc == "offline file" {
				path = filepath.Join(t.TempDir(), filepath.Base(path))
				if err := os.WriteFile(path, []byte("offline"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			err = cleanupInstaller(ctx, path, func(question string, wait time.Duration) bool {
				calls++
				if wait != 20*time.Second || !strings.Contains(question, "20 秒") || !strings.Contains(question, "保留") {
					t.Fatal(question, wait)
				}
				switch tc {
				case "keep or timeout":
					return false
				case "cancel":
					cancel()
				case "newer file":
					if err := os.Remove(cached); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(cached, []byte("newer"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				return true
			})
			if err != nil || calls != 1 {
				t.Fatal(err, calls)
			}
			for _, file := range []string{cached, cached + ".json"} {
				_, err := os.Stat(file)
				if (tc == "delete" && !os.IsNotExist(err)) || (tc != "delete" && err != nil) {
					t.Fatalf("cache %s: %v", file, err)
				}
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatal("staging or offline media removed", err)
			}
		})
	}
}
