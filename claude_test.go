package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// A real stable manifest for darwin-arm64 2.1.358, signed by npm's registry key.
const signedManifest = `{"name":"@anthropic-ai/claude-code-darwin-arm64","version":"2.1.358","dist":{"integrity":"sha512-ygAGn2BPSlrr3kACiuPG5P3keIb4MEJaUFVWIdquH2Y+3cTrIwWKCowp1HqBfQi3UUS+q0YCMK0v3LqucM0Q2A==","signatures":[{"sig":"MEQCIGIw8my/Pg0zKMTDqKWm+5Cm4gYEcs2EsDt2/joY5W2yAiBL3iV6S2YiW5a/mBnR03O/mW4nfIrvsUdA5d+ubFg+2A==","keyid":"SHA256:DhQ8wR5APBvFHLF/+Tc+AYvPOdTpcIDqOhxsBHRwC7U"}]}}`

func TestClaudeManifestSignature(t *testing.T) {
	const pkg = "@anthropic-ai/claude-code-darwin-arm64"
	var m npmManifest
	if err := json.Unmarshal([]byte(signedManifest), &m); err != nil {
		t.Fatal(err)
	}
	if _, err := m.verify(pkg); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*npmManifest){
		"other package": func(m *npmManifest) { m.Name = "@anthropic-ai/claude-code-win32-x64" },
		"other version": func(m *npmManifest) { m.Version = "2.1.359" },
		"other digest": func(m *npmManifest) {
			m.Dist.Integrity = "sha512-" + base64.StdEncoding.EncodeToString(make([]byte, 64))
		},
		"unknown key":  func(m *npmManifest) { m.Dist.Signatures[0].Keyid = "SHA256:other" },
		"no signature": func(m *npmManifest) { m.Dist.Signatures = nil },
		"bad version":  func(m *npmManifest) { m.Version = "../2.1.358" },
	} {
		var copyM npmManifest
		_ = json.Unmarshal([]byte(signedManifest), &copyM)
		change(&copyM)
		if _, err := copyM.verify(pkg); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	if _, err := m.verify("@anthropic-ai/claude-code-darwin-x64"); err == nil {
		t.Fatal("manifest for another platform accepted")
	}
}

func TestClaudePlatformAndRegistryFallback(t *testing.T) {
	for _, tc := range [][3]string{{"darwin", "arm64", "darwin-arm64"}, {"darwin", "amd64", "darwin-x64"}, {"windows", "amd64", "win32-x64"}, {"windows", "arm64", "win32-arm64"}, {"linux", "amd64", ""}} {
		got, err := claudePlatform(tc[0], tc[1])
		if got != tc[2] || (err != nil) != (tc[2] == "") {
			t.Fatal(tc, got, err)
		}
	}
	var asked []string
	fetch := msixTransport(func(r *http.Request) (*http.Response, error) {
		asked = append(asked, r.URL.Host+r.URL.Path)
		if r.URL.Host == "registry.npmmirror.com" {
			return &http.Response{StatusCode: http.StatusBadGateway, Body: http.NoBody}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: ioNop(signedManifest), Header: http.Header{}}, nil
	})
	release, sum, err := latestClaude(context.Background(), fetch, "darwin-arm64")
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 2 || asked[0] != "registry.npmmirror.com/@anthropic-ai/claude-code-darwin-arm64/stable" ||
		release.link != "https://registry.npmjs.org/@anthropic-ai/claude-code-darwin-arm64/-/claude-code-darwin-arm64-2.1.358.tgz" ||
		release.version != "2.1.358" || len(sum) != sha512.Size {
		t.Fatal(asked, release)
	}
	mirror := claudeRegistries[0].tarball("@anthropic-ai/claude-code-win32-x64", "claude-code-win32-x64", "2.1.352")
	if mirror != "https://cdn.npmmirror.com/packages/%40anthropic-ai/claude-code-win32-x64/2.1.352/claude-code-win32-x64-2.1.352.tgz" {
		t.Fatal(mirror)
	}
}

func ioNop(s string) *readCloser { return &readCloser{strings.NewReader(s)} }

type readCloser struct{ *strings.Reader }

func (readCloser) Close() error { return nil }

func fakeClaudePackage(t *testing.T, exe string, body []byte, extra string) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	add := func(name string, data []byte, kind byte) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(data)), Typeflag: kind}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	add("package/package.json", []byte("{}"), tar.TypeReg)
	if extra != "" {
		add("../"+exe, []byte("escape"), tar.TypeReg)
	}
	add("package/"+exe, body, tar.TypeReg)
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func TestClaudeDownloadAndExtract(t *testing.T) {
	isolateInstallerCache(t)
	pkg := fakeClaudePackage(t, "claude", []byte("native binary"), "escape")
	sum := sha512.Sum512(pkg)
	release := claudeRelease{link: "https://cdn.npmmirror.com/packages/%40anthropic-ai/claude-code-darwin-arm64/9.9.9/claude-code-darwin-arm64-9.9.9.tgz", source: "npmmirror"}
	fetch := msixTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != release.link {
			t.Fatal("unexpected download", r.URL)
		}
		return installerResponse(pkg, 0, `"v1"`), nil
	})
	if _, err := downloadClaude(context.Background(), fetch, release, make([]byte, sha512.Size), t.TempDir(), func(int, string) {}); err == nil {
		t.Fatal("wrong digest accepted")
	}
	path, err := downloadClaude(context.Background(), fetch, release, sum[:], t.TempDir(), func(int, string) {})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	dest := filepath.Join(dir, "claude")
	if err := extractClaude(path, dest, "claude"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dest); string(got) != "native binary" {
		t.Fatal(string(got))
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "claude")); err == nil {
		t.Fatal("entry outside package/ was written")
	}
	if err := extractClaude(path, filepath.Join(dir, "claude.exe"), "claude.exe"); err == nil {
		t.Fatal("missing executable accepted")
	}
}

func TestClaudeAliases(t *testing.T) {
	got := claudeAliases([]string{"gpt-5", "claude-sonnet-4-5-20250929", "claude-sonnet-4-6", "claude-opus-4-1", "claude-opus-4-7", "claude-haiku-4-5-20251001", "claude-haiku-4-5"})
	want := map[string]string{"ANTHROPIC_DEFAULT_SONNET_MODEL": "claude-sonnet-4-6", "ANTHROPIC_DEFAULT_OPUS_MODEL": "claude-opus-4-7", "ANTHROPIC_DEFAULT_HAIKU_MODEL": "claude-haiku-4-5"}
	if len(got) != len(want) {
		t.Fatal(got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatal(k, got[k])
		}
	}
	if preferredClaudeModel([]string{"gpt-5", "claude-opus-4-7"}) != "claude-opus-4-7" || preferredClaudeModel([]string{"gpt-5"}) != "" {
		t.Fatal("preferred model")
	}
}

func TestClaudeHelperCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		cmd, err := claudeHelperCommand(`C:\Users\A B\AppData\Local\AIBJ\CodexConnect\bin\aibj-connect.exe`, "abc")
		if err != nil || cmd != `"C:\Users\A B\AppData\Local\AIBJ\CodexConnect\bin\aibj-connect.exe" claude-credential abc` {
			t.Fatal(cmd, err)
		}
		if _, err := claudeHelperCommand(`C:\100%\aibj-connect.exe`, "abc"); err == nil {
			t.Fatal("cmd expansion accepted")
		}
		return
	}
	cmd, err := claudeHelperCommand("/Users/o'neil/Library/Application Support/AIBJ/bin/aibj-connect", "abc")
	if err != nil || cmd != `'/Users/o'\''neil/Library/Application Support/AIBJ/bin/aibj-connect' claude-credential abc` {
		t.Fatal(cmd, err)
	}
	if _, err := claudeHelperCommand("relative/aibj-connect", "abc"); err == nil {
		t.Fatal("relative helper accepted")
	}
}

func claudeTestPaths(t *testing.T) claudePaths {
	dir := t.TempDir()
	return claudePaths{dir: filepath.Join(dir, ".claude"), settings: filepath.Join(dir, ".claude", "settings.json"), work: filepath.Join(dir, "work"), account: "0123456789abcdef01234567"}
}

func TestClaudeApplyAndUndo(t *testing.T) {
	const original = `{
  "permissions": {"allow": ["Bash(ls)"]},
  "apiKeyHelper": "/usr/local/bin/old-helper",
  "env": {"ANTHROPIC_AUTH_TOKEN": "old-token", "ANTHROPIC_BASE_URL": "https://old.example", "KEEP": "1"},
  "model": "opus"
}
`
	for _, tc := range []string{"fresh", "existing", "edited after apply", "rerun"} {
		t.Run(tc, func(t *testing.T) {
			p := claudeTestPaths(t)
			if tc != "fresh" {
				os.MkdirAll(p.dir, 0700)
				os.WriteFile(p.settings, []byte(original), 0600)
			}
			v := &memoryVault{p: pairing{Key: "synthetic-claude-key", Source: "device", Group: claudeGroupID}}
			const command = "'/helper' claude-credential 0123456789abcdef01234567"
			env := claudeEnv([]string{"claude-sonnet-4-6"})
			apply := func() {
				s, err := readClaudeSettings(p.settings)
				if err != nil {
					t.Fatal(err)
				}
				j, found, err := loadClaudeJournal(p.journal())
				if err != nil {
					t.Fatal(err)
				}
				if _, err := applyClaude(p, s, j, found, command, env); err != nil {
					t.Fatal(err)
				}
			}
			apply()
			if tc == "rerun" {
				apply()
			}
			s, _ := readClaudeSettings(p.settings)
			j, found, _ := loadClaudeJournal(p.journal())
			if a := assessClaude(s, j, found, command, v); a.status != configured {
				t.Fatal(a)
			}
			if s.envString("ANTHROPIC_BASE_URL") != relayOrigin || s.envValue("ANTHROPIC_AUTH_TOKEN").Present ||
				s.envString("ANTHROPIC_DEFAULT_SONNET_MODEL") != "claude-sonnet-4-6" || s.envString("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC") != "1" {
				t.Fatal(string(s.src))
			}
			if tc != "fresh" && (s.envString("KEEP") != "1" || !s.value("permissions").Present) {
				t.Fatal("unrelated settings lost", string(s.src))
			}
			if tc == "edited after apply" {
				// Claude Code itself rewrites the file, e.g. after /model or a permission prompt.
				s.root = s.root.set("model", jsonString("sonnet"))
				s.env = s.env.set("ANTHROPIC_BASE_URL", jsonString("https://user-choice.example"))
				s.root = s.root.set("env", s.env.compact())
				b, _ := s.root.indented()
				os.WriteFile(p.settings, b, 0600)
			}
			kept, err := undoClaude(p, j)
			if err != nil {
				t.Fatal(err)
			}
			if tc == "fresh" {
				if _, err := os.Stat(p.settings); !os.IsNotExist(err) {
					t.Fatal("created settings file kept after undo")
				}
				return
			}
			restored, _ := readClaudeSettings(p.settings)
			if tc == "edited after apply" {
				if len(kept) != 1 || kept[0] != "ANTHROPIC_BASE_URL" || restored.envString("ANTHROPIC_BASE_URL") != "https://user-choice.example" ||
					restored.envString("ANTHROPIC_AUTH_TOKEN") != "old-token" || !strings.Contains(string(restored.src), `"model": "sonnet"`) {
					t.Fatal(kept, string(restored.src))
				}
				return
			}
			var got, want any
			json.Unmarshal(restored.src, &got)
			json.Unmarshal([]byte(original), &want)
			if len(kept) != 0 || !reflect.DeepEqual(got, want) {
				t.Fatal(kept, string(restored.src))
			}
		})
	}
}

func TestClaudeAssess(t *testing.T) {
	v := &memoryVault{p: pairing{Key: "synthetic-claude-key", Source: "device"}}
	for _, tc := range []struct {
		settings string
		found    bool
		vault    vault
		want     routeStatus
	}{
		{``, false, v, ready},
		{`{"model":"opus"}`, false, v, ready},
		{`{"env":{"ANTHROPIC_API_KEY":"x"}}`, false, v, manual},
		{`{"apiKeyHelper":"/x"}`, false, v, manual},
		{`{"env":{"CLAUDE_CODE_USE_BEDROCK":"1"}}`, false, v, manual},
		{`{"apiKeyHelper":"cmd","env":{"ANTHROPIC_BASE_URL":"https://z.aibj.me"}}`, true, v, configured},
		{`{"apiKeyHelper":"cmd","env":{"ANTHROPIC_BASE_URL":"https://z.aibj.me","ANTHROPIC_AUTH_TOKEN":"x"}}`, true, v, repair},
		{`{"apiKeyHelper":"other","env":{"ANTHROPIC_BASE_URL":"https://z.aibj.me"}}`, true, v, repair},
		{`{"apiKeyHelper":"cmd","env":{"ANTHROPIC_BASE_URL":"https://z.aibj.me"}}`, true, &memoryVault{}, repair},
		{`{"apiKeyHelper":"cmd","env":{"ANTHROPIC_BASE_URL":"https://z.aibj.me"}}`, true, &lockedVault{}, conflict},
	} {
		s := claudeSettings{}
		s.root, _ = parseObject([]byte(tc.settings))
		if raw, ok := s.root.get("env"); ok {
			s.env, _ = parseObject(raw)
		}
		if a := assessClaude(s, claudeJournal{}, tc.found, "cmd", tc.vault); a.status != tc.want {
			t.Fatalf("%s found=%v: got %s %s", tc.settings, tc.found, a.status, a.detail)
		}
	}
	for _, bad := range []string{`[]`, `{"env":[]}`, `{"a":1,"a":2}`, `{`} {
		p := claudeTestPaths(t)
		os.MkdirAll(p.dir, 0700)
		os.WriteFile(p.settings, []byte(bad), 0600)
		if _, err := readClaudeSettings(p.settings); err == nil {
			t.Fatal("invalid settings accepted", bad)
		}
	}
}

func recordPath(t *testing.T) *[]string {
	var added []string
	saved := addClaudePath
	addClaudePath = func(launcher string) { added = append(added, launcher) }
	t.Cleanup(func() { addClaudePath = saved })
	return &added
}

func TestClaudeConnect(t *testing.T) {
	for _, tc := range []string{"new device", "key without claude models", "install fails"} {
		t.Run(tc, func(t *testing.T) {
			added := recordPath(t)
			p := claudeTestPaths(t)
			v := &memoryVault{p: pairing{Key: "synthetic-claude-key", Source: "device", Group: claudeGroupID}}
			models := []string{"claude-sonnet-4-6", "claude-haiku-4-5"}
			if tc == "key without claude models" {
				v.p.Source, v.p.Group = "key", 0
				models = []string{"gpt-5"}
			}
			r := mockRelay(t, func(w http.ResponseWriter, q *http.Request) {
				if q.URL.Path != "/v1/models" || q.Header.Get("Authorization") != "Bearer synthetic-claude-key" {
					t.Errorf("unexpected request %s", q.URL.Path)
				}
				data := []map[string]string{}
				for _, m := range models {
					data = append(data, map[string]string{"id": m})
				}
				json.NewEncoder(w).Encode(map[string]any{"data": data})
			})
			installs := 0
			install := func(context.Context, bool, desktopProgress) (string, error) {
				installs++
				if tc == "install fails" {
					return "", errors.New("synthetic download failure")
				}
				return filepath.Join(p.dir, "claude"), nil
			}
			err := setupClaude(context.Background(), "claude-connect", p, "/helper", setupOptions{yes: true}, bufio.NewReader(strings.NewReader("")), r, v, install)
			if installs != 1 {
				t.Fatal("installer calls", installs)
			}
			_, statErr := os.Stat(p.settings)
			if (len(*added) == 1) != (tc != "install fails") {
				t.Fatal("PATH update", *added)
			}
			switch tc {
			case "new device":
				if err != nil {
					t.Fatal(err)
				}
				s, _ := readClaudeSettings(p.settings)
				if !strings.Contains(string(s.src), `"apiKeyHelper": "'/helper' claude-credential 0123456789abcdef01234567"`) || s.envString("ANTHROPIC_DEFAULT_HAIKU_MODEL") != "claude-haiku-4-5" {
					t.Fatal(string(s.src))
				}
			default:
				if err == nil || statErr == nil {
					t.Fatal("settings written", err)
				}
			}
		})
	}
}

// The server may not offer the Claude group for browser pairing yet. The
// installed program must still be on PATH and the settings left untouched.
func TestClaudeConnectGroupUnavailable(t *testing.T) {
	added := recordPath(t)
	p := claudeTestPaths(t)
	r := mockRelay(t, func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path != "/api/v1/auth/codex-local/start" {
			t.Errorf("unexpected request %s", q.URL.Path)
		}
		http.Error(w, `{"code":400,"reason":"CODEX_LOCAL_INVALID"}`, http.StatusBadRequest)
	})
	install := func(context.Context, bool, desktopProgress) (string, error) {
		return filepath.Join(p.dir, "claude"), nil
	}
	v := &memoryVault{}
	err := setupClaude(context.Background(), "claude-connect", p, "/helper", setupOptions{yes: true, auth: "device"}, bufio.NewReader(strings.NewReader("")), r, v, install)
	if err == nil || !strings.Contains(err.Error(), "我已有 API Key") || len(*added) != 1 {
		t.Fatal(err, *added)
	}
	if _, statErr := os.Stat(p.settings); statErr == nil || v.p != (pairing{}) {
		t.Fatal("settings or association written")
	}
}

func TestClaudeConnectNeedsConsentForForeignProvider(t *testing.T) {
	p := claudeTestPaths(t)
	os.MkdirAll(p.dir, 0700)
	const before = `{"env":{"ANTHROPIC_API_KEY":"theirs"}}`
	os.WriteFile(p.settings, []byte(before), 0600)
	install := func(context.Context, bool, desktopProgress) (string, error) {
		t.Fatal("installed before consent")
		return "", nil
	}
	err := setupClaude(context.Background(), "claude-connect", p, "/helper", setupOptions{yes: true}, bufio.NewReader(strings.NewReader("")), relay{}, &memoryVault{}, install)
	if got, _ := os.ReadFile(p.settings); err == nil || string(got) != before {
		t.Fatal(err, string(got))
	}
}

func TestClaudeDeviceGroup(t *testing.T) {
	if g, ok := pairingGroup(claudeGroupID); !ok || g.label != claudeGroupLabel {
		t.Fatal("Claude group rejected")
	}
	if _, ok := groupForID(claudeGroupID); ok {
		t.Fatal("Claude group offered for Codex")
	}
	if !strings.Contains(pairingURL("register", "ABCD-EFGH-IJKL", claudeGroupID), "group=18") {
		t.Fatal("group missing from pairing URL")
	}
}

func TestClaudeProbe(t *testing.T) {
	for _, tc := range []struct {
		body string
		ok   bool
	}{{`{"type":"message","id":"msg_1"}`, true}, {`{"type":"error"}`, false}} {
		r := mockRelay(t, func(w http.ResponseWriter, q *http.Request) {
			if q.URL.Path != "/v1/messages" || q.Header.Get("X-Api-Key") != "k" || q.Header.Get("Anthropic-Version") == "" {
				t.Fatal("unexpected probe", q.URL.Path, q.Header)
			}
			w.Write([]byte(tc.body))
		})
		if err := r.claudeProbe(context.Background(), "k", "claude-haiku-4-5"); (err == nil) != tc.ok {
			t.Fatal(tc.body, err)
		}
	}
}
