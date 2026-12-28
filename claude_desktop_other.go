//go:build !darwin && !windows

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

func claudeDesktopDataDir() (string, error) {
	dir, err := os.UserConfigDir()
	return filepath.Join(dir, "Claude-3p"), err
}

func claudeDesktopInstalled() (bool, error) { return false, nil }

func installClaudeDesktop(context.Context, string, desktopProgress, string, bool) error {
	return errors.New("Claude 桌面版安装仅支持 macOS 和 Windows")
}

func restartClaudeDesktop() error { return errors.New("Claude 桌面版仅支持 macOS 和 Windows") }

func checkClaudeInstaller(string) error { return nil }

func probeClaudeComponents(ctx context.Context) bool { return httpComponentProbe(ctx, nil) }
func claudeResources() (string, error)               { return "", errors.New("此系统不支持 Claude 桌面版") }
func offlinePreflight(string, claudeDesktopRelease) error {
	return errors.New("此系统不支持 Claude 离线版")
}
