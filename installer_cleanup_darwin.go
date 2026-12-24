package main

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func askInstallerCleanup(question string, wait time.Duration) bool {
	const dialog = `on run argv
		set reply to display dialog (item 1 of argv) with title "AIBJ Codex Connect" buttons {"保留", "清理安装包"} default button "保留" cancel button "保留" giving up after ((item 2 of argv) as integer)
		if (gave up of reply) is false and (button returned of reply) is "清理安装包" then return "delete"
	end run`
	ctx, cancel := context.WithTimeout(context.Background(), wait+2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", dialog, question, strconv.Itoa(int(wait.Seconds()))).Output()
	return err == nil && strings.TrimSpace(string(out)) == "delete"
}
