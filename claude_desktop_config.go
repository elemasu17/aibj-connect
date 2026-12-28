package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Claude Desktop keeps third-party configurations in configLibrary: one
// <id>.json per configuration and _meta.json naming the applied one. The
// helper adds its own entry and switches appliedId, so undo only needs to
// switch back and remove that entry. Other entries are never touched.
const claudeDesktopEntryName = "AIBJ"

type claudeDesktopJournal struct {
	ID           string
	PreviousID   string `json:",omitempty"`
	MetaExisted  bool
	EntryAdded   bool
	LibraryAdded bool `json:",omitempty"`
	// DevTools is allowDevTools in developer_settings.json before the helper
	// turned it on; nil when the helper left that file alone.
	DevTools       *claudeValue `json:",omitempty"`
	DevFileExisted bool         `json:",omitempty"`
}

// developer_settings.json sits beside configLibrary. Help > Troubleshooting >
// Enable Developer Mode writes the same allowDevTools key, which shows the
// Developer menu with Configure Third-Party Inference on the next launch.
func devSettingsPath(library string) string {
	return filepath.Join(filepath.Dir(library), "developer_settings.json")
}

var jsonTrue = json.RawMessage("true")

// planDevTools returns the file contents that turn developer mode on, or nil
// when it is already on or the file cannot be read as an object.
func planDevTools(path string) (out []byte, before claudeValue, existed bool) {
	src, existed, err := readOptional(path)
	if err != nil {
		return nil, before, existed
	}
	root, err := parseObject(src)
	if err != nil {
		return nil, before, existed
	}
	raw, ok := root.get("allowDevTools")
	if ok && sameJSON(raw, jsonTrue) {
		return nil, before, existed
	}
	out, err = root.set("allowDevTools", jsonTrue).indented()
	if err != nil {
		return nil, before, existed
	}
	return out, claudeValue{ok, raw}, existed
}

// undoDevTools restores allowDevTools only while it still holds the helper's value.
func undoDevTools(path string, j claudeDesktopJournal) error {
	if j.DevTools == nil {
		return nil
	}
	src, exists, err := readOptional(path)
	if err != nil || !exists {
		return err
	}
	root, err := parseObject(src)
	if err != nil {
		return nil
	}
	if raw, ok := root.get("allowDevTools"); !ok || !sameJSON(raw, jsonTrue) {
		return nil
	}
	if j.DevTools.Present {
		root = root.set("allowDevTools", j.DevTools.Value)
	} else {
		root = root.remove("allowDevTools")
	}
	if len(root) == 0 && !j.DevFileExisted {
		return os.Remove(path)
	}
	out, err := root.indented()
	if err != nil {
		return err
	}
	return atomicFile(path, out)
}

func claudeDesktopLibrary() (string, error) {
	dir, err := claudeDesktopDataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "configLibrary"), nil
}

func newEntryID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

type claudeDesktopMeta struct {
	src     []byte
	exists  bool
	root    jsonObject
	applied string
	entries []json.RawMessage
}

func readDesktopMeta(library string) (claudeDesktopMeta, error) {
	src, exists, err := readOptional(filepath.Join(library, "_meta.json"))
	if err != nil {
		return claudeDesktopMeta{}, err
	}
	root, err := parseObject(src)
	if err != nil {
		return claudeDesktopMeta{}, errors.New("Claude 桌面版配置索引无法解析：" + err.Error())
	}
	m := claudeDesktopMeta{src: src, exists: exists, root: root}
	if raw, ok := root.get("appliedId"); ok && json.Unmarshal(raw, &m.applied) != nil {
		return m, errors.New("Claude 桌面版配置索引格式异常")
	}
	if raw, ok := root.get("entries"); ok && json.Unmarshal(raw, &m.entries) != nil {
		return m, errors.New("Claude 桌面版配置索引格式异常")
	}
	return m, nil
}

func entryID(raw json.RawMessage) string {
	var e struct{ ID string }
	_ = json.Unmarshal(raw, &e)
	return e.ID
}

func (m claudeDesktopMeta) write(library string) error {
	entries, err := json.Marshal(m.entries)
	if err != nil {
		return err
	}
	root := m.root.set("appliedId", jsonString(m.applied)).set("entries", entries)
	if m.applied == "" {
		root = root.remove("appliedId")
	}
	out, err := root.indented()
	if err != nil {
		return err
	}
	return atomicFile(filepath.Join(library, "_meta.json"), out)
}

// The gateway entry: Anthropic Messages API at the relay, with the key read
// through the installed helper. The app adds /v1/messages itself.
func claudeDesktopEntry(helper, account string) ([]byte, error) {
	entry := map[string]any{
		"inferenceProvider":             "gateway",
		"inferenceGatewayBaseUrl":       relayOrigin,
		"inferenceGatewayAuthScheme":    "bearer",
		"inferenceCredentialKind":       "helper-script",
		"inferenceCredentialHelper":     helper,
		"inferenceCredentialHelperArgs": []string{claudeHelperArg, account},
		// Anthropic's catalog host is often unreachable from mainland China.
		"modelCatalogEnabled": false,
		// Show AIBJ instead of the OS login name, which the app otherwise
		// falls back to in the sidebar, the system prompt and telemetry.
		"deploymentDisplayName": claudeDesktopEntryName,
		"endUserAttribution":    false,
		"developerModeEnabled":  true,
	}
	b, err := json.MarshalIndent(entry, "", "  ")
	return append(b, '\n'), err
}

func assessClaudeDesktop(library string, j claudeDesktopJournal, found bool, helper, account string, v vault) assessment {
	meta, err := readDesktopMeta(library)
	if err != nil {
		return assessment{conflict, err.Error()}
	}
	if !found {
		if meta.applied != "" {
			return assessment{manual, "Claude 桌面版已在使用其他第三方配置。确认后会新增 AIBJ 配置并切换过去，原配置保留，可随时切回。"}
		}
		return assessment{ready, "Claude 桌面版尚未接入 AIBJ。"}
	}
	want, err := claudeDesktopEntry(helper, account)
	if err != nil {
		return assessment{conflict, err.Error()}
	}
	got, _, err := readOptional(filepath.Join(library, j.ID+".json"))
	if err != nil || !sameJSON(got, want) {
		return assessment{repair, "Claude 桌面版的 AIBJ 配置缺失或被修改。"}
	}
	if meta.applied != j.ID {
		return assessment{repair, "Claude 桌面版当前没有选用 AIBJ 配置。"}
	}
	saved, err := v.load()
	if err != nil {
		return assessment{conflict, "无法读取本机关联，请解锁系统凭据库并重试。"}
	}
	if saved.Key == "" || saved.Device != "" {
		return assessment{repair, "Claude 的本机授权缺失或尚未完成。"}
	}
	return assessment{configured, "Claude 桌面版已选用 AIBJ 配置。"}
}

func applyClaudeDesktop(library, journalPath string, j claudeDesktopJournal, found bool, helper, account string) error {
	meta, err := readDesktopMeta(library)
	if err != nil {
		return err
	}
	if !found {
		id, err := newEntryID()
		if err != nil {
			return err
		}
		_, statErr := os.Stat(library)
		j = claudeDesktopJournal{ID: id, PreviousID: meta.applied, MetaExisted: meta.exists, LibraryAdded: os.IsNotExist(statErr)}
	}
	entry, err := claudeDesktopEntry(helper, account)
	if err != nil {
		return err
	}
	devPath := devSettingsPath(library)
	devOut, devBefore, devExisted := planDevTools(devPath)
	if devOut != nil && j.DevTools == nil {
		j.DevTools, j.DevFileExisted = &devBefore, devExisted
	}
	present := false
	for _, e := range meta.entries {
		present = present || entryID(e) == j.ID
	}
	if !present {
		raw, _ := json.Marshal(map[string]string{"id": j.ID, "name": claudeDesktopEntryName})
		meta.entries = append(meta.entries, raw)
		j.EntryAdded = true
	}
	record, err := json.Marshal(j)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(journalPath), 0700); err != nil {
		return err
	}
	if err := atomicFile(journalPath, record); err != nil {
		return err
	}
	if err := os.MkdirAll(library, 0700); err != nil {
		return err
	}
	if err := atomicFile(filepath.Join(library, j.ID+".json"), entry); err != nil {
		return err
	}
	meta.applied = j.ID
	if err := meta.write(library); err != nil {
		return err
	}
	if devOut != nil {
		return atomicFile(devPath, devOut)
	}
	return nil
}

// Switch back to the configuration that was applied before, if the user
// has not chosen another one since, and remove the helper's entry.
func undoClaudeDesktop(library string, j claudeDesktopJournal) error {
	if err := undoDevTools(devSettingsPath(library), j); err != nil {
		return err
	}
	meta, err := readDesktopMeta(library)
	if err != nil {
		return err
	}
	kept := meta.entries[:0]
	for _, e := range meta.entries {
		if entryID(e) != j.ID {
			kept = append(kept, e)
		}
	}
	meta.entries = kept
	if meta.applied == j.ID {
		meta.applied = j.PreviousID
	}
	if err := os.Remove(filepath.Join(library, j.ID+".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !j.MetaExisted && len(meta.entries) == 0 && meta.applied == "" {
		if err := os.Remove(filepath.Join(library, "_meta.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if j.LibraryAdded {
			_ = os.Remove(library) // Only succeeds while empty.
		}
		return nil
	}
	return meta.write(library)
}
