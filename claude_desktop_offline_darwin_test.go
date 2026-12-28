package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestClaudeMacReplacement(t *testing.T) {
	for _, tc := range []string{"success", "verify failure", "swap failure", "rollback failure"} {
		t.Run(tc, func(t *testing.T) {
			dir := t.TempDir()
			old, next := filepath.Join(dir, "Claude.app"), filepath.Join(dir, "next.app")
			for path, label := range map[string]string{old: "old", next: "new"} {
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(path, "label"), []byte(label), 0600); err != nil {
					t.Fatal(err)
				}
			}
			label := func(path string) string {
				data, err := os.ReadFile(filepath.Join(path, "label"))
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			swaps := 0
			keep, err := swapClaudeBundle(next, old, func(path string) error {
				if label(path) != "new" {
					t.Fatal("wrong bundle")
				}
				if tc != "success" {
					return errors.New("invalid")
				}
				return nil
			}, func(a, b string) error {
				swaps++
				if tc == "swap failure" || tc == "rollback failure" && swaps == 2 {
					return errors.New("no permission")
				}
				return unix.RenamexNp(a, b, unix.RENAME_SWAP)
			})
			if keep != (tc == "rollback failure") || (err == nil) != (tc == "success") {
				t.Fatal(keep, err)
			}
			if keep || err == nil {
				if label(next) != "old" || label(old) != "new" {
					t.Fatal("backup missing")
				}
			} else if label(old) != "old" {
				t.Fatal("failed to restore")
			}
		})
	}
}

// Run the exact AppleScript quoting, shell transaction and atomic exchange in
// a sandbox directory without asking for authorization or touching Applications.
func TestClaudeMacAuthorizedReplacement(t *testing.T) {
	if err := authorizeClaudeReplacement(context.Background(), "/tmp/Claude.app", "/tmp/other.app", "1.2.3", nil); err == nil {
		t.Fatal("invalid destination")
	}
	if out, err := exec.Command("/usr/bin/osacompile", "-o", filepath.Join(t.TempDir(), "test.scpt"), "-e", authorizeClaude).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	for _, tc := range []string{"success", "invalid copy", "changed version", "bad destination", "verify failure"} {
		t.Run(tc, func(t *testing.T) {
			root := t.TempDir()
			dest := filepath.Join(root, "Claude.app")
			src := filepath.Join(root, "test ' $(exit 1)", "Claude.app")
			for path, version := range map[string]string{src: "20.1.2", dest: "20.1.1"} {
				if err := os.MkdirAll(filepath.Join(path, "Contents", "Resources", "preseed", "claude-code"), 0755); err != nil {
					t.Fatal(err)
				}
				plist := `<plist version="1.0"><dict><key>CFBundleShortVersionString</key><string>` + version + `</string></dict></plist>`
				if err := os.WriteFile(filepath.Join(path, "Contents", "Info.plist"), []byte(plist), 0644); err != nil {
					t.Fatal(err)
				}
			}
			if tc == "bad destination" {
				if err := os.Rename(dest, dest+".old"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(dest+".old", dest); err != nil {
					t.Fatal(err)
				}
			}
			// Keep the transaction logic, mock only the signing authority and ownership.
			check := "true"
			switch tc {
			case "verify failure":
				check = `{ [ "$1" != "$dest" ] || [ "$2" != "$version" ]; }`
			case "invalid copy":
				check = `[ "$1" = "$dest" ] || [ "$1" = "$src" ]`
			}
			shell := strings.NewReplacer(systemClaude, dest, "/private/var/root/", root+"/",
				"/usr/sbin/chown -Rh root:wheel", ":",
				"/usr/bin/codesign --verify --deep --strict '"+claudeAppRequirement+"' \"$1\"", check).Replace(authorizedClaudeInstall)
			script := strings.ReplaceAll(authorizeClaude, " with administrator privileges", "")
			script = strings.ReplaceAll(script, "HOME=/var/root", "HOME="+root)
			if strings.Contains(script, "administrator privileges") || strings.Contains(shell, systemClaude) || strings.Contains(shell, "/private/var/root") || strings.Contains(shell, "/usr/sbin/chown") {
				t.Fatal("unsafe fixture")
			}
			current := "20.1.1"
			if tc == "changed version" {
				current = "20.1.0"
			}
			out, err := exec.Command("/usr/bin/osascript", "-e", script, shell, "test", src, current, "20.1.2").CombinedOutput()
			if (err == nil) != (tc == "success") {
				t.Fatal(err, string(out))
			}
			want := "20.1.1"
			if tc == "success" {
				want = "20.1.2"
			}
			if v, e := macClaudeVersion(dest); e != nil || v != want {
				t.Fatal(v, e, string(out))
			}
			if tc == "verify failure" && !strings.Contains(string(out), "已恢复旧版") {
				t.Fatal(string(out))
			}
		})
	}
}
