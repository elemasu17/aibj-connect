//go:build !darwin && !windows

package main

import (
	"errors"
	"time"
)

func askDesktopRestart(string) (bool, error)         { return false, nil }
func restartDesktop() error                          { return errors.New("仅支持 macOS 和 Windows") }
func askInstallerCleanup(string, time.Duration) bool { return false }
