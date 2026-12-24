package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func isolateInstallerCache(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	t.Setenv("HOME", base)
	t.Setenv("LOCALAPPDATA", base)
	t.Setenv("XDG_CACHE_HOME", base)
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(cache, "AIBJ", "CodexConnect", "downloads")
}

func installerResponse(data []byte, offset int, etag string) *http.Response {
	res := &http.Response{
		StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(data[offset:])),
		Header: make(http.Header), ContentLength: int64(len(data) - offset),
	}
	res.Header.Set("ETag", etag)
	if offset > 0 {
		res.StatusCode = http.StatusPartialContent
		res.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, len(data)-1, len(data)))
	}
	return res
}

func checkInstallerRequest(t *testing.T, req *http.Request, offset int) {
	t.Helper()
	r, tag := "", ""
	if offset > 0 {
		r, tag = fmt.Sprintf("bytes=%d-", offset), `"v1"`
	}
	if req.Header.Get("Range") != r || req.Header.Get("If-Range") != tag || req.Header.Get("Accept-Encoding") != "identity" {
		t.Fatalf("unexpected headers at offset %d: %v", offset, req.Header)
	}
}

func TestInstallerDownloadResume(t *testing.T) {
	for _, tc := range []string{"resume", "new version", "range ignored", "416", "wrong offset", "wrong total", "wrong length", "changed tag", "corrupt metadata", "wrong publisher"} {
		t.Run(tc, func(t *testing.T) {
			cache := isolateInstallerCache(t)
			data := fakeMSIX(t, "x64", msixPublisher)
			if tc == "wrong publisher" {
				data = fakeMSIX(t, "x64", "CN=Another")
			}
			at := len(data) / 3
			// Simulate cancellation with a final short read, well below a 128 KiB block.
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			dir := t.TempDir()
			partial := msixTransport(func(req *http.Request) (*http.Response, error) {
				checkInstallerRequest(t, req, 0)
				res := installerResponse(data, 0, `"v1"`)
				res.Body = io.NopCloser(bytes.NewReader(data[:at]))
				return res, nil
			})
			path, err := downloadDesktopMSIX(ctx, partial, "amd64", dir, func(n int, _ string) {
				if n > 0 {
					cancel()
				}
			})
			if !errors.Is(err, context.Canceled) || path != "" {
				t.Fatalf("cancel: %q %v", path, err)
			}
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			part := filepath.Join(cache, "ChatGPT-x64.msix.part")
			if got, err := os.ReadFile(part); err != nil || !bytes.Equal(got, data[:at]) {
				t.Fatalf("saved prefix: %d bytes, %v", len(got), err)
			}
			if tc == "corrupt metadata" {
				if err := os.WriteFile(part+".json", []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			want := data
			calls := 0
			next := msixTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if calls > 2 {
					t.Fatal("unbounded retries")
				}
				if calls == 2 || tc == "corrupt metadata" {
					checkInstallerRequest(t, req, 0)
					return installerResponse(data, 0, `"v1"`), nil
				}
				checkInstallerRequest(t, req, at)
				res := installerResponse(data, at, `"v1"`)
				switch tc {
				case "new version":
					want = append(fakeMSIX(t, "x64", msixPublisher), 0)
					return installerResponse(want, 0, `"v2"`), nil
				case "range ignored":
					return installerResponse(data, 0, `"v1"`), nil
				case "416":
					res.StatusCode = http.StatusRequestedRangeNotSatisfiable
				case "wrong offset":
					res.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", at+1, len(data)-1, len(data)))
				case "wrong total":
					res.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", at, len(data)-1, len(data)+1))
				case "wrong length":
					res.ContentLength++
				case "changed tag":
					res.Header.Set("ETag", `"v2"`)
				}
				return res, nil
			})
			first := -1
			path, err = downloadDesktopMSIX(context.Background(), next, "amd64", t.TempDir(), func(n int, s string) {
				if first == -1 {
					first = n
					if tc == "resume" && (n != at*100/len(data) || !strings.Contains(s, "续传")) {
						t.Fatalf("first progress %d %q", n, s)
					}
				}
			})
			switch tc {
			case "416", "wrong offset", "wrong total", "wrong length", "changed tag":
				if calls != 2 {
					t.Fatal("did not restart from zero")
				}
			default:
				if calls != 1 {
					t.Fatal("unnecessary restart")
				}
			}
			for _, name := range []string{part, part + ".json"} {
				if _, e := os.Stat(name); !os.IsNotExist(e) {
					t.Fatalf("left %s: %v", name, e)
				}
			}
			if tc == "wrong publisher" {
				if path != "" || err == nil {
					t.Fatal("invalid resumed installer accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
				t.Fatalf("wrong completed file: %d bytes, %v", len(got), err)
			}
		})
	}
}

func TestInstallerDownloadAutoRetry(t *testing.T) {
	isolateInstallerCache(t)
	link := desktopDownloadBase + "Codex.dmg"
	data := bytes.Repeat([]byte("fixture"), 50000)
	at := 128*1024 + 57
	calls := 0
	fetch := msixTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.String() != link {
			t.Fatal(req.URL)
		}
		if calls == 1 {
			checkInstallerRequest(t, req, 0)
			res := installerResponse(data, 0, `"v1"`)
			res.Body = io.NopCloser(bytes.NewReader(data[:at]))
			return res, nil
		}
		checkInstallerRequest(t, req, at)
		return installerResponse(data, at, `"v1"`), nil
	})
	last := -1
	path, err := downloadInstaller(context.Background(), fetch, link, t.TempDir(), func(n int, text string) {
		if n < last {
			t.Fatalf("progress went backwards: %d -> %d", last, n)
		}
		last = n
	}, nil)
	if err != nil || calls != 2 || last != 100 {
		t.Fatalf("calls %d last %d err %v", calls, last, err)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
		t.Fatal("wrong DMG content", err)
	}
}

func TestInstallerDownloadWeakETag(t *testing.T) {
	cache := isolateInstallerCache(t)
	data := fakeMSIX(t, "arm64", msixPublisher)
	fetch := msixTransport(func(req *http.Request) (*http.Response, error) {
		checkInstallerRequest(t, req, 0)
		res := installerResponse(data, 0, `W/"v1"`)
		res.Body = io.NopCloser(bytes.NewReader(data[:12]))
		return res, nil
	})
	if _, err := downloadDesktopMSIX(context.Background(), fetch, "arm64", t.TempDir(), func(int, string) {}); !errors.Is(err, errDownloadInterrupted) {
		t.Fatal("truncated package did not fail", err)
	}
	if files, err := filepath.Glob(filepath.Join(cache, "*.part*")); err != nil || len(files) != 0 {
		t.Fatal("unusable partials", files, err)
	}
}

func TestInstallerDownloadExclusive(t *testing.T) {
	isolateInstallerCache(t)
	data := fakeMSIX(t, "x64", msixPublisher)
	ctx := context.Background()
	ignore := func(int, string) {}
	fetch := msixTransport(func(req *http.Request) (*http.Response, error) {
		second := msixTransport(func(*http.Request) (*http.Response, error) {
			t.Fatal("concurrent request")
			return nil, nil
		})
		if _, err := downloadDesktopMSIX(ctx, second, "amd64", t.TempDir(), ignore); err == nil {
			t.Fatal("missing lock")
		}
		return installerResponse(data, 0, `"v1"`), nil
	})
	if _, err := downloadDesktopMSIX(ctx, fetch, "amd64", t.TempDir(), ignore); err != nil {
		t.Fatal(err)
	}
}
