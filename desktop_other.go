//go:build !windows

package main

import (
	"errors"
	"os"
	"path/filepath"
)

func installedHelperPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "AIBJ", "CodexConnect", "bin", "aibj-connect"), nil
}

func requireOfficialDesktop() error { return nil }

func runDesktopAction(string) error {
	return errors.New("此桌面入口仅适用于 Windows")
}
