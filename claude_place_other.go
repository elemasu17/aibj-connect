//go:build !darwin && !windows

package main

import "errors"

func placeClaude(string, string, string) error {
	return errors.New("Claude Code 安装仅支持 macOS 和 Windows")
}

func ensureClaudePath(string) {}
