package main

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClaudeOfflineWindowsPlan(t *testing.T) {
	for _, tc := range []struct {
		current              string
		build                uint32
		workstation, offline bool
		action               windowsOfflineAction
		fail                 bool
	}{
		{"", 19045, true, false, upgradeClaude, false},
		{"20.1.1.0", 19045, true, false, upgradeClaude, false},
		{"20.1.2.0", 21999, true, false, keepClaude, true},
		{"20.1.2.0", 22000, true, false, reinstallClaude, false},
		{"20.1.2.0", 26100, false, false, keepClaude, true},
		{"20.1.2.0", 26100, true, true, keepClaude, false},
		{"20.1.2.0", 19045, true, true, keepClaude, false},
		{"20.1.2.1", 26100, true, false, keepClaude, true},
		{"bad", 26100, true, false, keepClaude, true},
	} {
		var productType byte = 3
		if tc.workstation {
			productType = 1
		}
		got, err := planWindowsOffline(tc.current, "20.1.2", allowClaudeReinstall(tc.build, productType), tc.offline)
		if got != tc.action || (err != nil) != tc.fail {
			t.Fatal(tc, got, err)
		}
	}
}

func TestClaudeOfflineReinstall(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"success", "remove install"}, {"cancel", ""}, {"backup conflict", ""},
		{"remove", "remove rollback"}, {"install", "remove install rollback"},
		{"rollback", "remove install rollback"}, {"interrupted", "remove install"},
		{"cancel after removal", "remove install"}, {"profile conflict", "remove install"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := filepath.Join(t.TempDir(), "Claude-3p")
			backup := data + claudeBackupSuffix
			if err := os.Mkdir(data, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(data, "history"), []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			check := func(dir string) {
				t.Helper()
				if b, err := os.ReadFile(filepath.Join(dir, "history")); err != nil || string(b) != "original" {
					t.Fatal(dir, err)
				}
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch tc.name {
			case "cancel":
				cancel()
			case "backup conflict":
				if err := os.Mkdir(backup, 0700); err != nil {
					t.Fatal(err)
				}
			case "interrupted":
				if err := os.Rename(data, backup); err != nil {
					t.Fatal(err)
				}
				if err := restoreClaudeProfile(data); err != nil {
					t.Fatal(err)
				}
				check(data)
			}
			var calls []string
			action := func(name string) func() error {
				return func() error {
					check(backup)
					calls = append(calls, name)
					if name == tc.name || name == "install" && tc.name == "rollback" {
						return errors.New(name)
					}
					if tc.name == "cancel after removal" && name == "remove" {
						cancel()
					}
					if tc.name == "profile conflict" && name == "install" {
						if err := os.Mkdir(data, 0700); err != nil {
							t.Fatal(err)
						}
					}
					return nil
				}
			}
			err := replaceClaudeMSIX(ctx, data, claudeReinstallOps{action("remove"), action("install"), action("rollback")})
			success := tc.name == "success" || tc.name == "interrupted" || tc.name == "cancel after removal"
			if (err == nil) != success || strings.Join(calls, " ") != tc.want {
				t.Fatal(calls, err)
			}
			if tc.name == "rollback" && !strings.Contains(err.Error(), "rollback") {
				t.Fatal(err)
			}
			if tc.name == "profile conflict" {
				check(backup)
				if !strings.Contains(err.Error(), backup) {
					t.Fatal(err)
				}
			} else {
				check(data)
			}
		})
	}
}

func TestClaudeOfflineMSIXRelease(t *testing.T) {
	for _, offline := range []bool{true, false} {
		path := filepath.Join(t.TempDir(), "Claude.msix")
		out, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		z := zip.NewWriter(out)
		manifest, err := z.Create("AppxManifest.xml")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := manifest.Write([]byte(`<Package><Identity Name="Claude" Version="20.1.2.0" Publisher="test" ProcessorArchitecture="arm64"/></Package>`)); err != nil {
			t.Fatal(err)
		}
		if offline {
			f, err := z.Create("app/resources/preseed/claude-code/win32-arm64/claude.exe")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.Write([]byte("runtime")); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if err := out.Close(); err != nil {
			t.Fatal(err)
		}
		if err := checkMSIXRelease(path, "arm64", "Claude", "test", "20.1.2", offline); err != nil {
			t.Fatal(err)
		}
		for _, err := range []error{
			checkMSIXRelease(path, "arm64", "Claude", "test", "20.1.2", !offline),
			checkMSIXRelease(path, "arm64", "Claude", "test", "20.1.3", offline),
			checkMSIXRelease(path, "amd64", "Claude", "test", "20.1.2", offline),
			checkMSIXRelease(path, "arm64", "Claude", "foreign", "20.1.2", offline),
		} {
			if err == nil {
				t.Fatal("accepted mismatched package")
			}
		}
	}
}
