package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	toml "github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

const (
	providerID            = "aibj-connect"
	helperTimeoutMS int64 = 30000
	helperRefreshMS int64 = 0
)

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
	if i.Mode()&os.ModeSymlink != 0 {
		return nil, false, errors.New("检测到符号链接，已保留原文件。请先核对配置目录和实际文件位置")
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
			return nil, errors.New(duplicateHelp)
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
		"name": "AIBJ", "base_url": relayBaseURL, "wire_api": "responses",
		"auth": map[string]any{"command": helper, "args": []string{"credential", account}, "timeout_ms": helperTimeoutMS, "refresh_interval_ms": helperRefreshMS},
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
	if profileConflict(check, providerID) {
		return nil, errors.New(profileHelp)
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

func accountFor(config string) string {
	return digest([]byte(filepath.Dir(config)))[:24]
}

// Keep the pre-consent bytes across pairing, model discovery and the write.
// A second read at commit time must never become a new, unapproved baseline.
type configSnapshot struct {
	src    []byte
	exists bool
	record journal
	found  bool
}

func readSnapshot(config, state string) (s configSnapshot, err error) {
	s.src, s.exists, err = readOptional(config)
	if err != nil {
		return s, err
	}
	s.record, s.found, err = loadJournal(state)
	return s, err
}

func (s configSnapshot) original() ([]byte, error) {
	j := s.record
	if !s.found {
		return s.src, nil
	}
	if d := digest(s.src); s.exists && (d == j.After || d == j.Previous) ||
		s.exists == j.Existed && bytes.Equal(s.src, j.Before) {
		return j.Before, nil
	}
	return nil, errors.New("配置已在助手之外修改，当前文件和撤销记录均已保留。请先备份并合并改动，恢复助手写入时的版本后再重试。")
}

func verifyAppliedConfig(config, state, model, helper string) error {
	s, err := readSnapshot(config, state)
	if err != nil {
		return err
	}
	var root table
	if !s.exists || !s.found || digest(s.src) != s.record.After || toml.Unmarshal(s.src, &root) != nil {
		return errors.New("当前文件与撤销记录不匹配")
	}
	if root["model"] != model || profileConflict(root, providerID) {
		return errors.New("磁盘上的模型或 profile 与预期不一致")
	}
	if issue := providerIssue(root, helper, accountFor(config)); issue != "" {
		return errors.New(issue)
	}
	return nil
}

func (s configSnapshot) checkCurrent(config, state string) error {
	now, err := readSnapshot(config, state)
	if err != nil {
		return err
	}
	a, b := s.record, now.record
	if s.exists != now.exists || !bytes.Equal(s.src, now.src) || s.found != now.found ||
		a.After != b.After || a.Previous != b.Previous || a.Existed != b.Existed || !bytes.Equal(a.Before, b.Before) {
		return errors.New("配置或撤销记录刚被其他程序修改，操作已取消")
	}
	return nil
}

func (s *configSnapshot) apply(config, state, model, helper string) error {
	base, e := s.original()
	if e != nil {
		return e
	}
	j := s.record
	if s.found && s.exists && digest(s.src) == j.After && verifyAppliedConfig(config, state, model, helper) == nil {
		return s.checkCurrent(config, state)
	}
	result, e := newConfig(base, model, helper, accountFor(config))
	if e != nil {
		return e
	}
	if !s.found {
		j = journal{Before: s.src, Existed: s.exists}
	} else if s.exists && digest(s.src) == j.After {
		j.Previous = j.After
	}
	j.After = digest(result)
	b, e := json.Marshal(j)
	if e != nil {
		return e
	}
	if len(b) > 4<<20 || len(result) > 4<<20 {
		return errors.New("配置或撤销记录过大，已取消写入")
	}
	if e = s.checkCurrent(config, state); e != nil {
		return e
	}
	if e = atomicFile(state, b); e != nil {
		return e
	}
	s.record, s.found = j, true
	if e = s.checkCurrent(config, state); e != nil {
		return e
	}
	if e = atomicFile(config, result); e != nil {
		return e
	}
	s.src, s.exists = result, true
	return nil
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
