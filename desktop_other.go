//go:build !windows

package main

import "errors"

func requireOfficialDesktop() error { return nil }

func runDesktopAction(string) error {
	return errors.New("此桌面入口仅适用于 Windows")
}
