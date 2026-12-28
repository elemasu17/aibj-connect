package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"golang.org/x/term"
)

func isClaudeDesktopAction(action string) bool {
	switch action {
	case "claude-desktop-connect", "claude-desktop-detect", "claude-desktop-test", "claude-desktop-undo":
		return true
	}
	return false
}

// Shared with the command-line flow: one key in the Claude group serves both.
type claudeDesktopEnv struct {
	library, journal, account string
	installed                 func() (bool, error)
	needsOffline              func(context.Context, string, bool) bool
	install                   func(ctx context.Context, source claudeSource, report desktopProgress) error
	restart                   func() error
	askRestart                func(string) (bool, error)
}

func runClaudeDesktop(action string, args []string) error {
	fs := flag.NewFlagSet(action, flag.ContinueOnError)
	auth := fs.String("auth", "", "接入方式 key 或 device")
	source := fs.String("source", "", "下载来源 mirror（AIBJ 镜像）、official（Claude 官网）或 offline（离线版）")
	yes := fs.Bool("yes", false, "自动同意安装和配置")
	probe := fs.Bool("probe", false, "单独同意发送一次可能计费的模型测试")
	reconfigure := fs.Bool("reconfigure", false, "从其他第三方配置切换到 AIBJ")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("存在无法识别的参数")
	}
	chosen, err := parseClaudeSource(*source)
	if err != nil {
		return err
	}
	library, err := claudeDesktopLibrary()
	if err != nil {
		return err
	}
	// The desktop app calls the per-user helper copy, never the extracted package.
	helper, err := installedHelperPath()
	if err != nil {
		return err
	}
	if action == "claude-desktop-connect" {
		if issue := helperIssue(helper); issue != "" {
			return errors.New(issue + "请通过图形助手或安装脚本运行「安装并配置」")
		}
	}
	app, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	id := digest([]byte(library))[:24]
	env := claudeDesktopEnv{
		library: library, account: id,
		journal:      filepath.Join(app, "AIBJ", "CodexConnect", "data", "claude-desktop-"+id+".json"),
		needsOffline: needsOffline, installed: claudeDesktopInstalled, install: downloadAndInstallClaudeDesktop,
		restart: restartClaudeDesktop, askRestart: askDesktopRestart,
	}
	interactive := term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd()))
	in := bufio.NewReader(&consoleInput{source: os.Stdin, terminal: term.IsTerminal(int(os.Stdin.Fd()))})
	r := relay{relayOrigin, &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	options := setupOptions{auth: *auth, yes: *yes, probe: *probe, reconfigure: *reconfigure, interactive: interactive, askSavedAccount: true, openBrowser: openBrowser}
	sourceSet := *source != ""
	return setupClaudeDesktop(context.Background(), action, env, helper, chosen, sourceSet, options, in, r, claudeVault(id))
}

func chooseClaudeSource(in *bufio.Reader, interactive bool) (claudeSource, error) {
	if !interactive {
		return claudeFromMirror, nil
	}
	fmt.Fprintln(os.Stderr, "选择 Claude 桌面版的下载来源")
	labels := make([]string, len(claudeSources))
	for i, s := range claudeSources {
		labels[i] = s.label
		fmt.Fprintf(os.Stderr, "  %d. %s\n", i+1, s.label)
	}
	fd := int(os.Stdin.Fd())
	if state, err := term.MakeRaw(fd); err == nil {
		defer term.Restore(fd, state)
		selected, err := menuKeys(in, os.Stderr, labels, 0)
		if err != nil {
			return "", err
		}
		return claudeSources[selected].source, nil
	}
	for {
		fmt.Fprint(os.Stderr, "输入 1 或 2，直接回车选择 AIBJ 镜像，Q 退出：")
		line, err := in.ReadString('\n')
		if err != nil && len(line) == 0 {
			return "", errMenuCanceled
		}
		switch s := strings.TrimSpace(line); s {
		case "", "1":
			return claudeFromMirror, nil
		case "2":
			return claudeFromOfficial, nil
		case "q", "Q", "0":
			return "", errMenuCanceled
		}
	}
}

func downloadAndInstallClaudeDesktop(ctx context.Context, source claudeSource, report desktopProgress) error {
	offline := source == claudeOffline
	platform, err := claudeDesktopPlatform(runtime.GOOS, runtime.GOARCH)
	if offline {
		platform, err = claudeOfflinePlatform(runtime.GOOS, runtime.GOARCH)
	}
	if err != nil {
		return err
	}
	report(0, "正在查询 Claude 桌面版最新版本…")
	release, err := latestClaudeDesktop(ctx, nil, source, platform)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "将从%s下载 Claude 桌面版 %s。\n", release.source, release.version)
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cache, 0700); err != nil {
		return err
	}
	if offline {
		if err := offlinePreflight(cache, release); errors.Is(err, errAlreadyOffline) {
			fmt.Fprintln(os.Stderr, err)
			return nil
		} else if err != nil {
			return err
		}
	}
	stage, err := os.MkdirTemp(cache, "aibj-claude-desktop-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	path, err := downloadClaudeRelease(ctx, release, stage, report)
	if err != nil {
		return fmt.Errorf("未能下载 Claude 桌面版：%w\n再点一次「安装并配置」会尝试续传。", err)
	}
	if err := installClaudeDesktop(ctx, path, report, release.version, offline); err != nil {
		return err
	}
	if offline {
		fmt.Fprintln(os.Stderr, "已安装离线版，后续更新请通过 AIBJ 助手执行。")
	}
	if term.IsTerminal(int(os.Stdin.Fd())) {
		if err := cleanupProduct(ctx, "Claude 桌面版", path, askInstallerCleanup); err != nil {
			fmt.Fprintln(os.Stderr, "未能清理安装包，将继续配置。")
		}
	}
	return nil
}

func downloadClaudeRelease(ctx context.Context, release claudeDesktopRelease, stage string, report desktopProgress) (string, error) {
	verify := func(p string) error {
		report(100, "正在核对安装包…")
		if release.sha256 != "" {
			if info, err := os.Stat(p); err != nil || info.Size() != release.size {
				return errors.New("安装包大小与镜像记录不符")
			}
			if got, err := installerDigest(p); err != nil || got != release.sha256 {
				return errors.New("安装包校验值与镜像记录不符")
			}
		}
		return checkClaudeInstaller(p)
	}
	return downloadProduct(ctx, nil, "Claude 桌面版", release.source, release.link, stage, report, verify)
}

func loadClaudeDesktopJournal(path string) (claudeDesktopJournal, bool, error) {
	var j claudeDesktopJournal
	b, found, err := readOptional(path)
	if !found || err != nil {
		return j, found, err
	}
	if json.Unmarshal(b, &j) != nil || !validEntryID(j.ID) {
		return j, true, errors.New("Claude 桌面版撤销记录损坏")
	}
	return j, true, nil
}

func validEntryID(id string) bool {
	return len(id) == 36 && strings.Trim(id, "0123456789abcdef-") == "" && strings.Count(id, "-") == 4
}

const claudeRestartQuestion = "需要重启 Claude 桌面版，配置才能生效。是否现在重启？\n\n重启会退出 Claude，进行中的任务会中断。请先保存工作。"

func setupClaudeDesktop(ctx context.Context, action string, env claudeDesktopEnv, helper string, source claudeSource, sourceSet bool, options setupOptions, in *bufio.Reader, r relay, v vault) error {
	if action == "claude-desktop-connect" || action == "claude-desktop-undo" {
		if err := os.MkdirAll(filepath.Dir(env.journal), 0700); err != nil {
			return err
		}
		lock := flock.New(env.journal + ".lock")
		if ok, err := lock.TryLock(); err != nil || !ok {
			if err == nil {
				err = errors.New("另一个安装器正在配置 Claude 桌面版")
			}
			return err
		}
		defer lock.Unlock()
		if runtime.GOOS == "windows" {
			if err := restoreClaudeProfile(filepath.Dir(env.library)); err != nil {
				return err
			}
		}
	}
	j, found, err := loadClaudeDesktopJournal(env.journal)
	if err != nil {
		return err
	}
	a := assessClaudeDesktop(env.library, j, found, helper, env.account, v)
	switch action {
	case "claude-desktop-detect":
		if a.status != ready {
			fmt.Fprintln(os.Stderr, a.detail)
		}
		fmt.Fprintln(os.Stdout, a.status)
		return nil
	case "claude-desktop-test":
		if a.status != configured {
			return errors.New(a.detail + "\n未发送测试请求。")
		}
		return testClaude(ctx, options, in, r, v)
	case "claude-desktop-undo":
		if !found {
			return errors.New("助手尚未配置 Claude 桌面版，无需恢复")
		}
	case "claude-desktop-connect":
		if a.status == conflict {
			return errors.New(a.detail)
		}
		if a.status == manual && !options.reconfigure {
			fmt.Fprintln(os.Stderr, a.detail)
			if !options.interactive || options.yes || !confirm(in, "新增 AIBJ 配置并切换过去？") {
				return errors.New("已取消，原配置保留。确认要切换时，请在交互终端中重新运行，或加上 -reconfigure")
			}
		}
	default:
		return errors.New("未知操作")
	}
	if action == "claude-desktop-undo" {
		if !confirm(in, "从 Claude 桌面版移除 AIBJ 配置并切回原来的配置，同时移除本机关联？Claude 桌面版保留，服务端密钥需在账户中撤销。") {
			return errors.New("操作已取消")
		}
		if err := undoClaudeDesktop(env.library, j); err != nil {
			return err
		}
		if err := os.Remove(env.journal); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := v.clear(); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "已移除 AIBJ 配置。请完全退出并重新打开 Claude 桌面版。")
		return nil
	}

	fmt.Fprintln(os.Stderr, "Claude 的对话和你交给它处理的文件内容将发往 "+relayHost+"，按「"+claudeGroupLabel+"」分组计费。")
	consent := "同意安装并配置 Claude 桌面版？"
	question := offlineQuestion
	if source == claudeOffline {
		consent = "同意安装并配置 Claude 离线版（约 2.5 GB），并重启 Claude？"
	}
	if runtime.GOOS == "windows" {
		question = "当前网络无法下载 Claude 组件，是否改装离线版（约 2.5 GB，Windows 11 同版会备份后重装）？"
		if source == claudeOffline {
			consent = "同意安装并重启 Claude 离线版（约 2.5 GB，Windows 11 同版会备份后重装）？"
		}
	}
	if !options.yes && !confirm(in, consent) {
		return errors.New("操作已取消")
	}
	installed, err := env.installed()
	if err != nil {
		return fmt.Errorf("无法确认 Claude 桌面版的安装状态：%w", err)
	}
	// An offline replacement always needs its own explicit choice. A fresh
	// Windows installation must choose before registering a same-version MSIX.
	offerOffline := func() bool {
		return options.interactive && !options.yes && env.needsOffline != nil &&
			env.needsOffline(ctx, filepath.Dir(env.library), installed) && confirm(in, question)
	}
	offline := source == claudeOffline
	if installed {
		fmt.Fprintln(os.Stderr, "已检测到 Claude 桌面版。")
	} else {
		offline = offline || offerOffline()
		if offline {
			source = claudeOffline
		} else if !sourceSet {
			if source, err = chooseClaudeSource(in, options.interactive && !options.yes); err != nil {
				return err
			}
		}
		if err := env.install(ctx, source, consoleProgress()); err != nil {
			return err
		}
	}
	if a.status != configured {
		saved, err := v.load()
		if err != nil {
			return err
		}
		key, models, err := obtainKey(ctx, "Claude", options, in, r, v, saved, func() (int, error) {
			if saved.Group != 0 && saved.Group != claudeGroupID {
				return 0, errors.New("已保存的关联不属于" + claudeGroupLabel + "分组，请先恢复配置再重新接入")
			}
			fmt.Fprintln(os.Stderr, "Claude 使用「"+claudeGroupLabel+"」分组的设备密钥。")
			return claudeGroupID, nil
		})
		if errors.Is(err, httpStatus(http.StatusBadRequest)) {
			return errors.New("服务端暂未开放「" + claudeGroupLabel + "」分组的浏览器授权，Claude 桌面版设置未修改。\n" +
				"可先在 " + accountOrigin + " 的「API 密钥」中创建该分组的密钥，再重新点「安装并配置」并选择「我已有 API Key」")
		}
		if err != nil {
			return err
		}
		if models == nil {
			fmt.Fprintln(os.Stderr, "正在检查密钥可用的模型…")
			if models, err = r.models(ctx, key); err != nil {
				return fmt.Errorf("模型清单读取失败，已保留本机关联: %w", err)
			}
		}
		if len(claudeModels(models)) == 0 {
			if !found {
				_ = v.clear()
			}
			return errors.New("这把密钥的分组没有 Claude 模型，未修改 Claude 桌面版设置。请改用「" + claudeGroupLabel + "」分组的密钥重新接入")
		}
		if err := applyClaudeDesktop(env.library, env.journal, j, found, helper, env.account); err != nil {
			return fmt.Errorf("Claude 桌面版配置写入失败，已保留授权。重新运行即可继续：%w", err)
		}
		j, found, err = loadClaudeDesktopJournal(env.journal)
		if err != nil {
			return err
		}
		if got := assessClaudeDesktop(env.library, j, found, helper, env.account, v); got.status != configured {
			return errors.New("Claude 桌面版配置回读校验失败：" + got.detail)
		}
		fmt.Fprintln(os.Stderr, "已在 Claude 桌面版中添加并选用「"+claudeDesktopEntryName+"」配置，网关 "+relayOrigin+"。")
	} else {
		fmt.Fprintln(os.Stderr, "Claude 桌面版已接入 AIBJ。")
	}
	fmt.Fprintln(os.Stderr, "我的账户与余额兑换："+accountURL)
	if installed && (offline || offerOffline()) {
		if err := env.install(ctx, claudeOffline, consoleProgress()); err != nil {
			return err
		}
		offline = true
	}
	if offline {
		if err := env.restart(); err != nil {
			return fmt.Errorf("Claude 已安装，未能自动打开：%w", err)
		}
	} else {
		offerClaudeRestart(env, options)
	}
	return nil
}

func offerClaudeRestart(env claudeDesktopEnv, options setupOptions) {
	now := false
	if options.interactive && !options.yes {
		now, _ = env.askRestart(claudeRestartQuestion)
	}
	if now {
		if err := env.restart(); err == nil {
			fmt.Fprintln(os.Stderr, "Claude 桌面版已重新打开。在登录界面选择使用 AIBJ 配置，不需要登录 Anthropic 账号。")
			return
		} else {
			fmt.Fprintln(os.Stderr, "未能自动重启 Claude 桌面版：", err)
		}
	}
	fmt.Fprintln(os.Stderr, "请完全退出并重新打开 Claude 桌面版，在登录界面选择使用 AIBJ 配置，不需要登录 Anthropic 账号。")
}
