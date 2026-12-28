package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const systemClaude = "/Applications/Claude.app"

// Pass every argument as data. Authorization Services runs only the embedded
// command, never the current helper binary or a user-writable script file.
const authorizeClaude = `on run argv
    set commandText to "/usr/bin/env -i PATH=/usr/bin:/bin:/usr/sbin:/sbin HOME=/var/root /bin/sh -c"
    repeat with arg in argv
        set commandText to commandText & " " & quoted form of (contents of arg)
    end repeat
    try
        do shell script commandText with administrator privileges
    on error messageText number code
        if code is -128 then return "cancelled"
        error messageText number code
    end try
end run`

// Use the same atomic rename operation as the non-privileged installer.
// The system JavaScript bridge provides renamex_np without a helper on disk.
const macSwapJS = `function run(paths) {
    ObjC.bindFunction("renamex_np", ["int", ["char *", "char *", "unsigned int"]])
    if ($.renamex_np(paths[0], paths[1], 2) !== 0) throw Error("Claude swap failed")
}`

const authorizedClaudeInstall = `set -eu
cd /
umask 077
src=$1
old=$2
version=$3
dest=` + systemClaude + `
verify() {
    [ -d "$1" ] && [ ! -L "$1" ] &&
    /usr/bin/codesign --verify --deep --strict '` + claudeAppRequirement + `' "$1" &&
    [ "$(/usr/bin/plutil -extract CFBundleShortVersionString raw "$1/Contents/Info.plist")" = "$2" ]
}
verify_new() {
    verify "$1" "$version" && [ -d "$1/Contents/Resources/preseed/claude-code" ]
}
swap() {
    /usr/bin/osascript -l JavaScript -e '` + macSwapJS + `' "$copy" "$dest"
}
[ ! -L /Applications ]
verify "$dest" "$old"
verify_new "$src"
stage=$(/usr/bin/mktemp -d /private/var/root/.aibj-claude.XXXXXXXX)
copy="$stage/Claude.app"
trap '/bin/rm -rf "$stage"' EXIT
/usr/bin/ditto --noacl "$src" "$copy"
/usr/sbin/chown -Rh root:wheel "$copy"
/bin/chmod -RP ug-s,go-w "$copy"
verify_new "$copy"
verify "$dest" "$old"
# From this point a signal or rollback failure must preserve the old app.
trap - EXIT
if ! swap; then
    echo "未能交换应用，副本保留在 $copy" >&2
    exit 1
fi
if ! verify_new "$dest"; then
    if ! swap; then
        echo "未能恢复旧版，旧版保留在 $copy" >&2
        exit 1
    fi
    /bin/rm -rf "$stage"
    echo "校验失败，已恢复旧版" >&2
    exit 1
fi
/bin/rm -rf "$stage"
`

func authorizeClaudeReplacement(ctx context.Context, source, dest, version string, report desktopProgress) error {
	if dest != systemClaude || !filepath.IsAbs(source) || filepath.Base(source) != "Claude.app" || !claudeDesktopVersion.MatchString(version) {
		return errors.New("Claude 替换路径或版本异常，未请求授权")
	}
	current, err := macClaudeVersion(dest)
	if err != nil {
		return err
	}
	if err := offlineUpgradeAllowed(current, version, true); err != nil {
		return err
	}
	if err := quitClaudeDesktop(ctx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	report(100, "需要管理员授权才能替换「应用程序」中的 Claude，请在系统窗口确认。")
	// Let the authorized transaction finish even if the caller cancels.
	cmd := exec.Command("/usr/bin/osascript", "-e", authorizeClaude, authorizedClaudeInstall, "aibj-claude", source, current, version)
	cmd.Dir = "/"
	out, err := cmd.CombinedOutput()
	if strings.TrimSpace(string(out)) == "cancelled" {
		return errors.New("已取消授权，保留原 Claude 应用")
	}
	if err != nil {
		return fmt.Errorf("管理员授权或安装失败：%s", strings.TrimSpace(string(out)))
	}
	if info, err := os.Lstat(dest); err != nil || !info.IsDir() {
		return errors.New("Claude 替换路径异常")
	}
	if err := verifyClaudeApp(dest); err != nil {
		return err
	}
	if v, err := macClaudeVersion(dest); err != nil || v != version || !preseeded(filepath.Join(dest, "Contents", "Resources")) {
		return errors.New("未能确认 Claude 离线版安装结果")
	}
	return nil
}
