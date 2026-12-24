//go:build !darwin && !windows

package main

import "errors"

func askDesktopRestart(string) (bool, error) { return false, nil }
func restartDesktop() error                  { return errors.New("仅支持 macOS 和 Windows") }
