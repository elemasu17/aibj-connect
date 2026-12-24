package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func askDesktopRestart(question string) (bool, error) {
	const dialog = `on run argv
		try
			display dialog (item 1 of argv) with title "AIBJ Codex Connect" buttons {"稍后重启", "现在重启"} default button "稍后重启" cancel button "稍后重启" with icon caution
			return "restart"
		on error number -128
			return "later"
		end try
	end run`
	out, err := exec.Command("/usr/bin/osascript", "-e", dialog, question).Output()
	return strings.TrimSpace(string(out)) == "restart", err
}

//go:embed scripts/macos/restart.js
var restartScript string

func restartDesktop() error {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	// The installer passes its selected app. A standalone connect uses Launch Services.
	app := os.Getenv("AIBJ_CHATGPT_APP")
	if app == "" {
		const lookup = `ObjC.import("AppKit"); ObjC.unwrap($.NSWorkspace.sharedWorkspace.URLForApplicationWithBundleIdentifier("com.openai.codex").path)`
		out, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", lookup).Output()
		if err != nil {
			return errors.New("未找到 ChatGPT 客户端")
		}
		app = strings.TrimSpace(string(out))
	}
	const requirement = `-R=anchor apple generic and identifier "com.openai.codex" and certificate leaf[subject.OU] = "2DC432GLL2"`
	if !filepath.IsAbs(app) || exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", requirement, app).Run() != nil {
		return errors.New("无法验证 ChatGPT 客户端签名")
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-", app)
	cmd.Stdin = strings.NewReader(restartScript)
	if output, err := cmd.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return errors.New("等待 ChatGPT 重启超时")
		}
		return fmt.Errorf("%w %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}
