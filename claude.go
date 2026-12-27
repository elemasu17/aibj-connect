package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"golang.org/x/term"
)

func isClaudeAction(action string) bool {
	switch action {
	case "claude-connect", "claude-detect", "claude-test", "claude-undo":
		return true
	}
	return false
}

// Tests replace this so they never edit the real shell profile or user PATH.
var addClaudePath = ensureClaudePath

type claudeInstaller func(ctx context.Context, interactive bool, report desktopProgress) (string, error)

func runClaude(action string, args []string) error {
	fs := flag.NewFlagSet(action, flag.ContinueOnError)
	auth := fs.String("auth", "", "接入方式 key 或 device")
	yes := fs.Bool("yes", false, "自动同意安装和配置")
	probe := fs.Bool("probe", false, "单独同意发送一次可能计费的模型测试")
	deviceCode := fs.Bool("device-code", false, "使用传统设备码授权")
	reconfigure := fs.Bool("reconfigure", false, "替换已有的 Claude Code 提供方设置")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("存在无法识别的参数")
	}
	paths, err := claudeLocation()
	if err != nil {
		return err
	}
	// Claude Code keeps calling the per-user helper copy, not the extracted package.
	helper, err := installedHelperPath()
	if err != nil {
		return err
	}
	if action == "claude-connect" {
		if issue := helperIssue(helper); issue != "" {
			return errors.New(issue + "请通过图形助手或安装脚本运行「安装并配置 Claude Code」")
		}
	}
	interactive := term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd()))
	in := bufio.NewReader(&consoleInput{source: os.Stdin, terminal: term.IsTerminal(int(os.Stdin.Fd()))})
	r := relay{relayOrigin, &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	options := setupOptions{auth: *auth, yes: *yes, probe: *probe, deviceCode: *deviceCode, reconfigure: *reconfigure, askSavedAccount: true,
		interactive: interactive, openBrowser: openBrowser}
	return setupClaude(context.Background(), action, paths, helper, options, in, r, claudeVault(paths.account), ensureClaude)
}

func claudeModels(models []string) []string {
	var out []string
	for _, id := range models {
		if strings.Contains(strings.ToLower(id), "claude") {
			out = append(out, id)
		}
	}
	return out
}

func setupClaude(ctx context.Context, action string, paths claudePaths, helper string, options setupOptions, in *bufio.Reader, r relay, v vault, install claudeInstaller) error {
	settings, err := readClaudeSettings(paths.settings)
	if err != nil {
		return err
	}
	record, found, err := loadClaudeJournal(paths.journal())
	if err != nil {
		return err
	}
	command, err := claudeHelperCommand(helper, paths.account)
	if err != nil {
		return err
	}
	a := assessClaude(settings, record, found, command, v)
	switch action {
	case "claude-detect":
		if a.status != ready {
			fmt.Fprintln(os.Stderr, a.detail)
		}
		fmt.Fprintln(os.Stdout, a.status)
		return nil
	case "claude-test":
		if a.status != configured {
			return errors.New(a.detail + "\n未发送测试请求。")
		}
		return testClaude(ctx, options, in, r, v)
	case "claude-undo":
		if !found {
			return errors.New("助手尚未配置 Claude Code，无需恢复")
		}
	case "claude-connect":
		if a.status == conflict {
			return errors.New(a.detail)
		}
		if (a.status == manual || a.status == repair) && !options.reconfigure {
			fmt.Fprintln(os.Stderr, a.detail)
			if !options.interactive || options.yes || !confirm(in, "备份并替换这些设置，改用 AIBJ？") {
				return errors.New("已取消，原设置保留。确认要替换时，请在交互终端中重新运行，或加上 -reconfigure")
			}
		}
	default:
		return errors.New("未知操作")
	}
	if err := os.MkdirAll(paths.work, 0700); err != nil {
		return err
	}
	lock := flock.New(paths.work + ".lock")
	ok, err := lock.TryLock()
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("另一个安装器正在配置 Claude Code")
	}
	defer lock.Unlock()
	if action == "claude-undo" {
		return undoClaudeSetup(paths, record, in, v)
	}

	fmt.Fprintln(os.Stderr, "助手将从国内 npm 镜像（失败时改用 npm 官方源）下载 Anthropic 签名的 Claude Code，校验 npm 签名后安装到当前用户目录。")
	fmt.Fprintln(os.Stderr, "Claude Code 的模型请求和发送的代码上下文将交给 "+relayHost+"，按「"+claudeGroupLabel+"」分组计费。助手会备份 "+paths.settings+" 中改动的设置项，可用「恢复配置」还原。")
	if !options.yes && !confirm(in, "同意安装并配置 Claude Code？") {
		return errors.New("操作已取消")
	}
	launcher, err := install(ctx, options.interactive, consoleProgress())
	if err != nil {
		return err
	}
	// Make the installed program usable even if authorization fails below.
	addClaudePath(launcher)
	if a.status == configured {
		fmt.Fprintln(os.Stderr, "Claude Code 已接入 AIBJ。打开新的终端窗口，输入 claude 即可开始。")
		return nil
	}
	saved, err := v.load()
	if err != nil {
		return err
	}
	key, models, err := obtainKey(ctx, "Claude Code", options, in, r, v, saved, func() (int, error) {
		if saved.Group != 0 && saved.Group != claudeGroupID {
			return 0, errors.New("已保存的 Claude Code 关联不属于" + claudeGroupLabel + "分组，请先恢复配置再重新接入")
		}
		fmt.Fprintln(os.Stderr, "Claude Code 使用「"+claudeGroupLabel+"」分组的设备密钥。")
		return claudeGroupID, nil
	})
	if errors.Is(err, httpStatus(http.StatusBadRequest)) {
		return errors.New("服务端暂未开放「" + claudeGroupLabel + "」分组的浏览器授权，本机设置未修改，Claude Code 已安装。\n" +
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
			_ = v.clear() // Nothing was configured with this key.
		}
		return errors.New("这把密钥的分组没有 Claude 模型，未修改 Claude Code 设置。请改用「" + claudeGroupLabel + "」分组的密钥重新接入")
	}
	// Merge into the file as it is now. Claude Code may have saved it while
	// the download or browser authorization was in progress.
	if settings, err = readClaudeSettings(paths.settings); err != nil {
		return err
	}
	env := claudeEnv(models)
	if _, err = applyClaude(paths, settings, record, found, command, env); err != nil {
		return fmt.Errorf("Claude Code 设置写入失败，已保留授权。重新运行即可继续：%w", err)
	}
	check, err := readClaudeSettings(paths.settings)
	if err != nil {
		return err
	}
	record, found, err = loadClaudeJournal(paths.journal())
	if err != nil {
		return err
	}
	if got := assessClaude(check, record, found, command, v); got.status != configured {
		return errors.New("Claude Code 设置回读校验失败：" + got.detail)
	}
	fmt.Fprintf(os.Stderr, "已写入 %s。网关 %s。\n", paths.settings, relayOrigin)
	names := make([]string, 0, len(env))
	for name := range env {
		if strings.HasPrefix(name, "ANTHROPIC_DEFAULT_") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		fmt.Fprintf(os.Stderr, "  %s = %s\n", strings.TrimSuffix(strings.TrimPrefix(name, "ANTHROPIC_DEFAULT_"), "_MODEL"), env[name])
	}
	fmt.Fprintln(os.Stderr, "配置完成。打开新的终端窗口，进入项目文件夹后输入 claude 即可开始。正在运行的 Claude Code 会自动读取新设置。")
	fmt.Fprintln(os.Stderr, "我的账户与余额兑换："+accountURL)
	return offerClaudeProbe(ctx, options, in, r, key, models)
}

func undoClaudeSetup(paths claudePaths, record claudeJournal, in *bufio.Reader, v vault) error {
	if !confirm(in, "恢复 Claude Code 原有设置并从本机移除助手关联？已安装的 Claude Code 保留，服务端密钥需在账户中撤销。") {
		return errors.New("操作已取消")
	}
	kept, err := undoClaude(paths, record)
	if err != nil {
		return err
	}
	if err := os.Remove(paths.journal()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := v.clear(); err != nil {
		return err
	}
	if len(kept) != 0 {
		sort.Strings(kept)
		fmt.Fprintln(os.Stderr, "这些设置在接入后被修改过，已保留当前值："+strings.Join(kept, "、"))
	}
	fmt.Fprintln(os.Stderr, "已恢复 Claude Code 原有设置。")
	return nil
}

func preferredClaudeModel(models []string) string {
	claude := claudeModels(models)
	aliases := claudeAliases(claude)
	if m := aliases["ANTHROPIC_DEFAULT_SONNET_MODEL"]; m != "" {
		return m
	}
	if len(claude) != 0 {
		return claude[0]
	}
	return ""
}

func testClaude(ctx context.Context, options setupOptions, in *bufio.Reader, r relay, v vault) error {
	saved, err := v.load()
	if err != nil {
		return err
	}
	models, err := r.models(ctx, saved.Key)
	if err != nil {
		return fmt.Errorf("模型清单读取失败: %w", err)
	}
	return offerClaudeProbe(ctx, options, in, r, saved.Key, models)
}

func offerClaudeProbe(ctx context.Context, options setupOptions, in *bufio.Reader, r relay, key string, models []string) error {
	model := preferredClaudeModel(models)
	if model == "" {
		return errors.New("当前分组没有 Claude 模型")
	}
	if !options.probe && (options.yes || !confirm(in, "发送一次极短的 "+model+" 请求检测连接？可能产生少量费用。")) {
		fmt.Fprintln(os.Stderr, "已跳过可能计费的模型测试。")
		return nil
	}
	if err := r.claudeProbe(ctx, key, model); err != nil {
		return fmt.Errorf("模型测试失败，已保留配置，可稍后点「测试连接」重试: %w", err)
	}
	fmt.Fprintf(os.Stderr, "%s 请求已通过 AIBJ 网关返回。\n", model)
	return nil
}

// Claude Code sends apiKeyHelper output both as x-api-key and as a bearer token.
func (r relay) claudeProbe(ctx context.Context, key, model string) error {
	body, _ := json.Marshal(map[string]any{"model": model, "max_tokens": 1, "messages": []map[string]string{{"role": "user", "content": "Reply with OK."}}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.origin+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Anthropic-Version", "2023-06-01")
	req.Header.Set("X-Api-Key", key)
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := r.client.Do(req)
	if err != nil {
		return errors.New("网络请求未完成，请检查网络或代理后重试")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return httpStatus(res.StatusCode)
	}
	var out struct{ Type, ID string }
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out) != nil || out.Type != "message" || out.ID == "" {
		return errors.New("网关未返回 Anthropic 消息格式")
	}
	return nil
}

func claudeCredential(id string) error {
	if len(id) != 24 || strings.Trim(id, "0123456789abcdef") != "" {
		return errors.New("凭据标识无效")
	}
	// Claude Code reads the helper's output through a pipe or socket. Never print to a terminal or file.
	st, err := os.Stdout.Stat()
	if err != nil || st.Mode()&(os.ModeNamedPipe|os.ModeSocket) == 0 {
		return errors.New("仅用于 Claude Code 凭据助手")
	}
	p, err := claudeVault(id).load()
	if err != nil {
		return err
	}
	if p.Key == "" || p.Device != "" {
		return errors.New("本机尚未完成 Claude Code 授权，请重新运行「安装并配置 Claude Code」")
	}
	fmt.Fprintln(os.Stdout, p.Key)
	return nil
}

// A terminal shows one updating line. Redirected output gets each tenth.
func consoleProgress() desktopProgress {
	tty := term.IsTerminal(int(os.Stderr.Fd()))
	last := -1
	return func(percent int, message string) {
		if tty {
			fmt.Fprintf(os.Stderr, "\r%s\033[K", message)
			if percent == 100 {
				fmt.Fprintln(os.Stderr)
			}
			return
		}
		if percent/10 != last/10 || percent == 0 {
			fmt.Fprintln(os.Stderr, message)
			last = percent
		}
	}
}
