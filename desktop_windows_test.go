package main

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestWindowsRejectUnsignedMSIX(t *testing.T) {
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]
	path := filepath.Join(t.TempDir(), "ChatGPT-"+arch+".msix")
	if err := os.WriteFile(path, fakeMSIX(t, arch, msixPublisher), 0600); err != nil {
		t.Fatal(err)
	}
	// A plausible manifest must fail signature verification. Cancel before
	// the shell handoff as a safeguard if Windows unexpectedly accepts it.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := verifyAndOpenMSIX(ctx, path, func(p string) error { return checkMSIXIdentity(p, runtime.GOARCH) }); err == nil || !strings.Contains(err.Error(), "数字签名校验失败") {
		t.Fatalf("unsigned MSIX: %v", err)
	}
}

func TestWindowsDesktopPackageRegistration(t *testing.T) {
	// Reading the registered app must work without elevation, including on a clean runner.
	if _, err := officialDesktopInstalled(); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsConnectRequiresDesktop(t *testing.T) {
	installed, err := officialDesktopInstalled()
	if err != nil {
		t.Fatal(err)
	}
	if installed {
		t.Skip("requires a Windows user without the desktop app")
	}
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", filepath.Join(dir, "codex"))
	t.Setenv("APPDATA", filepath.Join(dir, "appdata"))
	args := os.Args
	t.Cleanup(func() { os.Args = args })
	for _, action := range []string{"connect", "connect-wrapper"} {
		os.Args = []string{"aibj-connect", action, "-yes", "-auth", "invalid"}
		if err := run(); !errors.Is(err, errDesktopMissing) || !strings.Contains(err.Error(), desktopMSIXURL(runtime.GOARCH)) {
			t.Fatalf("%s: wanted direct MSIX installation guidance, got %v", action, err)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("connect created state before client check: %v, %v", entries, err)
	}
}

func TestWindowsDesktopHelperInstall(t *testing.T) {
	dir := t.TempDir()
	name := "aibj-connect-" + runtime.GOARCH + ".exe"
	source := filepath.Join(dir, "bin", name)
	dest := filepath.Join(dir, "local", "aibj-connect.exe")
	manifest := filepath.Join(dir, "SHA256SUMS")
	if err := os.Mkdir(filepath.Dir(source), 0700); err != nil {
		t.Fatal(err)
	}
	const data, zone = "synthetic native helper", "[ZoneTransfer]\r\nZoneId=3\r\n"
	write := func(p, content string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(p string) string {
		t.Helper()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	write(source, data)
	write(source+":Zone.Identifier", zone)
	line := digest([]byte(data)) + "  bin/" + name + "\r\n"
	write(manifest, line)
	if err := installWindowsHelper(source, dest); err != nil {
		t.Fatal(err)
	}
	if read(dest) != data || read(dest+":Zone.Identifier") != zone {
		t.Fatal("native copy must preserve executable bytes and the internet zone")
	}
	for _, bad := range []string{"", line + line, strings.Repeat("0", 64) + "  bin/" + name} {
		write(manifest, bad)
		if err := installWindowsHelper(source, dest); err == nil {
			t.Fatal("missing, ambiguous or mismatched helper digest accepted")
		}
		if read(dest) != data || read(dest+":Zone.Identifier") != zone {
			t.Fatal("previous installation changed after hash failure")
		}
	}
	if err := installWindowsHelper(filepath.Join(dir, "wrong.exe"), dest); err == nil {
		t.Fatal("helper outside its archive layout accepted")
	}
}

// Use two copies of this test binary so the restart also encounters a running
// executable with the same name outside the package. Never open a real client.
func TestWindowsDesktopRestart(t *testing.T) {
	if os.Getenv("AIBJ_RESTART_FIXTURE") == "1" {
		time.Sleep(30 * time.Second)
		return
	}
	dir := t.TempDir()
	const name = "aibj-restart-fixture.exe"
	manifest := `<Package><Applications><Application Id="Desktop" Executable="app\` + name + `"/></Applications></Package>`
	if err := os.WriteFile(filepath.Join(dir, "AppxManifest.xml"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	app, err := desktopFromManifest(dir, storeFamily)
	if err != nil || app.exe != filepath.Join(dir, "app", name) || app.appID != storeFamily+"!Desktop" {
		t.Fatalf("manifest: %+v %v", app, err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "cli", name)
	for _, path := range []string{app.exe, other} {
		if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0700); err != nil {
			t.Fatal(err)
		}
	}
	start := func(path string) {
		t.Helper()
		cmd := exec.Command(path, "-test.run=^TestWindowsDesktopRestart$")
		cmd.Env = append(os.Environ(), "AIBJ_RESTART_FIXTURE=1")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	}
	start(other)
	for _, running := range []bool{false, true} {
		if found, err := app.processes(false); err != nil || found != running {
			t.Fatalf("before restart: running=%t err=%v", found, err)
		}
		if err := app.restart(func() error {
			if found, err := app.processes(false); err != nil || found {
				t.Fatalf("old client still running: %t err=%v", found, err)
			}
			start(app.exe)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	app.exe = other
	if found, err := app.processes(false); err != nil || !found {
		t.Fatalf("unrelated process did not survive restart: %t err=%v", found, err)
	}
}

func TestWindowsDesktopRepairConsent(t *testing.T) {
	for _, tc := range []struct {
		status       routeStatus
		answer, args string
		blocked      bool
	}{
		{configured, "y", "", false},
		{ready, "", "connect", false},
		{manual, "", "", true},
		{repair, "n", "", true},
		{manual, "y", "connect -reconfigure", false},
		{repair, "Y", "connect -reconfigure", false},
		{conflict, "y", "", true},
		{"unknown", "y", "", true},
	} {
		args, err := desktopConnectArgs(tc.status, bufio.NewReader(strings.NewReader(tc.answer+"\r\n")))
		if (err != nil) != tc.blocked || strings.Join(args, " ") != tc.args {
			t.Fatalf("status=%s answer=%q args=%v err=%v", tc.status, tc.answer, args, err)
		}
	}
}
