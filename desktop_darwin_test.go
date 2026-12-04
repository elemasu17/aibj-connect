package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the shipped wrapper. Fake disk-image and signing commands isolate the test from installed apps.
func TestConfiguredGatewayEnsuresDesktop(t *testing.T) {
	for _, installed := range []bool{true, false} {
		t.Run(fmt.Sprintf("installed=%t", installed), func(t *testing.T) {
			d := t.TempDir()
			fixture := func(name, body string, mode os.FileMode) {
				t.Helper()
				path := filepath.Join(d, name)
				if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
					t.Fatal(e)
				}
				if e := os.WriteFile(path, []byte(body), mode); e != nil {
					t.Fatal(e)
				}
			}
			script, e := os.ReadFile("install-macos.command")
			if e != nil {
				t.Fatal(e)
			}
			fixture("install.command", string(script), 0700)
			cpu, e := exec.Command("uname", "-m").Output()
			if e != nil {
				t.Fatal(e)
			}
			arch := "amd64"
			if strings.TrimSpace(string(cpu)) == "arm64" {
				arch = "arm64"
			}
			code := "#!/bin/sh\n[ \"$1\" = detect ] || exit 99\nprintf 'configured\\n'\n"
			fixture("bin/aibj-connect-"+arch, code, 0700)
			fixture("SHA256SUMS", fmt.Sprintf("%x  bin/aibj-connect-%s\n", sha256.Sum256([]byte(code)), arch), 0600)
			fixture("offline.dmg", "synthetic", 0600)
			fixture("mock.bash", `
function /usr/bin/codesign() { [[ -f "${!#}/.aibj-fixture" ]]; }
function /usr/sbin/spctl() { return 0; }
function /usr/bin/hdiutil() {
  if [[ "$1" == attach ]]; then
    mkdir -p "$5/Codex.app/Contents/MacOS"
    touch "$5/Codex.app/Contents/MacOS/Codex"
    touch "$5/Codex.app/.aibj-fixture"
    touch "$AIBJ_TEST_APP_ROOT/installed-marker"
  elif [[ "$1" != detach ]]; then return 98; fi
}
function /usr/libexec/PlistBuddy() { printf 'Codex\n'; }
function /usr/bin/lipo() { return 0; }
function /usr/bin/osascript() { return 97; }
function /usr/bin/open() { return 96; }
function /usr/bin/curl() { return 95; }
`, 0600)
			if installed {
				fixture("Applications/Codex.app/Contents/MacOS/Codex", "fixture", 0700)
				fixture("Applications/Codex.app/.aibj-fixture", "", 0600)
			}
			cmd := exec.Command("/bin/bash", filepath.Join(d, "install.command"))
			cmd.Env = append(os.Environ(), "AIBJ_TEST_APP_ROOT="+d, "HOME="+d, "TMPDIR="+d, "AIBJ_CODEX_OFFLINE_DMG="+filepath.Join(d, "offline.dmg"), "BASH_ENV="+filepath.Join(d, "mock.bash"))
			output, e := cmd.CombinedOutput()
			if e != nil {
				t.Fatalf("wrapper %v: %s", e, output)
			}
			if _, e = os.Stat(filepath.Join(d, "Applications", "Codex.app")); e != nil {
				t.Fatal("missing desktop", e)
			}
			_, e = os.Stat(filepath.Join(d, "installed-marker"))
			if (e == nil) == installed {
				t.Fatal("unexpected installation path")
			}
			if _, e = os.Stat(filepath.Join(d, "Library")); !os.IsNotExist(e) {
				t.Fatal("changed the helper for an already configured user")
			}
		})
	}
}
