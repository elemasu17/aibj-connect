//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// The launcher asks the verified native helper whether aibj.me has a newer
// signed release. The helper checks the signature, downloads, verifies and
// swaps the files; the launcher only asks the user and restarts itself.
const wmUpdate = 0x8002

type updateResult struct {
	version, notes, path string
	applied              bool
	err                  error
}

var (
	updating    bool
	updateQueue = make(chan updateResult, 1)
)

func hiddenHelper(path string, args ...string) *exec.Cmd {
	cmd := exec.Command(path, args...)
	cmd.Dir = moduleDir
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	return cmd
}

func postUpdate(hwnd uintptr, r updateResult) {
	updateQueue <- r
	user32.NewProc("PostMessageW").Call(hwnd, wmUpdate, 0, 0)
}

func checkForUpdate(hwnd uintptr, launcher string) {
	go func() {
		var out []byte
		err := run("update-check", func(path, action string) error {
			var e error
			out, e = hiddenHelper(path, action, launcher).Output()
			return e
		})
		var info struct{ Version, Notes string }
		if err != nil || json.Unmarshal(bytes.TrimSpace(out), &info) != nil || info.Version == "" {
			return // No update, offline or an older server: stay quiet.
		}
		postUpdate(hwnd, updateResult{version: info.Version, notes: info.Notes})
	}()
}

func applyUpdate(hwnd uintptr, launcher string) {
	go func() {
		var cmd *exec.Cmd
		var out, details bytes.Buffer
		// Start inside run, while the helper's hash is pinned, then release the
		// file so the helper can move its own EXE aside.
		err := run("update-apply", func(path, action string) error {
			cmd = hiddenHelper(path, action, launcher)
			cmd.Stdout, cmd.Stderr = &out, &details
			return cmd.Start()
		})
		if err == nil {
			err = cmd.Wait()
		}
		if err != nil {
			lines := strings.Split(strings.TrimSpace(details.String()), "\n")
			if text := strings.TrimSpace(lines[len(lines)-1]); text != "" {
				err = errors.New(text)
			}
		}
		postUpdate(hwnd, updateResult{applied: true, path: strings.TrimSpace(out.String()), err: err})
	}()
}

func handleUpdate(hwnd uintptr, r updateResult, launcher string) {
	if !r.applied {
		if setupCancel != nil || updating {
			return
		}
		text := "发现新版本 " + r.version + "。"
		if r.notes != "" {
			text += "\n\n" + r.notes
		}
		text += "\n\n现在更新吗？更新约需一分钟，完成后助手会自动重新打开。原有配置和登录不受影响。"
		const yesNo, info, idYes = 0x4, 0x40, 6
		answer, _, _ := user32.NewProc("MessageBoxW").Call(hwnd, ptr(wide(text)), ptr(wide("AIBJ Connect 更新")), yesNo|info)
		if answer != idYes {
			setText(status, "已跳过更新，下次打开助手时会再提示。")
			return
		}
		updating = true
		setText(status, "正在更新到 "+r.version+"，请稍候…")
		applyUpdate(hwnd, launcher)
		return
	}
	updating = false
	if r.err != nil || r.path == "" {
		setText(status, "更新未完成，仍在使用当前版本。")
		text := "更新未完成，仍在使用当前版本。"
		if r.err != nil {
			text += "\n" + r.err.Error()
		}
		message(hwnd, text)
		return
	}
	if err := windows.ShellExecute(0, wide("open"), wide(r.path), nil, nil, windows.SW_SHOWNORMAL); err != nil {
		message(hwnd, "已更新，请重新打开 AIBJ Connect。")
	}
	os.Exit(0)
}
