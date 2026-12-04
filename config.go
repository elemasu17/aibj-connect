package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

const providerID = "aibj-connect"

func inspectRoute(path string) (string, error) {
	// Codex follows symlinks when reading dotfiles. Detection never writes to their targets.
	resolved, err := filepath.EvalSymlinks(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	src, _, err := readOptional(resolved)
	if err != nil {
		return "", err
	}
	return configuredMessage(src)
}

type configRoute struct {
	ModelProvider  string `toml:"model_provider"`
	OpenAIBaseURL  string `toml:"openai_base_url"`
	ModelProviders map[string]struct {
		BaseURL string `toml:"base_url"`
	} `toml:"model_providers"`
}

func (c configRoute) pointsToRelay() bool {
	endpoint := c.OpenAIBaseURL
	if c.ModelProvider != "" && c.ModelProvider != "openai" {
		endpoint = c.ModelProviders[c.ModelProvider].BaseURL
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Hostname(), "z.aibj.cc") || u.User != nil ||
		(u.Port() != "" && u.Port() != "443") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	return strings.TrimSuffix(u.EscapedPath(), "/") == "/v1"
}

// Only the selected route counts. A configured but inactive provider can belong to an unrelated CLI profile.
func configuredMessage(src []byte) (string, error) {
	var base configRoute
	var legacy struct {
		Profile  string
		Profiles map[string]configRoute
	}
	if toml.Unmarshal(src, &base) != nil || toml.Unmarshal(src, &legacy) != nil {
		return "", errors.New("现有 config.toml 无法解析，请检查用户配置")
	}
	current := base.pointsToRelay()
	if selected, ok := legacy.Profiles[legacy.Profile]; legacy.Profile != "" && ok {
		// Up to Codex 0.133 a named profile can override the base route.
		if selected.ModelProvider != "" {
			base.ModelProvider = selected.ModelProvider
		}
		if selected.OpenAIBaseURL != "" {
			base.OpenAIBaseURL = selected.OpenAIBaseURL
		}
		if len(selected.ModelProviders) > 0 {
			if base.ModelProviders == nil {
				base.ModelProviders = selected.ModelProviders
			} else {
				for name, provider := range selected.ModelProviders {
					if provider.BaseURL != "" {
						base.ModelProviders[name] = provider
					}
				}
			}
		}
		if current != base.pointsToRelay() {
			return "已在用户配置中找到 AIBJ。基础配置与旧版默认 profile 选择的网关不同，请在 Codex 中确认当前提供方。", nil
		}
	}
	if current {
		return "Codex 用户配置已经接入 AIBJ（https://z.aibj.cc/v1）。", nil
	}
	return "", nil
}

type journal struct {
	Before   []byte
	Existed  bool
	After    string
	Previous string `json:",omitempty"`
}

func digest(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// Only regular files can be replaced. A rename commits complete bytes on the same filesystem.
func readOptional(path string) ([]byte, bool, error) {
	i, e := os.Lstat(path)
	if errors.Is(e, os.ErrNotExist) {
		return nil, false, nil
	}
	if e != nil {
		return nil, false, e
	}
	if !i.Mode().IsRegular() || i.Size() > 4<<20 {
		return nil, false, errors.New("配置路径不是常规文件或文件过大")
	}
	b, e := os.ReadFile(path)
	return b, true, e
}
func atomicFile(path string, b []byte) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".aibj-tmp-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
func configModel(src []byte) (string, error) {
	var data map[string]any
	if e := toml.Unmarshal(src, &data); e != nil {
		return "", errors.New("现有 config.toml 无法解析")
	}
	s, _ := data["model"].(string)
	return s, nil
}
func newConfig(src []byte, model, helper, account string) ([]byte, error) {
	var existing map[string]any
	if e := toml.Unmarshal(src, &existing); e != nil {
		return nil, errors.New("现有 config.toml 无法解析")
	}
	if providers, ok := existing["model_providers"].(map[string]any); ok {
		if _, exists := providers[providerID]; exists {
			return nil, errors.New("此配置已经有同名 provider，请检查或先撤销原关联")
		}
	}
	var parser unstable.Parser
	parser.Reset(src)
	values := map[string]string{"model": model, "model_provider": providerID}
	out := bytes.Clone(src)
	for parser.NextExpression() {
		expr := parser.Expression()
		if expr.Kind == unstable.Table || expr.Kind == unstable.ArrayTable {
			break
		}
		if expr.Kind != unstable.KeyValue {
			continue
		}
		key := expr.Key()
		if !key.Next() || !key.IsLast() {
			continue
		}
		name := string(key.Node().Data)
		if _, ok := values[name]; !ok {
			continue
		}
		// Blank the entire old expression while preserving comments, line endings and relative offsets.
		value := expr.Value()
		if value.Kind != unstable.String || value.Raw.Length == 0 {
			return nil, errors.New("现有模型或 provider 字段不是标准 TOML 字符串")
		}
		begin := key.Node().Raw.Offset
		end := value.Raw.Offset + value.Raw.Length
		if begin >= end || int(end) > len(out) {
			return nil, errors.New("无法安全修改配置")
		}
		for j := begin; j < end; j++ {
			if out[j] != '\r' && out[j] != '\n' {
				out[j] = ' '
			}
		}
	}
	top, e := toml.Marshal(values)
	if e != nil {
		return nil, e
	}
	definition := map[string]any{"model_providers": map[string]any{providerID: map[string]any{
		"name": "AIBJ", "base_url": relayOrigin + "/v1", "wire_api": "responses",
		"auth": map[string]any{"command": helper, "args": []string{"credential", account}, "timeout_ms": 30000, "refresh_interval_ms": 0},
	}}}
	// An implicit model_providers parent may already be explicit in the user's file.
	provider, e := toml.Marshal(definition)
	if e != nil {
		return nil, e
	}
	provider = bytes.Replace(provider, []byte("[model_providers]\n"), nil, 1)
	result := bytes.Join([][]byte{top, out, provider}, []byte("\n"))
	var check map[string]any
	if e = toml.Unmarshal(result, &check); e != nil {
		return nil, errors.New("现有 TOML 结构与 provider 不兼容，原配置保留")
	}
	if check["model"] != model || check["model_provider"] != providerID {
		return nil, errors.New("配置回读校验失败")
	}
	return result, nil
}
func loadJournal(path string) (journal, bool, error) {
	var j journal
	b, found, e := readOptional(path)
	if !found || e != nil {
		return j, found, e
	}
	if json.Unmarshal(b, &j) != nil || len(j.After) != 64 {
		return j, true, errors.New("撤销记录损坏")
	}
	return j, true, nil
}

func matchesManagedConfig(config, state string) (bool, error) {
	j, exists, err := loadJournal(state)
	if !exists || err != nil {
		return false, err
	}
	path, err := filepath.EvalSymlinks(config)
	if err != nil {
		return false, err
	}
	src, exists, err := readOptional(path)
	return exists && digest(src) == j.After, err
}

func verifyAppliedConfig(config, state, model, helper string) error {
	src, exists, err := readOptional(config)
	if err != nil {
		return err
	}
	record, found, err := loadJournal(state)
	if err != nil {
		return err
	}
	var got struct {
		Model     string
		Provider  string `toml:"model_provider"`
		Providers map[string]struct {
			BaseURL string `toml:"base_url"`
			WireAPI string `toml:"wire_api"`
			Auth    struct {
				Command string
				Args    []string
			}
		} `toml:"model_providers"`
	}
	if !exists || !found || digest(src) != record.After || toml.Unmarshal(src, &got) != nil {
		return errors.New("当前文件与撤销记录不匹配")
	}
	provider := got.Providers[providerID]
	account := digest([]byte(filepath.Dir(config)))[:24]
	if got.Model != model || got.Provider != providerID || provider.BaseURL != relayOrigin+"/v1" ||
		provider.WireAPI != "responses" || provider.Auth.Command != helper ||
		len(provider.Auth.Args) != 2 || provider.Auth.Args[0] != "credential" || provider.Auth.Args[1] != account {
		return errors.New("磁盘上的模型、网关或凭据助手与预期不一致")
	}
	return nil
}
func applyConfig(config, state, model, helper string) error {
	src, exists, e := readOptional(config)
	if e != nil {
		return e
	}
	j, found, e := loadJournal(state)
	if e != nil {
		return e
	}
	base := src
	if found {
		if digest(src) == j.After {
			m, e := configModel(src)
			if e != nil {
				return e
			}
			if m == model && verifyAppliedConfig(config, state, model, helper) == nil {
				return nil
			}
			// A repair may pick a different model. Keep the original pre-install bytes for undo.
			base = j.Before
		} else if exists && digest(src) == j.Previous {
			base = j.Before
		} else if digest(src) != digest(j.Before) || exists != j.Existed {
			return errors.New("配置已在安装器之外更新，保留当前文件和撤销记录")
		}
	}
	result, e := newConfig(base, model, helper, digest([]byte(filepath.Dir(config)))[:24])
	if e != nil {
		return e
	}
	if !found {
		j = journal{Before: src, Existed: exists}
	} else if exists && digest(src) == j.After {
		j.Previous = j.After
	}
	j.After = digest(result)
	b, e := json.Marshal(j)
	if e != nil {
		return e
	}
	if e = atomicFile(state, b); e != nil {
		return e
	}
	current, currentlyExists, e := readOptional(config)
	if e != nil {
		return e
	}
	if exists != currentlyExists || !bytes.Equal(src, current) {
		return errors.New("配置刚被其他程序修改，已取消写入")
	}
	return atomicFile(config, result)
}
func undoConfig(config, state string) error {
	j, found, e := loadJournal(state)
	if !found || e != nil {
		return e
	}
	b, exists, e := readOptional(config)
	if e != nil {
		return e
	}
	if digest(b) == j.After || exists && digest(b) == j.Previous {
		if j.Existed {
			e = atomicFile(config, j.Before)
		} else {
			e = os.Remove(config)
		}
		if e != nil {
			return e
		}
	} else if exists != j.Existed || digest(b) != digest(j.Before) {
		return errors.New("配置在接入后发生变更；请先合并您的改动，撤销记录已保留")
	}
	return os.Remove(state)
}
