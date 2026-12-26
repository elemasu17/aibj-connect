package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const claudeRequirement = `-R=anchor apple generic and identifier "com.anthropic.claude-code" and certificate leaf[subject.OU] = "Q6L2SF6YDW"`

// Use the native installer's layout: versions/<version> plus a symlinked
// launcher, so `claude update` and Anthropic's uninstall steps still apply.
func placeClaude(tgz, launcher, version string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	versions := filepath.Join(home, ".local", "share", "claude", "versions")
	if err := os.MkdirAll(versions, 0755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(versions, ".aibj-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	binary := filepath.Join(stage, "claude")
	if err := extractClaude(tgz, binary, "claude"); err != nil {
		return err
	}
	if out, err := exec.Command("/usr/bin/codesign", "--verify", "--strict", claudeRequirement, binary).CombinedOutput(); err != nil {
		return fmt.Errorf("Claude Code 不是 Anthropic 签名的程序：%s", strings.TrimSpace(string(out)))
	}
	dest := filepath.Join(versions, version)
	if info, err := os.Lstat(dest); err == nil && !info.Mode().IsRegular() {
		return errors.New("已有同名的 Claude Code 版本目录，已保留：" + dest)
	}
	if err := os.Rename(binary, dest); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(launcher), 0755); err != nil {
		return err
	}
	if info, err := os.Lstat(launcher); err == nil && info.Mode()&os.ModeSymlink == 0 {
		// A custom launcher script stays in place, as with Anthropic's installer.
		return errors.New("已保留自定义的 " + launcher + "，请让它指向 " + dest)
	}
	link := launcher + ".aibj-new"
	os.Remove(link)
	if err := os.Symlink(dest, link); err != nil {
		return err
	}
	return os.Rename(link, launcher)
}

const claudePathMarker = "# Added by AIBJ Connect for Claude Code"

// Add ~/.local/bin to zsh's PATH unless a shell profile already does.
func ensureClaudePath(launcher string) {
	dir := filepath.Dir(launcher)
	for _, entry := range filepath.SplitList(os.Getenv("PATH")) {
		if filepath.Clean(entry) == dir {
			return
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	rc := filepath.Join(home, ".zshrc")
	if !strings.HasSuffix(os.Getenv("SHELL"), "/zsh") {
		fmt.Fprintf(os.Stderr, "请把 %s 加入 PATH，或直接运行 %s。\n", dir, launcher)
		return
	}
	src, _, err := readOptional(rc)
	if err != nil {
		fmt.Fprintf(os.Stderr, "请把 %s 加入 PATH：%v\n", dir, err)
		return
	}
	if strings.Contains(string(src), ".local/bin") {
		return
	}
	f, err := os.OpenFile(rc, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0644)
	if err == nil {
		_, err = fmt.Fprintf(f, "\n%s\nexport PATH=\"$HOME/.local/bin:$PATH\"\n", claudePathMarker)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "请把 %s 加入 PATH：%v\n", dir, err)
		return
	}
	fmt.Fprintln(os.Stderr, "已把 ~/.local/bin 加入 ~/.zshrc 的 PATH，新开的终端窗口即可使用 claude。")
}
