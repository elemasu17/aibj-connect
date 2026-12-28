package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// All control changes stay on the launcher's UI thread. The verified native
// helper writes one line per percentage point and waits for app registration.
const (
	wmSetup        = 0x8001
	cleanupCheckID = 11
)

type setupUpdate struct {
	percent int
	text    string
	done    bool
	err     error
}

var (
	setupButton, progressBar, cleanupCheck uintptr
	setupContext                           context.Context
	setupCancel                            context.CancelFunc
	updates                                = make(chan setupUpdate, 1)
)

func cleanupChoice(ctx context.Context) string {
	// SendMessage reads the checkbox on the UI thread.
	checked, _, _ := sendMessage.Call(cleanupCheck, 0xf0, 0, 0) // BM_GETCHECK
	if checked == 1 && ctx.Err() == nil {
		return "1"
	}
	return "0"
}

func prepare(ctx context.Context, path string, send func(setupUpdate)) error {
	cmd := exec.Command(path, "prepare-desktop")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	var details bytes.Buffer
	cmd.Stderr = &details
	lines, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stop, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer stop.Close()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("Windows 未能启动助手，请保留系统防护并核对下载包。\n%w", err)
	}
	stopCancel := context.AfterFunc(ctx, func() { stop.Close() })
	defer stopCancel()
	scanner := bufio.NewScanner(lines)
	for scanner.Scan() {
		if scanner.Text() == "cleanup?" {
			_, _ = io.WriteString(stop, cleanupChoice(ctx))
			continue
		}
		number, text, ok := strings.Cut(scanner.Text(), "\t")
		if n, err := strconv.Atoi(number); ok && err == nil && n >= 0 && n <= 100 {
			send(setupUpdate{percent: n, text: text})
		}
	}
	if err := cmd.Wait(); err != nil {
		if text := strings.TrimSpace(details.String()); text != "" {
			return errors.New(text)
		}
		return fmt.Errorf("无法确认 ChatGPT 安装状态：%w", err)
	}
	return scanner.Err()
}

func setText(handle uintptr, text string) {
	user32.NewProc("SetWindowTextW").Call(handle, ptr(wide(text)))
	user32.NewProc("InvalidateRect").Call(handle, 0, 1) // owner-drawn buttons repaint their new title
}

func startSetup(hwnd uintptr) {
	if setupCancel != nil {
		setupCancel()
		setText(status, "正在停止，请稍候…")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	setupContext, setupCancel = ctx, cancel
	sendMessage.Call(cleanupCheck, 0xf1, 0, 0) // BM_SETCHECK: keep by default
	setText(setupButton, "取消")
	setText(status, "正在检查 ChatGPT 安装状态…")
	sendMessage.Call(progressBar, 0x402, 0, 0) // PBM_SETPOS
	go func() {
		send := func(u setupUpdate) {
			updates <- u
			user32.NewProc("PostMessageW").Call(hwnd, wmSetup, 0, 0)
		}
		err := run("gui-connect", func(path, _ string) error { return prepare(ctx, path, send) })
		send(setupUpdate{done: true, err: err})
	}()
}

func updateSetup(hwnd uintptr, u setupUpdate) {
	if !u.done {
		if setupContext != nil && setupContext.Err() != nil {
			return
		}
		setText(status, u.text)
		sendMessage.Call(progressBar, 0x402, uintptr(u.percent), 0)
		user32.NewProc("ShowWindow").Call(progressBar, 5)
		user32.NewProc("ShowWindow").Call(cleanupCheck, 5)
		if u.percent == 100 {
			setText(setupButton, "停止等待")
		}
		return
	}
	canceled := setupContext.Err() != nil
	setupCancel()
	setupContext, setupCancel = nil, nil
	setText(setupButton, "安装并配置")
	user32.NewProc("ShowWindow").Call(progressBar, 0)
	user32.NewProc("ShowWindow").Call(cleanupCheck, 0)
	if canceled {
		setText(status, "已停止。需要继续时，请再点「安装并配置」。")
		return
	}
	if u.err == nil {
		// Recheck the executable and manifest after a potentially long download.
		setText(status, "正在打开配置终端…")
		user32.NewProc("SetForegroundWindow").Call(hwnd)
		u.err = run("gui-connect", openHelper)
	}
	if u.err != nil {
		setText(status, "未完成安装，请按提示处理后重试。")
		message(hwnd, u.err.Error())
		return
	}
	setText(status, "已检测到 ChatGPT，请在终端中完成配置。")
}
