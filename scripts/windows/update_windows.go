//go:build windows

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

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
	progress             bool // one progress line from the running update
	percent              int
	text                 string
	waiting              bool // an update an earlier window started is still running
	waitDone             bool // that update ended without replacing the launcher
	relaunch             bool // a finished update put a new launcher in place
}

var (
	updating     bool // blocks the setup buttons
	applying     bool // this window started an update that is still running
	launcherStat os.FileInfo
	updateQueue  = make(chan updateResult, 1)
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

// pinLauncher records which file this process started from. The helper swaps
// the launcher last, so another file at the same path means an update finished.
func pinLauncher(path string) {
	// On Windows os.Stat reads the file ID on the first SameFile call, from
	// whatever is at the path then. Compare once now to pin this file's ID.
	if st, err := os.Stat(path); err == nil && os.SameFile(st, st) {
		launcherStat = st
	}
}

func launcherReplaced() bool {
	if launcherStat == nil {
		return false
	}
	cur, err := os.Stat(launcherPath)
	return err == nil && !os.SameFile(launcherStat, cur)
}

type checkInfo struct {
	Version, Notes string
	Updating       bool
}

// queryUpdate runs update-check. No output means no newer release.
func queryUpdate(launcher string) (checkInfo, error) {
	var out []byte
	err := run("update-check", func(path, action string) error {
		var e error
		out, e = hiddenHelper(path, action, launcher).Output()
		return e
	})
	var info checkInfo
	if b := bytes.TrimSpace(out); err == nil && len(b) > 0 {
		err = json.Unmarshal(b, &info)
	}
	return info, err
}

func checkForUpdate(hwnd uintptr, launcher string) {
	go func() {
		info, err := queryUpdate(launcher)
		var exit *exec.ExitError
		switch {
		case err != nil && !errors.As(err, &exit):
			// The launcher could not verify the helper. An update an earlier
			// window started may be swapping the files right now; if the new
			// launcher lands, open it instead of failing later.
			for i := 0; i < 5 && launcherStat != nil; i++ {
				time.Sleep(2 * time.Second)
				if launcherReplaced() {
					postUpdate(hwnd, updateResult{relaunch: true})
					return
				}
			}
		case err != nil: // Offline or an older server: stay quiet.
		case info.Updating:
			postUpdate(hwnd, updateResult{waiting: true})
			if launcherStat != nil {
				waitForUpdate(hwnd, launcher)
			}
		case info.Version != "":
			postUpdate(hwnd, updateResult{version: info.Version, notes: info.Notes})
		}
	}()
}

// waitForUpdate follows an update whose window was closed before it finished,
// and reopens the launcher once the new one is in place.
func waitForUpdate(hwnd uintptr, launcher string) {
	for deadline := time.Now().Add(25 * time.Minute); time.Now().Before(deadline); {
		time.Sleep(3 * time.Second)
		if launcherReplaced() {
			postUpdate(hwnd, updateResult{relaunch: true})
			return
		}
		info, err := queryUpdate(launcher)
		var exit *exec.ExitError
		if (err != nil && !errors.As(err, &exit)) || info.Updating {
			continue // Still running, or the files are being swapped right now.
		}
		if launcherReplaced() {
			postUpdate(hwnd, updateResult{relaunch: true})
			return
		}
		postUpdate(hwnd, updateResult{waitDone: true, version: info.Version, notes: info.Notes})
		return
	}
	postUpdate(hwnd, updateResult{waitDone: true})
}

// parseProgress reads one "percent<TAB>text" line from update-apply.
func parseProgress(line string) (int, string, bool) {
	number, text, ok := strings.Cut(line, "\t")
	n, err := strconv.Atoi(number)
	return n, text, ok && err == nil && n >= 0 && n <= 100
}

func applyUpdate(hwnd uintptr, launcher string) {
	go func() {
		var cmd *exec.Cmd
		var out bytes.Buffer
		var lines *bufio.Scanner
		// Start inside run, while the helper's hash is pinned, then release the
		// file so the helper can move its own EXE aside.
		err := run("update-apply", func(path, action string) error {
			cmd = hiddenHelper(path, action, launcher)
			cmd.Stdout = &out
			pipe, e := cmd.StderrPipe()
			if e != nil {
				return e
			}
			lines = bufio.NewScanner(pipe)
			return cmd.Start()
		})
		last := ""
		if err == nil {
			for lines.Scan() {
				line := strings.TrimSpace(lines.Text())
				if p, text, ok := parseProgress(line); ok {
					postUpdate(hwnd, updateResult{progress: true, percent: p, text: text})
				} else if line != "" {
					last = line
				}
			}
			err = cmd.Wait()
		}
		if err != nil && last != "" {
			err = errors.New(last)
		}
		postUpdate(hwnd, updateResult{applied: true, path: strings.TrimSpace(out.String()), err: err})
	}()
}

func showProgress(percent int) {
	if percent < 0 {
		user32.NewProc("ShowWindow").Call(progressBar, 0)
		return
	}
	sendMessage.Call(progressBar, 0x402, uintptr(percent), 0) // PBM_SETPOS
	user32.NewProc("ShowWindow").Call(progressBar, 5)
}

func handleUpdate(hwnd uintptr, r updateResult, launcher string) {
	switch {
	case r.relaunch:
		relaunch(hwnd, launcherPath)
	case r.waiting:
		if launcherStat == nil {
			setText(status, "上一次更新还在进行，请稍后重新打开助手。")
			return
		}
		updating = true
		setText(status, "上一次更新还在进行，完成后助手会自动重新打开…")
	case r.progress:
		if applying {
			setText(status, r.text)
			showProgress(r.percent)
		}
	case r.applied:
		finishUpdate(hwnd, r)
	default:
		if r.waitDone {
			updating = false
			setText(status, "上一次更新没有完成，仍在使用当前版本。")
		}
		if r.version != "" {
			offerUpdate(hwnd, r, launcher)
		}
	}
}

func offerUpdate(hwnd uintptr, r updateResult, launcher string) {
	if setupCancel != nil || updating {
		return
	}
	text := "发现新版本 " + r.version + "。"
	if r.notes != "" {
		text += "\n\n" + r.notes
	}
	text += "\n\n现在更新吗？更新约需一分钟，请保持窗口打开，完成后助手会自动重新打开。原有配置和登录不受影响。"
	const yesNo, info, idYes = 0x4, 0x40, 6
	answer, _, _ := user32.NewProc("MessageBoxW").Call(hwnd, ptr(wide(text)), ptr(wide("AIBJ Connect 更新")), yesNo|info)
	if answer != idYes {
		setText(status, "已跳过更新，下次打开助手时会再提示。")
		return
	}
	updating, applying = true, true
	setText(status, "正在更新到 "+r.version+"，请稍候…")
	showProgress(0)
	applyUpdate(hwnd, launcher)
}

func finishUpdate(hwnd uintptr, r updateResult) {
	updating, applying = false, false
	showProgress(-1)
	if r.err == nil && r.path != "" {
		relaunch(hwnd, r.path)
		return
	}
	// An update from an earlier window may have finished first and replaced
	// these files; open the new launcher instead of reporting a mismatch.
	if launcherReplaced() {
		relaunch(hwnd, launcherPath)
		return
	}
	setText(status, "更新未完成，仍在使用当前版本。")
	text := "更新未完成，仍在使用当前版本。"
	if r.err != nil {
		text += "\n" + r.err.Error()
	}
	message(hwnd, text)
}

func relaunch(hwnd uintptr, path string) {
	if err := windows.ShellExecute(0, wide("open"), wide(path), nil, nil, windows.SW_SHOWNORMAL); err != nil {
		message(hwnd, "已更新，请重新打开 AIBJ Connect。")
	}
	os.Exit(0)
}

// confirmClose asks before closing during an update. The helper keeps running
// after the window closes, and the next window waits for it to finish.
func confirmClose(hwnd uintptr) bool {
	if !applying {
		return true
	}
	const yesNo, question, secondDefault, idYes = 0x4, 0x20, 0x100, 6
	text := "助手正在更新。关闭窗口不会中断更新，完成后重新打开助手即可使用新版本。\n\n仍要关闭吗？"
	answer, _, _ := user32.NewProc("MessageBoxW").Call(hwnd, ptr(wide(text)), ptr(wide("AIBJ Connect 更新")), yesNo|question|secondDefault)
	return answer == idYes
}
