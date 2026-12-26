package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Claude Code reads its gateway from the user settings file. The helper only
// owns the keys listed in its undo record and restores each one separately,
// because Claude Code itself rewrites this file (for example after /model).
const (
	claudeGroupID    = 18
	claudeGroupLabel = "正价Kiro-Claude"
	claudeHelperArg  = "claude-credential"
)

// Provider switches and static credentials outrank apiKeyHelper.
var claudeCompeting = []string{
	"ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX",
	"CLAUDE_CODE_USE_FOUNDRY", "CLAUDE_CODE_USE_ANTHROPIC_AWS", "CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD", "CLAUDE_CODE_USE_MANTLE",
}

type claudeValue struct {
	Present bool            `json:",omitempty"`
	Value   json.RawMessage `json:",omitempty"`
}

type claudeJournal struct {
	Existed             bool
	Before, BeforeEnv   map[string]claudeValue
	Applied, AppliedEnv map[string]claudeValue
}

type claudePaths struct {
	dir, settings, work, account string
}

func (p claudePaths) journal() string { return filepath.Join(p.work, "undo.json") }

func claudeLocation() (claudePaths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return claudePaths{}, err
	}
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		dir = filepath.Join(home, ".claude")
	}
	if !filepath.IsAbs(dir) {
		return claudePaths{}, errors.New("CLAUDE_CONFIG_DIR 必须为绝对路径")
	}
	dir = filepath.Clean(dir)
	app, err := os.UserConfigDir()
	if err != nil {
		return claudePaths{}, err
	}
	id := digest([]byte(dir))[:24]
	return claudePaths{dir, filepath.Join(dir, "settings.json"), filepath.Join(app, "AIBJ", "CodexConnect", "data", "claude-"+id), id}, nil
}

func claudeVault(account string) osVault { return osVault{account: "claude-" + account} }

// Claude Code runs the helper through /bin/sh on macOS and cmd on Windows.
func claudeHelperCommand(helper, account string) (string, error) {
	if !filepath.IsAbs(helper) {
		return "", errors.New("凭据助手路径无效")
	}
	if runtime.GOOS == "windows" {
		if strings.ContainsAny(helper, "\"%") {
			return "", errors.New("凭据助手路径含有 cmd 无法安全引用的字符")
		}
		return `"` + helper + `" ` + claudeHelperArg + " " + account, nil
	}
	return "'" + strings.ReplaceAll(helper, "'", `'\''`) + "' " + claudeHelperArg + " " + account, nil
}

// Use the newest model of each family the key can reach for Claude Code's aliases.
func claudeAliases(models []string) map[string]string {
	aliases := map[string]string{}
	for _, family := range []string{"opus", "sonnet", "haiku"} {
		var best string
		for _, id := range models {
			lower := strings.ToLower(id)
			if strings.Contains(lower, "claude") && strings.Contains(lower, family) && (best == "" || newerModel(id, best)) {
				best = id
			}
		}
		if best != "" {
			aliases["ANTHROPIC_DEFAULT_"+strings.ToUpper(family)+"_MODEL"] = best
		}
	}
	return aliases
}

// Compare the version numbers in two model IDs, ignoring date stamps.
func newerModel(a, b string) bool {
	numbers := func(id string) []int {
		var out []int
		for _, part := range strings.FieldsFunc(id, func(r rune) bool { return r < '0' || r > '9' }) {
			if n, err := strconv.Atoi(part); err == nil && len(part) < 8 {
				out = append(out, n)
			}
		}
		return out
	}
	if c := slices.Compare(numbers(a), numbers(b)); c != 0 {
		return c > 0
	}
	return len(a) < len(b) // Prefer an undated alias over a dated snapshot.
}

func claudeEnv(models []string) map[string]string {
	env := claudeAliases(models)
	env["ANTHROPIC_BASE_URL"] = relayOrigin
	// Anthropic's update and telemetry hosts are often unreachable from
	// mainland China. Updates come from rerunning this helper instead.
	env["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] = "1"
	env["CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY"] = "1"
	return env
}

type claudeSettings struct {
	src    []byte
	exists bool
	root   jsonObject
	env    jsonObject
}

func readClaudeSettings(path string) (claudeSettings, error) {
	src, exists, err := readOptional(path)
	if err != nil {
		return claudeSettings{}, err
	}
	root, err := parseObject(src)
	if err != nil {
		return claudeSettings{}, errors.New("Claude Code 设置文件无法解析：" + err.Error())
	}
	s := claudeSettings{src: src, exists: exists, root: root}
	if raw, ok := root.get("env"); ok {
		if s.env, err = parseObject(raw); err != nil {
			return claudeSettings{}, errors.New("Claude Code 设置中的 env 不是对象")
		}
	}
	return s, nil
}

func (s claudeSettings) value(key string) claudeValue {
	v, ok := s.root.get(key)
	return claudeValue{ok, v}
}

func (s claudeSettings) envValue(key string) claudeValue {
	v, ok := s.env.get(key)
	return claudeValue{ok, v}
}

func (s claudeSettings) envString(key string) string {
	var out string
	if v, ok := s.env.get(key); ok {
		_ = json.Unmarshal(v, &out)
	}
	return out
}

func loadClaudeJournal(path string) (claudeJournal, bool, error) {
	var j claudeJournal
	b, found, err := readOptional(path)
	if !found || err != nil {
		return j, found, err
	}
	if json.Unmarshal(b, &j) != nil || j.Applied == nil || j.AppliedEnv == nil {
		return j, true, errors.New("Claude Code 撤销记录损坏")
	}
	return j, true, nil
}

func sameValue(a, b claudeValue) bool {
	return a.Present == b.Present && (!a.Present || sameJSON(a.Value, b.Value))
}

// Statuses match the Codex detection: configured needs no change, repair and
// manual need consent, and conflict is never overwritten.
func assessClaude(s claudeSettings, j claudeJournal, found bool, command string, v vault) assessment {
	foreign := []string{}
	for _, key := range claudeCompeting {
		if s.envValue(key).Present {
			foreign = append(foreign, key)
		}
	}
	if !found {
		if s.value("apiKeyHelper").Present {
			foreign = append(foreign, "apiKeyHelper")
		}
		if s.envValue("ANTHROPIC_BASE_URL").Present {
			foreign = append(foreign, "ANTHROPIC_BASE_URL")
		}
		if len(foreign) != 0 {
			return assessment{manual, "Claude Code 已有其他提供方或凭据设置（" + strings.Join(foreign, "、") + "）。确认后将备份并替换这些项。"}
		}
		return assessment{ready, "Claude Code 尚未接入 AIBJ。"}
	}
	if len(foreign) != 0 {
		return assessment{repair, "Claude Code 设置中出现了会覆盖助手凭据的项（" + strings.Join(foreign, "、") + "）。"}
	}
	var helper string
	if raw, ok := s.root.get("apiKeyHelper"); ok {
		_ = json.Unmarshal(raw, &helper)
	}
	if helper != command || s.envString("ANTHROPIC_BASE_URL") != relayOrigin {
		return assessment{repair, "Claude Code 的凭据助手或网关地址与助手配置不符。"}
	}
	saved, err := v.load()
	if err != nil {
		return assessment{conflict, "无法读取本机关联，请解锁系统凭据库并重试。"}
	}
	if saved.Key == "" || saved.Device != "" {
		return assessment{repair, "Claude Code 的本机授权缺失或尚未完成。"}
	}
	return assessment{configured, "Claude Code 已使用 AIBJ 网关和凭据助手。"}
}

// applyClaude records each changed key's first prior value, writes the undo
// record, then writes the settings. Rerunning keeps the original prior values.
func applyClaude(p claudePaths, s claudeSettings, j claudeJournal, found bool, command string, env map[string]string) (claudeJournal, error) {
	if !found {
		j = claudeJournal{Existed: s.exists, Before: map[string]claudeValue{}, BeforeEnv: map[string]claudeValue{},
			Applied: map[string]claudeValue{}, AppliedEnv: map[string]claudeValue{}}
	}
	root, envObj := s.root, s.env
	setTop := func(key string, want claudeValue) {
		if _, ok := j.Before[key]; !ok {
			j.Before[key] = s.value(key)
		}
		j.Applied[key] = want
		if want.Present {
			root = root.set(key, want.Value)
		} else {
			root = root.remove(key)
		}
	}
	setEnv := func(key string, want claudeValue) {
		if _, ok := j.BeforeEnv[key]; !ok {
			j.BeforeEnv[key] = s.envValue(key)
		}
		j.AppliedEnv[key] = want
		if want.Present {
			envObj = envObj.set(key, want.Value)
		} else {
			envObj = envObj.remove(key)
		}
	}
	setTop("apiKeyHelper", claudeValue{true, jsonString(command)})
	for _, key := range claudeCompeting {
		if s.envValue(key).Present {
			setEnv(key, claudeValue{})
		}
	}
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		setEnv(key, claudeValue{true, jsonString(env[key])})
	}
	if _, ok := j.Before["env"]; !ok {
		j.Before["env"] = claudeValue{Present: s.value("env").Present}
	}
	root = root.set("env", envObj.compact())
	out, err := root.indented()
	if err != nil {
		return j, err
	}
	record, err := json.Marshal(j)
	if err != nil {
		return j, err
	}
	if err := os.MkdirAll(p.work, 0700); err != nil {
		return j, err
	}
	if err := atomicFile(p.journal(), record); err != nil {
		return j, err
	}
	if err := os.MkdirAll(p.dir, 0700); err != nil {
		return j, err
	}
	return j, atomicFile(p.settings, out)
}

// undoClaude restores only keys that still hold the helper's value and
// returns the names of keys the user has changed since.
func undoClaude(p claudePaths, j claudeJournal) ([]string, error) {
	s, err := readClaudeSettings(p.settings)
	if err != nil {
		return nil, err
	}
	root, envObj := s.root, s.env
	var kept []string
	restore := func(obj jsonObject, key string, current, applied, before claudeValue) jsonObject {
		if !sameValue(current, applied) {
			kept = append(kept, key)
			return obj
		}
		if before.Present {
			return obj.set(key, before.Value)
		}
		return obj.remove(key)
	}
	for key, applied := range j.AppliedEnv {
		envObj = restore(envObj, key, s.envValue(key), applied, j.BeforeEnv[key])
	}
	for key, applied := range j.Applied {
		root = restore(root, key, s.value(key), applied, j.Before[key])
	}
	if len(envObj) == 0 && !j.Before["env"].Present {
		root = root.remove("env")
	} else if s.value("env").Present || len(envObj) != 0 {
		root = root.set("env", envObj.compact())
	}
	if !s.exists {
		return kept, nil
	}
	if len(root) == 0 && !j.Existed {
		return kept, os.Remove(p.settings)
	}
	out, err := root.indented()
	if err != nil {
		return kept, err
	}
	return kept, atomicFile(p.settings, out)
}
