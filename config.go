package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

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
	out := bytes.Clone(src)
	if providers, ok := existing["model_providers"].(map[string]any); ok && providers[providerID] != nil {
		// The caller has the original bytes in the undo record or a backup.
		// Replace an older or hand-edited aibj-connect definition with ours.
		var e error
		if out, e = dropProviderTables(out); e != nil {
			return nil, e
		}
		var left map[string]any
		if toml.Unmarshal(out, &left) != nil {
			return nil, errors.New("无法安全替换已有的 aibj-connect 提供方")
		}
		if providers, ok := left["model_providers"].(map[string]any); ok && providers[providerID] != nil {
			return nil, errors.New(duplicateHelp)
		}
	}
	var parser unstable.Parser
	parser.Reset(out)
	values := map[string]string{"model": model, "model_provider": providerID}
	blank := map[string]bool{"model": true, "model_provider": true}
	// A selected legacy profile could override our provider. Deselect it; the
	// profile itself stays in the file and in the backup.
	if profileConflict(existing, providerID) {
		blank["profile"] = true
	}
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
		if !blank[name] {
			continue
		}
		// Blank the entire old expression while preserving comments, line endings and relative offsets.
		value := expr.Value()
		if value.Kind != unstable.String && name != "profile" || value.Raw.Length == 0 {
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

// dropProviderTables blanks every [model_providers.aibj-connect...] table,
// keeping line breaks so the rest of the file and its comments stay in place.
func dropProviderTables(src []byte) ([]byte, error) {
	type section struct {
		start int
		ours  bool
	}
	var sections []section
	var parser unstable.Parser
	parser.Reset(src)
	for parser.NextExpression() {
		expr := parser.Expression()
		if expr.Kind != unstable.Table && expr.Kind != unstable.ArrayTable {
			continue
		}
		var parts []string
		key := expr.Key()
		offset := -1
		for key.Next() {
			if offset < 0 {
				offset = int(key.Node().Raw.Offset)
			}
			parts = append(parts, string(key.Node().Data))
		}
		if offset < 0 || offset > len(src) {
			return nil, errors.New("无法安全替换已有的 aibj-connect 提供方")
		}
		start := bytes.LastIndexByte(src[:offset], '\n') + 1
		sections = append(sections, section{start, len(parts) >= 2 && parts[0] == "model_providers" && parts[1] == providerID})
	}
	if parser.Error() != nil {
		return nil, errors.New("现有 config.toml 无法解析")
	}
	out := bytes.Clone(src)
	for i, sec := range sections {
		if !sec.ours {
			continue
		}
		end := len(out)
		if i+1 < len(sections) {
			end = sections[i+1].start
		}
		for j := sec.start; j < end; j++ {
			if out[j] != '\r' && out[j] != '\n' {
				out[j] = ' '
			}
		}
	}
	return out, nil
}

// backupConfig copies the current config and undo record into a new folder
// next to the undo record before the helper replaces either of them.
func backupConfig(config, state string, src []byte, exists bool) (string, error) {
	dir := filepath.Join(filepath.Dir(state), "backups", time.Now().UTC().Format("20060102T150405.000000000Z"))
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	if exists {
		if err := os.WriteFile(filepath.Join(dir, filepath.Base(config)), src, 0600); err != nil {
			return "", err
		}
	}
	b, found, err := readOptional(state)
	if err != nil {
		return "", err
	}
	if found {
		if err := os.WriteFile(filepath.Join(dir, filepath.Base(state)), b, 0600); err != nil {
			return "", err
		}
	}
	return dir, nil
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

// diverged reports that the config was edited or deleted outside the helper
// after its last write, so the undo record no longer describes it.
func (s configSnapshot) diverged() bool {
	if !s.found {
		return false
	}
	j := s.record
	d := digest(s.src)
	return !(s.exists && (d == j.After || d == j.Previous) || s.exists == j.Existed && bytes.Equal(s.src, j.Before))
}

// original is the config the next write starts from. After an outside change
// that is the current file; the old record is kept in a backup instead.
func (s configSnapshot) original() []byte {
	if !s.found || s.diverged() {
		return s.src
	}
	return s.record.Before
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
	base := s.original()
	diverged := s.diverged()
	j := s.record
	if s.found && !diverged && s.exists && digest(s.src) == j.After && verifyAppliedConfig(config, state, model, helper) == nil {
		return s.checkCurrent(config, state)
	}
	result, e := newConfig(base, model, helper, accountFor(config))
	if e != nil {
		return e
	}
	if !s.found || diverged {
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
	if diverged {
		dir, e := backupConfig(config, state, s.src, s.exists)
		if e != nil {
			return fmt.Errorf("备份当前配置失败，未做修改：%w", e)
		}
		fmt.Fprintln(os.Stderr, "当前配置和旧的撤销记录已备份到 "+dir+"。")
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
	ours := exists && (digest(b) == j.After || digest(b) == j.Previous)
	untouched := exists == j.Existed && bytes.Equal(b, j.Before)
	if !ours && !untouched {
		dir, e := backupConfig(config, state, b, exists)
		if e != nil {
			return fmt.Errorf("备份当前配置失败，未做修改：%w", e)
		}
		fmt.Fprintln(os.Stderr, "配置在接入后被修改过，当前配置已备份到 "+dir+"，现恢复为接入前的版本。")
	}
	if !untouched {
		if j.Existed {
			e = atomicFile(config, j.Before)
		} else if e = os.Remove(config); os.IsNotExist(e) {
			e = nil
		}
		if e != nil {
			return e
		}
	}
	return os.Remove(state)
}
