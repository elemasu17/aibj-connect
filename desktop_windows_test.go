package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWindowsDesktopPackageRegistration(t *testing.T) {
	// Both a Store install and a clean Windows runner must be readable without elevation.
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
		t.Skip("requires a Windows user without the Store app")
	}
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", filepath.Join(dir, "codex"))
	t.Setenv("APPDATA", filepath.Join(dir, "appdata"))
	args := os.Args
	t.Cleanup(func() { os.Args = args })
	for _, action := range []string{"connect", "connect-wrapper"} {
		os.Args = []string{"aibj-connect", action, "-yes", "-auth", "invalid"}
		if err := run(); !errors.Is(err, errDesktopMissing) {
			t.Fatalf("%s: wanted Store installation guidance, got %v", action, err)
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
