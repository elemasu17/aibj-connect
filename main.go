package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"golang.org/x/term"
)

func confirm(in *bufio.Reader, question string) bool {
	fmt.Fprint(os.Stderr, question+" [y/N] ")
	s, _ := in.ReadString('\n')
	return strings.EqualFold(strings.TrimSpace(s), "y")
}

// Raw menus may return CR while cooked console or redirected input may return CRLF.
type consoleInput struct {
	source   io.Reader
	afterCR  bool
	terminal bool
}

func (in *consoleInput) Read(buf []byte) (int, error) {
	for {
		n, err := in.source.Read(buf)
		if in.terminal && runtime.GOOS == "darwin" {
			// Raw Return and a later cooked Return are separate keystrokes on macOS.
			in.afterCR = false
		}
		written := 0
		for _, c := range buf[:n] {
			if in.afterCR && c == '\n' {
				in.afterCR = false
				continue
			}
			in.afterCR = c == '\r'
			if in.afterCR {
				c = '\n'
			}
			buf[written] = c
			written++
		}
		if written != 0 || err != nil || n == 0 {
			return written, err
		}
	}
}

func authChoice(in *bufio.Reader, mode string, saved pairing, interactive bool) (string, error) {
	if mode != "" && mode != "key" && mode != "device" {
		return "", errors.New("认证方式仅支持 key 或 device")
	}
	if saved.Key != "" || saved.Device != "" {
		current := saved.Source
		if current == "" {
			current = "device"
		} // Previously saved associations used device pairing.
		if mode != "" && mode != current {
			return "", errors.New("此目录已有另一种关联，请先执行 undo 再切换")
		}
		return current, nil
	}
	if mode != "" {
		return mode, nil
	}
	return selectAccount(in, interactive)
}

func hiddenKey() ([]byte, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return nil, errors.New("请在交互式终端输入密钥")
	}
	fmt.Fprint(os.Stderr, "粘贴 "+accountOrigin+" 的 API Key 后回车（屏幕隐藏输入），留空取消：")
	key, e := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if e != nil {
		return nil, errors.New("输入已取消")
	}
	return key, nil
}

func importKey(ctx context.Context, r relay, v vault, groupConfirmed bool, read func() ([]byte, error)) (string, []string, error) {
	if !groupConfirmed {
		return "", nil, errors.New("已取消，请在官网确认密钥所属分组")
	}
	input, e := read()
	defer clear(input)
	if e != nil {
		return "", nil, errors.New("已取消或当前终端不能隐藏输入")
	}
	if len(input) == 0 {
		return "", nil, errors.New("操作已取消")
	}
	if len(input) < 8 || len(input) > 512 {
		return "", nil, errors.New("密钥格式无效")
	}
	for _, b := range input {
		if b < 0x21 || b > 0x7e {
			return "", nil, errors.New("密钥格式无效")
		}
	}
	key := string(input)
	models, e := r.models(ctx, key)
	if e != nil {
		return "", nil, fmt.Errorf("密钥验证失败，未保存：%w", e)
	}
	if e = v.save(pairing{Key: key, Source: "key"}); e != nil {
		return "", nil, e
	}
	return key, models, nil
}
func location() (string, string, error) {
	home, e := os.UserHomeDir()
	if e != nil {
		return "", "", e
	}
	dir := os.Getenv("CODEX_HOME")
	if dir == "" {
		dir = filepath.Join(home, ".codex")
	}
	if !filepath.IsAbs(dir) {
		return "", "", errors.New("CODEX_HOME 必须为绝对路径")
	}
	dir = filepath.Clean(dir)
	app, e := os.UserConfigDir()
	if e != nil {
		return "", "", e
	}
	return dir, filepath.Join(app, "AIBJ", "CodexConnect", "data", digest([]byte(dir))[:24]), nil
}
func showCode(code, method string, groupID int) {
	u := pairingURL(method, code, groupID)
	fmt.Fprintln(os.Stderr, pairingHelp(method))
	if group, ok := pairingGroup(groupID); ok {
		fmt.Fprintln(os.Stderr, "本次设备密钥使用"+group.label+"。")
	} else {
		fmt.Fprintln(os.Stderr, "正在继续旧版本发起的配对，本次将使用特惠010。")
	}
	fmt.Fprintf(os.Stderr, "请核对设备码 %s，在浏览器输入末四位并授权。\n%s\n", code, u)
	openPairingPage(u)
}

func showLocalPage(u string) {
	fmt.Fprintf(os.Stderr, "请使用这台电脑的浏览器登录或注册，核对账号和分组后确认授权。完成后回到助手。\n%s\n", u)
	openPairingPage(u)
}

func openPairingPage(u string) {
	if e := openBrowser(u); e != nil {
		fmt.Fprintln(os.Stderr, "请手动打开上方页面。")
	}
}

func openBrowser(u string) error {
	if runtime.GOOS == "darwin" {
		return exec.Command("/usr/bin/open", u).Run()
	}
	return exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", u).Run()
}

const (
	completionURL = "https://aibj.me/codex/complete"
	accountOrigin = relayOrigin
	accountURL    = accountOrigin + "/redeem"
)

func main() {
	e := run()
	if e != nil && !errors.Is(e, errSkipDesktop) {
		fmt.Fprintln(os.Stderr, e)
	}
	if runtime.GOOS == "windows" && len(os.Args) >= 2 && isGUIAction(os.Args[1]) && term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprintln(os.Stderr, "按回车关闭此窗口。")
		bufio.NewReader(os.Stdin).ReadString('\n')
	}
	if errors.Is(e, errSkipDesktop) {
		os.Exit(10)
	}
	if e != nil {
		os.Exit(1)
	}
}

var errSkipDesktop = errors.New("desktop restart skipped")

func isGUIAction(action string) bool {
	switch action {
	case "gui-connect", "gui-test", "gui-undo", "gui-claude-connect", "gui-claude-test", "gui-claude-undo",
		"gui-claude-desktop-connect", "gui-claude-desktop-test", "gui-claude-desktop-undo":
		return true
	}
	return false
}

func run() error {
	if len(os.Args) < 2 {
		return errors.New("使用发布包内的安装脚本，或执行 detect / connect / test / undo")
	}
	action := os.Args[1]
	if action == "download-desktop" || action == "cleanup-desktop" {
		if len(os.Args) != 3 || !filepath.IsAbs(os.Args[2]) {
			return errors.New("请通过安装脚本下载 ChatGPT")
		}
		if action == "cleanup-desktop" {
			if !term.IsTerminal(int(os.Stdin.Fd())) {
				return nil
			}
			return offerInstallerCleanup(context.Background(), os.Args[2])
		}
		_, err := stageDesktopInstaller(context.Background(), os.Args[2], func(_ int, message string) {
			fmt.Fprintln(os.Stderr, message)
		})
		return err
	}
	if action == "account-info" {
		if len(os.Args) != 2 {
			return errors.New("仅用于助手窗口")
		}
		return runAccountInfo(os.Stdout)
	}
	if action == "update-check" || action == "update-apply" {
		return runUpdate(action, os.Args[2:])
	}
	if action == "claude-credential" {
		if len(os.Args) != 3 {
			return errors.New("仅用于 Claude Code 凭据助手")
		}
		return claudeCredential(os.Args[2])
	}
	if isClaudeAction(action) {
		return runClaude(action, os.Args[2:])
	}
	if isClaudeDesktopAction(action) {
		return runClaudeDesktop(action, os.Args[2:])
	}
	if isGUIAction(action) || action == "prepare-desktop" {
		if len(os.Args) != 2 {
			return errors.New("图形助手操作不接受额外参数")
		}
		return runDesktopAction(action)
	}
	if action == "credential" {
		// Refuse an interactive print. The configured helper reads this private pipe.
		st, e := os.Stdout.Stat()
		if e != nil || st.Mode()&os.ModeNamedPipe == 0 || len(os.Args) != 3 {
			return errors.New("仅用于 Codex 凭据管道")
		}
		id := os.Args[2]
		if len(id) != 24 || strings.Trim(id, "0123456789abcdef") != "" {
			return errors.New("凭据标识无效")
		}
		p, e := (osVault{account: id}).load()
		if e != nil {
			return e
		}
		if p.Key == "" || p.Device != "" {
			return errors.New("本机尚未完成配对")
		}
		fmt.Fprintln(os.Stdout, p.Key)
		return nil
	}
	wrapperConnect := action == "connect-wrapper"
	if wrapperConnect {
		action = "connect"
	}
	if action != "connect" && action != "undo" && action != "test" && action != "detect" {
		return errors.New("未知操作")
	}
	fs := flag.NewFlagSet(action, flag.ContinueOnError)
	model := fs.String("model", "", "当前密钥可使用的模型")
	auth := fs.String("auth", "", "接入方式 key 或 device")
	group := fs.String("group", "", "设备密钥分组 stable020、stable015 或 discount010")
	yes := fs.Bool("yes", false, "自动应用模型和网关配置，完成后需手动重启 ChatGPT 客户端")
	probe := fs.Bool("probe", false, "单独同意发送一次可能计费的模型测试")
	deviceCode := fs.Bool("device-code", false, "使用传统设备码授权")
	reconfigure := fs.Bool("reconfigure", false, "显式重新配置当前设备")
	if e := fs.Parse(os.Args[2:]); e != nil {
		return e
	}
	if fs.NArg() != 0 {
		return errors.New("存在无法识别的参数")
	}
	requestedGroup, e := groupArgument(*group)
	if e != nil {
		return e
	}
	dir, work, e := location()
	if e != nil {
		return e
	}
	config := filepath.Join(dir, "config.toml")
	state := filepath.Join(work, "undo.json")
	v := osVault{filepath.Base(work)}
	in := bufio.NewReader(&consoleInput{source: os.Stdin, terminal: term.IsTerminal(int(os.Stdin.Fd()))})
	r := relay{relayOrigin, &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	options := setupOptions{model: *model, auth: *auth, group: requestedGroup, yes: *yes, probe: *probe, deviceCode: *deviceCode,
		interactive: term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd())), askSavedAccount: true, openBrowser: openBrowser,
		askRestart: askDesktopRestart, restart: restartDesktop, checkDesktop: requireOfficialDesktop,
		reconfigure: *reconfigure, wrapper: wrapperConnect}
	return setupGateway(context.Background(), action, config, state, options, in, r, v)
}

type setupOptions struct {
	reconfigure, wrapper                bool
	checkDesktop                        func() error
	model, auth                         string
	group                               int
	yes, probe, interactive, deviceCode bool
	askSavedAccount                     bool // Offer to switch accounts when a key is saved.
	openBrowser                         func(string) error
	askRestart                          func(string) (bool, error)
	restart                             func() error
}

const restartQuestion = "需要重启 ChatGPT 客户端，配置才能生效。是否现在重启？\n\n重启会强制退出 ChatGPT，未保存的内容可能会丢失。请先保存正在进行的任务。"

func offerDesktopRestart(options setupOptions, in *bufio.Reader) {
	// A previous setup confirmation never authorizes force-quitting a running app.
	now := false
	if options.interactive && !options.yes {
		var err error
		now, err = options.askRestart(restartQuestion)
		if err != nil {
			now = confirm(in, restartQuestion)
		}
	}
	if now {
		fmt.Fprintln(os.Stderr, "正在重启 ChatGPT 客户端…")
		err := options.restart()
		if err == nil {
			fmt.Fprintln(os.Stderr, "ChatGPT 客户端已启动，请新建 Codex 对话。")
			return
		}
		fmt.Fprintln(os.Stderr, "未能自动重启 ChatGPT 客户端：", err)
	}
	fmt.Fprintln(os.Stderr, "配置已保存。请完全退出并重新打开 ChatGPT 客户端，配置才能生效。")
}

// Decide before taking the setup lock, changing files or contacting the relay.
func preflight(action string, a assessment, options setupOptions) (bool, error) {
	switch action {
	case "detect":
		status := a.status
		if options.reconfigure && a.canConnect(true) {
			status = ready
		}
		if a.status != ready {
			fmt.Fprintln(os.Stderr, a.message())
		}
		fmt.Fprintln(os.Stdout, status)
		return false, nil
	case "test":
		if a.status != configured {
			return false, errors.New(a.message() + "\n未发送测试请求。" + desktopCheck)
		}
		fmt.Fprintln(os.Stderr, a.message())
		return true, nil
	case "connect":
		if !a.canConnect(options.reconfigure) {
			if a.status != configured {
				return false, errors.New(a.message())
			}
			fmt.Fprintln(os.Stderr, a.message(), desktopCheck)
			fmt.Fprintln(os.Stderr, "我的账户与余额兑换："+accountURL)
			if options.wrapper {
				return false, errSkipDesktop
			}
			return false, nil
		}
		if options.checkDesktop != nil {
			if err := options.checkDesktop(); err != nil {
				return false, err
			}
		}
		if a.status != ready {
			fmt.Fprintln(os.Stderr, a.detail, "将备份并切换到助手提供方，原登录凭据不变。")
		}
		return true, nil
	default:
		return false, errors.New("未知操作")
	}
}

func setupGateway(ctx context.Context, action, config, state string, options setupOptions, in *bufio.Reader, relay relay, v vault) error {
	var snapshot configSnapshot
	var e error
	if action != "undo" {
		snapshot, e = readSnapshot(config, state)
		if e != nil {
			return e
		}
		a, err := snapshot.assess(config, v)
		if err != nil {
			return err
		}
		if proceed, err := preflight(action, a, options); !proceed || err != nil {
			return err
		}
	}
	work := filepath.Dir(state)
	if e = os.MkdirAll(work, 0700); e != nil {
		return e
	}
	lock := flock.New(filepath.Join(work, "setup.lock"))
	ok, e := lock.TryLock()
	if e != nil {
		return e
	}
	if !ok {
		return errors.New("另一个安装器正在操作此关联")
	}
	defer lock.Unlock()
	if action == "undo" {
		if !confirm(in, "恢复原配置并从本机移除本助手关联？原登录凭据将保留，服务端密钥需在账户中撤销。") {
			return errors.New("操作已取消")
		}
		if e = undoConfig(config, state); e != nil {
			return e
		}
		return v.clear()
	}
	if e = snapshot.checkCurrent(config, state); e != nil {
		return e
	}
	previous, e := configModel(snapshot.src)
	if e != nil {
		return e
	}
	if action == "test" && options.model != "" && options.model != previous {
		return errors.New("请测试当前配置的模型，或先重新配置")
	}
	if action == "connect" {
		fmt.Fprintln(os.Stderr, "新 Codex 对话的模型请求和发送的代码上下文将交给 "+relayHost+"，费用由使用的密钥及其分组决定。")
		fmt.Fprintln(os.Stderr, "授权后，助手会免费读取可用模型清单，备份现有配置并自动应用推荐模型及 AIBJ 网关。发送可能计费的连接测试需要另行同意。")
		if !options.yes && !confirm(in, "同意备份并应用上述配置？") {
			return errors.New("操作已取消")
		}
	}
	var key string
	var models []string
	saved, e := v.load()
	if e != nil {
		return e
	}
	if action == "connect" {
		key, models, e = obtainKey(ctx, "Codex", options, in, relay, v, saved, func() (int, error) {
			return resolveDeviceGroup(saved, options.group, func() (int, error) {
				return selectDeviceGroup(in, options.interactive && !options.yes)
			})
		})
		if e != nil {
			return e
		}
	} else {
		if saved.Key == "" || saved.Device != "" {
			return errors.New("授权尚未完成，请再次运行接入流程")
		}
		key = saved.Key
	}
	if models == nil {
		fmt.Fprintln(os.Stderr, "正在检查密钥可用的模型…")
		models, e = relay.models(ctx, key)
	}
	if e != nil {
		return fmt.Errorf("模型清单读取失败，已保留本机关联: %w", e)
	}
	selected := options.model
	if selected == "" {
		if action == "test" || slices.Contains(models, previous) {
			selected = previous
		} else {
			selected = models[0]
		}
	}
	if !slices.Contains(models, selected) {
		return errors.New("指定模型不在此 key 的可用清单中")
	}
	if action == "connect" {
		helper, e := os.Executable()
		if e != nil {
			return e
		}
		if issue := helperIssue(helper); issue != "" {
			return errors.New(issue)
		}
		if e = os.MkdirAll(filepath.Dir(config), 0700); e != nil {
			return e
		}
		if e = snapshot.apply(config, state, selected, helper); e != nil {
			return fmt.Errorf("配置写入失败，已保留授权。重新运行接入即可继续：%w", e)
		}
		if e = verifyAppliedConfig(config, state, selected, helper); e != nil {
			return fmt.Errorf("配置回读失败，已保留授权，需检查配置后重试：%w", e)
		}
		fmt.Fprintf(os.Stderr, "已写入并回读 Codex 用户配置。提供方 %s，模型 %s，网关 %s。%s\n", providerID, selected, relayBaseURL, localOnly)
		fmt.Fprintln(os.Stderr, "配置完成："+completionURL)
		fmt.Fprintln(os.Stderr, "我的账户与余额兑换："+accountURL)
		fmt.Fprintln(os.Stderr, "用注册时的邮箱和密码登录账户。需要充值时，点击「购买兑换码」，购买后回到账户页面，输入兑换码并点击「兑换」。")
		if options.interactive && !options.yes {
			if e := options.openBrowser(completionURL); e != nil {
				fmt.Fprintln(os.Stderr, "浏览器未能自动打开，请手动打开上方接入完成页。")
			}
		}
		offerDesktopRestart(options, in)
	}
	if !options.probe && (options.yes || !confirm(in, "发送一次极短的流式请求检测模型连接？可能产生少量费用。")) {
		fmt.Fprintln(os.Stderr, "已跳过可能计费的模型测试。")
		return nil
	}
	// The restart and probe prompts can stay open while the user edits the file.
	if e = snapshot.checkCurrent(config, state); e != nil {
		return fmt.Errorf("未发送测试请求，%w", e)
	}
	if e = relay.probe(ctx, key, selected); e != nil {
		return fmt.Errorf("模型探测失败，已保留本机关联，可运行 test 重试: %w", e)
	}
	fmt.Fprintf(os.Stderr, "助手直连网关的 %s 流式请求已验证，桌面端尚未验证。%s\n", selected, desktopCheck)
	return nil
}

// obtainKey reuses a saved key or runs the selected account flow. chooseGroup
// is only called for device pairing; an API key keeps its existing group.
func obtainKey(ctx context.Context, product string, options setupOptions, in *bufio.Reader, relay relay, v vault, saved pairing, chooseGroup func() (int, error)) (string, []string, error) {
	if saved.Key != "" && saved.Device == "" && options.askSavedAccount && options.interactive && !options.yes && options.auth == "" {
		if saved.Email == "" {
			// Older helpers did not record the account; ask the relay once.
			if info, err := relay.account(ctx, saved.Key); err == nil && info.Email != "" {
				saved.Email = info.Email
				_ = v.save(saved)
			}
		}
		reuse, err := chooseSavedAccount(in, saved, product)
		if err != nil {
			return "", nil, err
		}
		if !reuse {
			// Only this computer forgets the key; it stays valid on the account.
			if err := v.clear(); err != nil {
				return "", nil, err
			}
			saved = pairing{}
		}
	}
	method, e := authChoice(in, options.auth, saved, options.interactive)
	if e != nil {
		return "", nil, e
	}
	var groupID int
	if method != "key" {
		if groupID, e = chooseGroup(); e != nil {
			return "", nil, e
		}
	}
	var key string
	var models []string
	switch {
	case saved.Key != "" && saved.Device == "":
		fmt.Fprintln(os.Stderr, "继续用"+savedAccountLabel(saved)+"配置 "+product+"。")
		key = saved.Key
	case method == "key":
		fmt.Fprintln(os.Stderr, "已有 API Key 会沿用原分组。请在 "+accountOrigin+" 的「API 密钥」核对这把密钥的分组。")
		groupOK := confirm(in, "使用这把密钥及其现有分组？")
		key, models, e = importKey(ctx, relay, v, groupOK, hiddenKey)
	default:
		showLegacy := func(code string, group int) { showCode(code, method, group) }
		wait := func(ctx context.Context, d time.Duration) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
				return nil
			}
		}
		if options.deviceCode && saved.Device == "" {
			key, e = relay.pair(ctx, v, groupID, showLegacy, wait)
		} else {
			fallback := func(reason error) bool {
				fmt.Fprintln(os.Stderr, reason)
				return options.interactive && confirm(in, "改用传统设备码授权？")
			}
			key, e = relay.pairWithBrowser(ctx, v, method, groupID, showLocalPage, showLegacy, fallback, wait)
		}
		if errors.Is(e, httpStatus(404)) {
			return "", nil, errors.New("官网暂未开放设备配对。请在 " + accountOrigin + " 登录或注册，在「API 密钥」中选择所需分组并创建密钥，或使用已有密钥。重新运行助手后选择「我已有 API Key」")
		}
	}
	if e != nil {
		return "", nil, fmt.Errorf("授权未完成，可重试相同入口: %w", e)
	}
	return key, models, nil
}
