package main

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
)

// These are local preflight results shared by the CLI and the platform installers.
// Even configured says nothing about a running desktop process or a model request.
type routeStatus string

const (
	ready      routeStatus = "ready"
	manual     routeStatus = "manual"
	configured routeStatus = "configured"
	repair     routeStatus = "repair"
	conflict   routeStatus = "conflict"
)

type assessment struct {
	status routeStatus
	detail string
}

const (
	localOnly    = "仅检查用户配置，无法确认桌面端实际选用的提供方，尚未验证模型请求。"
	repairHelp   = "如需改用或修复助手，请在「安装并配置」中确认，或在解压目录运行 Windows 的 .\\install-windows.cmd -Reconfigure 或 macOS 的 ./install-macos.command -reconfigure。"
	desktopCheck = "请完全退出并重启 ChatGPT，进入 Codex，选择项目并新建对话，核对提供方和模型。如已有请求，请到 " + accountOrigin + " 用量记录核对请求时间、分组和模型。"
)

func (a assessment) message() string {
	msg := a.detail + " " + localOnly
	if a.status == manual || a.status == repair {
		msg += "\n" + repairHelp
	}
	return msg
}

func (a assessment) canConnect(reconfigure bool) bool {
	return a.status == ready || reconfigure && (a.status == configured || a.status == manual || a.status == repair)
}

func pointsToRelay(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Hostname(), relayHost) || u.User != nil ||
		(u.Port() != "" && u.Port() != "443") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	return strings.TrimSuffix(u.EscapedPath(), "/") == "/v1"
}

// Look up TOML keys exactly. In particular, a differently cased key must not
// satisfy a required field, and even an empty competing auth field matters.
type table = map[string]any

func subtable(parent table, key string) table {
	t, _ := parent[key].(table)
	return t
}

func field(t table, key string) string {
	s, _ := t[key].(string)
	return s
}

func selectedProvider(root table) string {
	id := field(root, "model_provider")
	if id == "" {
		return "openai"
	}
	return id
}

// Older clients can merge a selected profile over the user file. Do not
// silently replace that profile or infer agreement from matching URLs.
func profileConflict(root table, id string) bool {
	if root["profile"] == nil {
		return false
	}
	name := field(root, "profile")
	selected := subtable(subtable(root, "profiles"), name)
	if name == "" || selected == nil {
		return true
	}
	if selected["model_provider"] != nil && selected["model_provider"] != id {
		return true
	}
	if id == "openai" && selected["openai_base_url"] != nil {
		endpoint, ok := selected["openai_base_url"].(string)
		if !ok || root["openai_base_url"] != endpoint {
			return true
		}
	}
	providers := subtable(selected, "model_providers")
	return selected["model_providers"] != nil && (providers == nil || providers[id] != nil)
}

const profileHelp = "当前选用的 profile 会覆盖提供方或认证。确认后会取消选用该 profile（profile 本身保留）并切换到助手提供方，原配置已在撤销记录中备份。"
const duplicateHelp = "已有旧的 aibj-connect 提供方定义。确认后会用助手的定义替换它，原配置已在撤销记录中备份。"
const divergedHelp = "配置在上次接入后被修改或删除过。确认后会先备份当前配置和旧的撤销记录，再重新接入。"

func providerIssue(root table, helper, account string) string {
	p := subtable(subtable(root, "model_providers"), providerID)
	if root["model_provider"] != providerID || !validModel.MatchString(field(root, "model")) ||
		p["name"] != "AIBJ" || p["base_url"] != relayBaseURL || p["wire_api"] != "responses" {
		return "提供方、模型、网关或协议与助手配置不符。"
	}
	if p["requires_openai_auth"] != nil && p["requires_openai_auth"] != false {
		return "提供方启用了不兼容的 OpenAI 认证。"
	}
	for _, key := range []string{"env_key", "experimental_bearer_token", "gateway_oauth", "http_headers", "env_http_headers", "query_params"} {
		if p[key] != nil {
			return "提供方含其他认证或请求覆盖设置。"
		}
	}
	auth := subtable(p, "auth")
	if helper == "" || !samePath(field(auth, "command"), helper) {
		return "凭据助手命令不匹配。"
	}
	args, _ := auth["args"].([]any)
	if len(args) != 2 || args[0] != "credential" || args[1] != account ||
		auth["timeout_ms"] != helperTimeoutMS || auth["refresh_interval_ms"] != helperRefreshMS || len(auth) != 4 {
		return "凭据助手参数与当前配置目录不匹配。"
	}
	return ""
}

// Only inspect our own executable or the known installation path. Never run
// the configured command, or even stat an arbitrary path supplied by TOML.
func helperIssue(command string) string {
	exe, err := os.Executable()
	if err != nil || !filepath.IsAbs(command) {
		return "凭据助手路径无效。"
	}
	path := exe
	if !samePath(command, exe) {
		path, err = installedHelperPath()
		if err != nil || !samePath(command, path) {
			return "凭据助手不在当前安装位置。"
		}
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || (runtime.GOOS != "windows" && info.Mode()&0111 == 0) {
		return "凭据助手缺失或不可执行。"
	}
	if path != exe {
		// A package may be newer than the installed helper. Ask before replacing it.
		source, err := os.Stat(exe)
		if err != nil || source.Size() != info.Size() {
			return "已安装的凭据助手与当前版本不一致。"
		}
		a, errA := installerDigest(exe)
		b, errB := installerDigest(path)
		if errA != nil || errB != nil || a != b {
			return "无法确认已安装的凭据助手与当前版本一致。"
		}
	}
	return ""
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.FromSlash(a), filepath.FromSlash(b))
	}
	return a == b
}

func (s configSnapshot) assess(config string, v vault) (assessment, error) {
	var root table
	if toml.Unmarshal(s.src, &root) != nil {
		return assessment{}, errors.New("现有 config.toml 无法解析，请检查用户配置")
	}
	if s.diverged() {
		return assessment{repair, divergedHelp}, nil
	}
	base := s.original()
	id := selectedProvider(root)
	if profileConflict(root, id) {
		return assessment{repair, profileHelp}, nil
	}
	// Check the file we would start from on repair, including providers or
	// profiles that would become active only after switching model_provider.
	original := root
	if s.found {
		original = nil
		if toml.Unmarshal(base, &original) != nil {
			return assessment{conflict, "无法解析备份，请先人工核对撤销记录。"}, nil
		}
	}
	for _, key := range []string{"model", "model_provider", "openai_base_url"} {
		if _, ok := original[key].(string); original[key] != nil && !ok {
			return assessment{conflict, "已有模型或提供方字段格式异常，请检查 config.toml 后重试。"}, nil
		}
	}
	if original["model_providers"] != nil && subtable(original, "model_providers") == nil {
		return assessment{conflict, "提供方列表格式异常，请检查 config.toml 后重试。"}, nil
	}
	if subtable(original, "model_providers")[providerID] != nil && !s.found {
		return assessment{repair, duplicateHelp}, nil
	}
	if profileConflict(original, providerID) {
		return assessment{repair, profileHelp}, nil
	}

	provider := subtable(subtable(root, "model_providers"), id)
	if !s.found {
		if id == providerID {
			return assessment{repair, "已选中 aibj-connect，但缺少提供方定义。"}, nil
		}
		endpoint := field(provider, "base_url")
		if id == "openai" {
			endpoint = field(root, "openai_base_url")
		}
		if pointsToRelay(endpoint) {
			selected := "第三方提供方"
			if id == "openai" {
				selected = "内置 openai 提供方（openai_base_url）"
			}
			return assessment{manual, "仅地址指向 AIBJ，当前使用" + selected + "，认证由原配置管理。已保留原设置。"}, nil
		}
		return assessment{ready, "当前用户配置未选用 AIBJ 助手。"}, nil
	}
	if !s.exists || digest(s.src) != s.record.After {
		return assessment{repair, "上次配置未完成，原备份已保留。"}, nil
	}
	command := field(subtable(provider, "auth"), "command")
	if issue := providerIssue(root, command, accountFor(config)); issue != "" {
		return assessment{repair, issue}, nil
	}
	if issue := helperIssue(command); issue != "" {
		return assessment{repair, issue}, nil
	}
	saved, err := v.load()
	if err != nil {
		return assessment{conflict, "无法读取本机关联，请解锁系统凭据库并重试。"}, nil
	}
	if saved.Device != "" || saved.Key == "" {
		return assessment{repair, "本机授权缺失或尚未完成。"}, nil
	}
	if len(saved.Key) < 8 || len(saved.Key) > 512 ||
		strings.IndexFunc(saved.Key, func(c rune) bool { return c < 33 || c > 126 }) >= 0 {
		return assessment{conflict, "本机关联格式异常。请先核对助手授权，原关联已保留。"}, nil
	}
	return assessment{configured, "用户配置已选中 aibj-connect，助手配置完整。"}, nil
}
