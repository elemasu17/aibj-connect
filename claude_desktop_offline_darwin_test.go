package main

import (
	"errors"
	"os"
	"path/filepath"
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
