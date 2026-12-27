package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"

	"golang.org/x/term"
)

var accountOptions = [...]struct{ label, method string }{
	{"已经有 AI比价账号，去登录", "login"},
	{"还没有账号，去注册", "register"},
	{"我已有 API Key", "key"},
}

const defaultAccountOption = 1 // Registration, displayed as option 2.

var errMenuCanceled = errors.New("已退出。稍后可以重新运行助手，选择登录、注册或导入已有 API Key")

func selectAccount(in *bufio.Reader, interactive bool) (string, error) {
	fmt.Fprintln(os.Stderr, "选择如何接入 AI比价")
	for i, opt := range accountOptions {
		fmt.Fprintf(os.Stderr, "  %d. %s\n", i+1, opt.label)
	}
	if interactive {
		fd := int(os.Stdin.Fd())
		if state, err := term.MakeRaw(fd); err == nil {
			defer term.Restore(fd, state)
			return accountKeys(in, os.Stderr)
		}
	}
	for {
		fmt.Fprint(os.Stderr, "输入 1、2 或 3 后回车，直接回车选择注册，Q 退出：")
		line, err := in.ReadString('\n')
		if err != nil && len(line) == 0 {
			return "", errMenuCanceled
		}
		switch s := strings.TrimSpace(line); s {
		case "":
			return accountOptions[defaultAccountOption].method, nil
		case "1", "2", "3":
			return accountOptions[s[0]-'1'].method, nil
		case "q", "Q", "0":
			return "", errMenuCanceled
		}
	}
}

func accountKeys(in *bufio.Reader, out io.Writer) (string, error) {
	labels := []string{accountOptions[0].label, accountOptions[1].label, accountOptions[2].label}
	selected, err := menuKeys(in, out, labels, defaultAccountOption)
	if err != nil {
		return "", err
	}
	return accountOptions[selected].method, nil
}

func menuKeys(in *bufio.Reader, out io.Writer, labels []string, selected int) (int, error) {
	fmt.Fprint(out, "上下方向键或数字选择，回车确认，Q 退出。\r\n")
	render := func() {
		fmt.Fprintf(out, "\r> %d. %s            ", selected+1, labels[selected])
	}
	render()
	defer fmt.Fprint(out, "\r\n")
	for {
		b, err := in.ReadByte()
		if err != nil {
			return 0, errMenuCanceled
		}
		switch b {
		case '\r', '\n':
			return selected, nil
		case 'q', 'Q', '0', 3, 4:
			return 0, errMenuCanceled
		case '1', '2', '3':
			selected = int(b - '1')
		case 0x1b:
			// Arrow keys send ESC [ A/B, or ESC O A/B in application mode.
			prefix, err := in.ReadByte()
			if err != nil || (prefix != '[' && prefix != 'O') {
				return 0, errMenuCanceled
			}
			dir, err := in.ReadByte()
			if err != nil {
				return 0, errMenuCanceled
			}
			switch dir {
			case 'A':
				selected = max(0, selected-1)
			case 'B':
				selected = min(len(labels)-1, selected+1)
			default:
				continue
			}
		default:
			continue
		}
		render()
	}
}

type deviceGroup struct {
	id          int
	slug, label string
}

var deviceGroups = [...]deviceGroup{
	{12, "stable020", "稳定020（推荐分组）"},
	{11, "stable015", "稳定015（均衡分组）"},
	{9, "discount010", "特惠010（可能会断货）"},
}

func groupForID(id int) (deviceGroup, bool) {
	for _, group := range deviceGroups {
		if group.id == id {
			return group, true
		}
	}
	return deviceGroup{}, false
}

// pairingGroup also accepts the Claude Code group, which is not offered for Codex.
func pairingGroup(id int) (deviceGroup, bool) {
	if id == claudeGroupID {
		return deviceGroup{claudeGroupID, "claude", claudeGroupLabel}, true
	}
	return groupForID(id)
}

func groupArgument(slug string) (int, error) {
	if slug == "" {
		return 0, nil
	}
	for _, group := range deviceGroups {
		if group.slug == strings.ToLower(slug) {
			return group.id, nil
		}
	}
	return 0, errors.New("分组参数可用 stable020、stable015 或 discount010")
}

func resolveDeviceGroup(saved pairing, requested int, choose func() (int, error)) (int, error) {
	if saved.Device != "" || saved.Key != "" {
		expected := saved.Group
		if expected == 0 {
			expected = 9 // Released helpers before group selection always paired in this group.
		}
		group, ok := groupForID(expected)
		if !ok {
			return 0, errors.New("已保存的配对分组无效")
		}
		if requested != 0 && requested != expected {
			return 0, fmt.Errorf("已保存的设备关联使用%s，请沿用该分组或先执行 undo 再重新接入", group.label)
		}
		return saved.Group, nil
	}
	if requested != 0 {
		return requested, nil
	}
	return choose()
}

func selectDeviceGroup(in *bufio.Reader, interactive bool) (int, error) {
	if !interactive {
		return deviceGroups[0].id, nil
	}
	fmt.Fprintln(os.Stderr, "选择这台设备的 API Key 分组")
	labels := make([]string, len(deviceGroups))
	for i, group := range deviceGroups {
		labels[i] = group.label
		fmt.Fprintf(os.Stderr, "  %d. %s\n", i+1, group.label)
	}
	fd := int(os.Stdin.Fd())
	if state, err := term.MakeRaw(fd); err == nil {
		defer term.Restore(fd, state)
		selected, err := menuKeys(in, os.Stderr, labels, 0)
		if err != nil {
			return 0, err
		}
		return deviceGroups[selected].id, nil
	}
	for {
		fmt.Fprint(os.Stderr, "输入 1、2 或 3，直接回车选择稳定020，Q 退出：")
		line, err := in.ReadString('\n')
		if err != nil && len(line) == 0 {
			return 0, errMenuCanceled
		}
		switch s := strings.TrimSpace(line); s {
		case "":
			return deviceGroups[0].id, nil
		case "1", "2", "3":
			return deviceGroups[s[0]-'1'].id, nil
		case "q", "Q", "0":
			return 0, errMenuCanceled
		}
	}
}

func pairingURL(method, code string, group int) string {
	u, _ := url.Parse(accountOrigin + "/codex/connect")
	query := u.Query()
	if group != 0 {
		query.Set("groups", "1")
		query.Set("group", strconv.Itoa(group))
	}
	if method == "login" || method == "register" {
		query.Set("intent", method)
	}
	u.RawQuery = query.Encode()
	u.Fragment = code
	return u.String()
}

func pairingHelp(method string) string {
	switch method {
	case "login":
		return "请在浏览器中登录 AI比价。如果出现设备授权页上的「登录」按钮，请点击继续。若已登录，请核对页面显示的账号。"
	case "register":
		return "请在浏览器中注册 AI比价并完成邮箱验证。如果出现设备授权页上的「注册」按钮，请点击继续。若当前显示其他账号，请先退出该账号，再重新打开下方地址。"
	default:
		return "浏览器会打开 AI比价设备授权页。登录已有账号或注册并验证邮箱，然后回到设备授权页。"
	}
}

// savedAccountLabel names a saved authorization for prompts.
func savedAccountLabel(p pairing) string {
	if p.Email != "" {
		return "本机已保存的 AI比价账户（" + p.Email + "）"
	}
	return "本机已保存的 AI比价账户授权"
}

// chooseSavedAccount asks whether to keep the saved authorization or sign in
// with another account. It returns true to keep it.
func chooseSavedAccount(in *bufio.Reader, p pairing, product string) (bool, error) {
	labels := []string{"继续使用这个账户（推荐）", "登录或注册其他账户"}
	fmt.Fprintln(os.Stderr, "找到"+savedAccountLabel(p)+"，可直接用于 "+product+"。")
	for i, l := range labels {
		fmt.Fprintf(os.Stderr, "  %d. %s\n", i+1, l)
	}
	fd := int(os.Stdin.Fd())
	if term.IsTerminal(fd) {
		if state, err := term.MakeRaw(fd); err == nil {
			selected, err := menuKeys(in, os.Stderr, labels, 0)
			term.Restore(fd, state)
			if err != nil {
				return false, err
			}
			return selected == 0, nil
		}
	}
	for {
		fmt.Fprint(os.Stderr, "输入 1 或 2，直接回车继续使用，Q 退出：")
		line, err := in.ReadString('\n')
		if err != nil && len(line) == 0 {
			return false, errMenuCanceled
		}
		switch s := strings.TrimSpace(line); s {
		case "", "1":
			return true, nil
		case "2":
			return false, nil
		case "q", "Q", "0":
			return false, errMenuCanceled
		}
	}
}

// maskedEmail keeps only a value that already looks masked, such as
// ab***@qq.com, so a full address is never stored or shown by accident.
func maskedEmail(s string) string {
	s = strings.TrimSpace(s)
	local, domain, ok := strings.Cut(s, "@")
	if !ok || len(s) > 128 || !strings.Contains(local, "*") || strings.Count(local, "*") < 3 || len([]rune(strings.ReplaceAll(local, "*", ""))) > 2 ||
		domain == "" || strings.ContainsAny(s, " \t\r\n<>\"'") {
		return ""
	}
	return s
}
