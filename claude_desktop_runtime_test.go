package main

import (
	"bufio"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClaudeOfflinePlatformsAndVersions(t *testing.T) {
	for _, tc := range [][3]string{{"darwin", "amd64", "darwin/x64/offline"}, {"darwin", "arm64", "darwin/arm64/offline"}, {"windows", "amd64", "win32/x64/offline"}, {"windows", "arm64", "win32/arm64/offline"}, {"linux", "amd64", ""}, {"darwin", "386", ""}} {
		if got, err := claudeOfflinePlatform(tc[0], tc[1]); got != tc[2] || (err != nil) != (tc[2] == "") {
			t.Fatal(tc, got, err)
		}
	}
	v, err := registeredClaudeVersion("Claude_20.3155.9.0_x64__pzs8sxrjxfjjc")
	if err != nil || v != "20.3155.9.0" {
		t.Fatal(v, err)
	}
	if _, err := registeredClaudeVersion("Claude_20.1.x.0_arm64__pzs8sxrjxfjjc"); err == nil {
		t.Fatal("invalid version")
	}
	for _, tc := range []struct {
		system, current, target string
		allowed                 bool
	}{
		{"windows", v, "20.3155.10", true}, {"windows", v, "20.3155.9", false}, {"windows", v, "20.3155.8", false},
		{"windows", "", "20.3155.9", true}, {"darwin", "20.3155.9", "20.3155.9", true}, {"darwin", "20.3155.10", "20.3155.9", false},
		{"windows", "invalid", "20.3155.8", false},
	} {
		if (offlineUpgradeAllowed(tc.system, tc.current, tc.target) == nil) != tc.allowed {
			t.Fatal(tc)
		}
	}
	if cmp, err := compareDesktopVersions("20.3.2.0", "20.3.2"); err != nil || cmp != 0 {
		t.Fatal(cmp, err)
	}
	if cmp, err := compareDesktopVersions("20.3.2.1", "20.3.2"); err != nil || cmp != 1 {
		t.Fatal(cmp, err)
	}
}

func TestClaudeRuntimeMarkers(t *testing.T) {
	win, mac, guest := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	manifest := `{"version":"2.1.358","manifest":{"version":"2.1.358","platforms":{"win32-x64":{"checksum":"` + win + `"},"darwin-arm64":{"bundle":{"checksum":"` + mac + `"}},"linux-arm64":{"checksum":"` + guest + `"}}}}`
	resources, data := t.TempDir(), t.TempDir()
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	archive := filepath.Join(resources, "app.asar")
	write(archive, strings.Repeat("x", (1<<20)+(64<<10)-4)+manifest)
	for _, tc := range [][3]string{{"windows", "amd64", win}, {"darwin", "arm64", mac}} {
		check := func(want bool) {
			t.Helper()
			if runtimeReady(resources, data, tc[0], tc[1]) != want {
				t.Fatalf("unexpected %s readiness, expected %t", tc[0], want)
			}
		}
		cli := filepath.Join(data, "claude-code", "2.1.358", tc[2][:12])
		vm := filepath.Join(data, "vm_bundles", "claudevm.bundle")
		if tc[0] == "windows" {
			write(filepath.Join(cli, "claude.exe"), "cli")
		} else {
			write(filepath.Join(cli, "claude.app", "Contents", "MacOS", "claude"), "cli")
			write(filepath.Join(vm, "rootfs.img"), "vm")
			write(filepath.Join(data, "claude-code-vm", "2.1.358", "claude"), "guest")
		}
		check(false)
		write(filepath.Join(cli, ".verified"), tc[2])
		check(false)
		if tc[0] == "windows" {
			write(filepath.Join(vm, "rootfs.vhdx"), "")
			check(false)
			write(filepath.Join(vm, "rootfs.vhdx"), "vm")
		} else {
			write(filepath.Join(data, "claude-code-vm", "2.1.358", ".verified"), guest)
		}
		check(true)
		write(archive, strings.ReplaceAll(manifest, "2.1.358", "2.1.359"))
		check(false)
		write(archive, manifest)
		write(filepath.Join(cli, ".verified"), strings.Repeat("f", 64))
		check(false)
	}
	write(filepath.Join(resources, "preseed", "claude-code", "bundle"), "cli")
	if !runtimeReady(resources, t.TempDir(), "windows", "amd64") {
		t.Fatal("preseed ignored")
	}
}

func TestClaudeComponentNetwork(t *testing.T) {
	for _, tc := range []struct {
		body string
		code int
		ok   bool
	}{{"2.1.358\n", 200, true}, {"<html>blocked</html>", 200, false}, {"2.1.358", 403, false}, {"", 200, false}, {"2.1.358", 302, false}} {
		probe := msixTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != componentURL || r.Method != "GET" {
				t.Fatal(r.URL)
			}
			return &http.Response{StatusCode: tc.code, Body: ioNop(tc.body)}, nil
		})
		if httpComponentProbe(context.Background(), probe) != tc.ok {
			t.Fatal(tc)
		}
	}
	for _, success := range []int{1, 2, 3} {
		n := 0
		blocked := componentsBlocked(context.Background(), func(ctx context.Context) bool {
			if _, ok := ctx.Deadline(); !ok {
				t.Fatal("no deadline")
			}
			n++
			return n == success
		})
		if n != min(2, success) || blocked != (success == 3) {
			t.Fatal(n, success)
		}
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if componentsBlocked(canceled, func(context.Context) bool { return false }) {
		t.Fatal("cancellation is not a failed network")
	}
}

func TestClaudeOfflineFlow(t *testing.T) {
	for _, tc := range []struct {
		name, answers, want     string
		installed, blocked, yes bool
	}{
		{"fresh", "y\ny\n", "probe,install:offline,restart", false, true, false},
		{"healthy", "y\n", "probe,install:mirror,ask,restart", false, false, false},
		{"configured", "y\ny\n", "probe,install:offline,restart", true, true, false},
		{"decline", "y\nn\n", "probe,ask,restart", true, true, false},
		{"explicit update", "y\n", "install:offline,restart", true, false, false},
		{"no implicit consent", "", "", true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			env := testDesktopEnv(t, tc.installed, &calls)
			v := &memoryVault{p: pairing{Key: "synthetic", Source: "key"}}
			if err := applyClaudeDesktop(env.library, env.journal, claudeDesktopJournal{}, false, "/helper", env.account); err != nil {
				t.Fatal(err)
			}
			env.needsOffline = func(ctx context.Context, data string, installed bool) bool {
				if installed != tc.installed || data != filepath.Dir(env.library) {
					t.Fatal(data, installed)
				}
				calls = append(calls, "probe")
				return tc.blocked
			}
			env.askRestart = func(string) (bool, error) { calls = append(calls, "ask"); return true, nil }
			source := claudeFromMirror
			if tc.name == "explicit update" {
				source = claudeOffline
			}
			err := setupClaudeDesktop(context.Background(), "claude-desktop-connect", env, "/helper", source, true, setupOptions{interactive: true, yes: tc.yes}, bufio.NewReader(strings.NewReader(tc.answers)), relay{}, v)
			if err != nil || strings.Join(calls, ",") != tc.want {
				t.Fatal(err, calls)
			}
		})
	}
	var calls []string
	env := testDesktopEnv(t, false, &calls)
	env.needsOffline = func(context.Context, string, bool) bool { return true }
	fail := errors.New("installer failed")
	env.install = func(_ context.Context, s claudeSource, _ desktopProgress) error {
		if s != claudeOffline {
			t.Fatal(s)
		}
		return fail
	}
	err := setupClaudeDesktop(context.Background(), "claude-desktop-connect", env, "/helper", claudeFromMirror, false, setupOptions{interactive: true}, bufio.NewReader(strings.NewReader("y\ny\n")), relay{}, &memoryVault{})
	if !errors.Is(err, fail) || len(calls) != 0 {
		t.Fatal(err, calls)
	}
}
