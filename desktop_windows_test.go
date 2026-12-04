package main

import (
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
