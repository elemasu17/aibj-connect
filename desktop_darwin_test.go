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
	for _, mode := range []string{"installed", "offline", "online"} {
		t.Run(mode, func(t *testing.T) {
			installed := mode == "installed"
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
			code := `#!/bin/sh
case "$1" in
detect)
  if [ "${2:-}" = "-reconfigure" ] && [ "${AIBJ_TEST_ROUTE:-}" != conflict ]; then
    echo ready
  else
    echo "${AIBJ_TEST_ROUTE:-configured}"
  fi ;;
connect-wrapper)
  [ "$#" = 2 ] && [ "$2" = "-reconfigure" ] || exit 99
  touch "$HOME/confirmed" ;;
download-desktop)
  [ "$#" = 2 ] && [ -d "$2" ] || exit 98
  echo synthetic > "$2/Codex.dmg"
  echo "$2" > "$HOME/download-dir" ;;
cleanup-desktop)
  [ -f "$HOME/installed-marker" ] && [ -f "$HOME/detached" ] && [ -f "$2/Codex.dmg" ] || exit 98
  touch "$HOME/cleanup-prompt" ;;
*) exit 99 ;;
esac
`
			fixture("bin/aibj-connect-"+arch, code, 0700)
			fixture("SHA256SUMS", fmt.Sprintf("%x  bin/aibj-connect-%s\n", sha256.Sum256([]byte(code)), arch), 0600)
			fixture("offline.dmg", "synthetic", 0600)
			fixture("mock.bash", `
function /usr/bin/codesign() { [[ -f "${!#}/.aibj-fixture" ]]; }
function /usr/sbin/spctl() { return 0; }
function /usr/bin/hdiutil() {
  if [[ "$1" == attach ]]; then
    [[ -f "$6" && "$(cat "$6")" == synthetic ]] || return 99
    mkdir -p "$5/Codex.app/Contents/MacOS"
    touch "$5/Codex.app/Contents/MacOS/Codex"
    touch "$5/Codex.app/.aibj-fixture"
    touch "$AIBJ_TEST_APP_ROOT/installed-marker"
  elif [[ "$1" == detach ]]; then touch "$HOME/detached"; else return 98; fi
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
			cmd.Env = append(os.Environ(), "AIBJ_TEST_APP_ROOT="+d, "HOME="+d, "TMPDIR="+d, "BASH_ENV="+filepath.Join(d, "mock.bash"))
			if mode != "online" {
				cmd.Env = append(cmd.Env, "AIBJ_CODEX_OFFLINE_DMG="+filepath.Join(d, "offline.dmg"))
			}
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
			if _, err := os.Stat(filepath.Join(d, "cleanup-prompt")); (err == nil) != (mode == "online") {
				t.Fatal("unexpected cleanup prompt", err)
			}
			downloadDir, e := os.ReadFile(filepath.Join(d, "download-dir"))
			if mode == "online" {
				if e != nil || len(downloadDir) == 0 {
					t.Fatal("missing download", e)
				}
				if _, e := os.Stat(strings.TrimSpace(string(downloadDir))); !os.IsNotExist(e) {
					t.Fatal("staging directory left behind", e)
				}
			} else if !os.IsNotExist(e) {
				t.Fatal("unexpected download", e)
			}
			if _, e = os.Stat(filepath.Join(d, "Library", "Application Support")); !os.IsNotExist(e) {
				t.Fatal("changed the helper for an already configured user")
			}
			if installed {
				entry := func(status, option string) error {
					attempt := exec.Command("/bin/bash", filepath.Join(d, "install.command"), "connect", option)
					attempt.Env = append(cmd.Env, "AIBJ_TEST_ROUTE="+status)
					return attempt.Run()
				}
				for _, status := range []string{"manual", "repair", "conflict"} {
					if entry(status, "-yes") == nil {
						t.Fatal("unconfirmed setup accepted", status)
					}
				}
				if entry("conflict", "-reconfigure") == nil {
					t.Fatal("conflict ignored")
				}
				if _, e := os.Stat(filepath.Join(d, "Library", "Application Support")); !os.IsNotExist(e) {
					t.Fatal("copied helper before consent")
				}
				if err := entry("manual", "-reconfigure"); err != nil {
					t.Fatal("explicit repair failed", err)
				}
				if _, e := os.Stat(filepath.Join(d, "confirmed")); e != nil {
					t.Fatal("installed helper did not receive repair option", e)
				}
			}
		})
	}
}

func TestInstalledHelperIdentity(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path, err := installedHelperPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if helperIssue(path) == "" {
		t.Fatal("missing helper accepted")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	if helperIssue(path) == "" {
		t.Fatal("non-executable helper accepted")
	}
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	if issue := helperIssue(path); issue != "" {
		t.Fatal(issue)
	}
	b[0] ^= 1
	if err := os.WriteFile(path, b, 0700); err != nil {
		t.Fatal(err)
	}
	if helperIssue(path) == "" {
		t.Fatal("different executable accepted")
	}
}
