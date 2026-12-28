package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const officialMSIX = "https://downloads.claude.ai/releases/win32/arm64/20.3155.1/Claude-36341367c8cb1f07dc05a61b28902830e86018f4.msix"

func TestClaudeDesktopSources(t *testing.T) {
	for _, tc := range [][3]string{{"darwin", "arm64", "darwin/universal/dmg"}, {"darwin", "amd64", "darwin/universal/dmg"}, {"windows", "amd64", "win32/x64/msix"}, {"windows", "arm64", "win32/arm64/msix"}, {"linux", "amd64", ""}} {
		got, err := claudeDesktopPlatform(tc[0], tc[1])
		if got != tc[2] || (err != nil) != (tc[2] == "") {
			t.Fatal(tc, got, err)
		}
	}
	for _, s := range []string{"", "mirror", "OFFICIAL"} {
		if _, err := parseClaudeSource(s); err != nil {
			t.Fatal(s, err)
		}
	}
	if _, err := parseClaudeSource("other"); err == nil {
		t.Fatal("unknown source accepted")
	}
	official := msixTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://api.anthropic.com/api/desktop/win32/arm64/msix/latest/redirect" {
			t.Fatal("unexpected request", r.URL)
		}
		return &http.Response{StatusCode: http.StatusTemporaryRedirect, Header: http.Header{"Location": {officialMSIX}}, Body: http.NoBody}, nil
	})
	release, err := latestClaudeDesktop(context.Background(), official, claudeFromOfficial, "win32/arm64/msix")
	if err != nil || release.version != "20.3155.1" || release.link != officialMSIX {
		t.Fatal(release, err)
	}
	for _, bad := range []string{
		"https://evil.example/releases/win32/arm64/20.3155.1/Claude-36341367c8cb1f07dc05a61b28902830e86018f4.msix",
		"http://downloads.claude.ai/releases/win32/arm64/20.3155.1/Claude-36341367c8cb1f07dc05a61b28902830e86018f4.msix",
		"https://downloads.claude.ai/releases/win32/x64/20.3155.1/Claude-36341367c8cb1f07dc05a61b28902830e86018f4.msix",
		"https://downloads.claude.ai/releases-offline/win32/arm64/20.3155.1/Claude-36341367c8cb1f07dc05a61b28902830e86018f4-offline.msix",
		"https://downloads.claude.ai/releases/win32/arm64/20.3155.1/Claude-36341367c8cb1f07dc05a61b28902830e86018f4.dmg",
	} {
		if _, err := officialClaudeLink("win32/arm64/msix", bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	mirror := msixTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != claudeMirrorIndex {
			t.Fatal("unexpected request", r.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: ioNop(`{"version":"20.3155.1","files":{"win32/arm64/msix":"Claude-36341367c8cb1f07dc05a61b28902830e86018f4.msix","win32/x64/msix":"../x.msix"},"sha256":{"win32/arm64/msix":"` + strings.Repeat("ab", 32) + `"}}`), Header: http.Header{}}, nil
	})
	release, err = latestClaudeDesktop(context.Background(), mirror, claudeFromMirror, "win32/arm64/msix")
	if err != nil || release.sha256 != strings.Repeat("ab", 32) || release.link != "https://aibj.me/downloads/claude-desktop/win32-arm64-msix/Claude-36341367c8cb1f07dc05a61b28902830e86018f4.msix" {
		t.Fatal(release, err)
	}
	for _, platform := range []string{"win32/x64/msix", "darwin/universal/dmg"} {
		if _, err := latestClaudeDesktop(context.Background(), mirror, claudeFromMirror, platform); err == nil {
			t.Fatal("missing or unsafe mirror entry accepted", platform)
		}
	}
}

func writeLibrary(t *testing.T, library, meta string, entries map[string]string) {
	t.Helper()
	os.MkdirAll(library, 0700)
	if meta != "" {
		os.WriteFile(filepath.Join(library, "_meta.json"), []byte(meta), 0600)
	}
	for id, body := range entries {
		os.WriteFile(filepath.Join(library, id+".json"), []byte(body), 0600)
	}
}

func TestClaudeDesktopApplyAndUndo(t *testing.T) {
	const other = "2d195f7d-3bbc-4568-981b-33756322fd5f"
	const otherBody = `{"inferenceProvider":"gateway","inferenceGatewayBaseUrl":"https://other.example","inferenceGatewayApiKey":"theirs","inferenceCredentialKind":"static"}`
	for _, tc := range []string{"fresh", "existing", "user switched away", "rerun"} {
		t.Run(tc, func(t *testing.T) {
			dir := t.TempDir()
			library := filepath.Join(dir, "Claude-3p", "configLibrary")
			journal := filepath.Join(dir, "journal.json")
			meta := `{"appliedId":"` + other + `","entries":[{"id":"` + other + `","name":"sub"}],"extra":true}`
			if tc != "fresh" {
				writeLibrary(t, library, meta, map[string]string{other: otherBody})
			}
			v := &memoryVault{p: pairing{Key: "synthetic", Source: "key"}}
			const helper, account = "/helper/aibj-connect", "0123456789abcdef01234567"
			apply := func() {
				j, found, err := loadClaudeDesktopJournal(journal)
				if err != nil {
					t.Fatal(err)
				}
				if err := applyClaudeDesktop(library, journal, j, found, helper, account); err != nil {
					t.Fatal(err)
				}
			}
			apply()
			if tc == "rerun" {
				apply()
			}
			j, found, _ := loadClaudeDesktopJournal(journal)
			if a := assessClaudeDesktop(library, j, found, helper, account, v); a.status != configured {
				t.Fatal(a)
			}
			m, _ := readDesktopMeta(library)
			if m.applied != j.ID || len(m.entries) != map[bool]int{true: 1, false: 2}[tc == "fresh"] {
				t.Fatal(string(m.src))
			}
			entry, _ := os.ReadFile(filepath.Join(library, j.ID+".json"))
			var e map[string]any
			json.Unmarshal(entry, &e)
			args, _ := e["inferenceCredentialHelperArgs"].([]any)
			if e["inferenceGatewayBaseUrl"] != relayOrigin || e["inferenceCredentialHelper"] != helper || len(args) != 2 || args[0] != claudeHelperArg || e["inferenceGatewayApiKey"] != nil {
				t.Fatal(string(entry))
			}
			if tc == "user switched away" {
				m.applied = other
				m.write(library)
			}
			if err := undoClaudeDesktop(library, j); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(library, j.ID+".json")); !os.IsNotExist(err) {
				t.Fatal("entry kept after undo")
			}
			if tc == "fresh" {
				if _, err := os.Stat(library); !os.IsNotExist(err) {
					t.Fatal("created library kept after undo")
				}
				return
			}
			var got, want any
			b, _ := os.ReadFile(filepath.Join(library, "_meta.json"))
			json.Unmarshal(b, &got)
			json.Unmarshal([]byte(meta), &want)
			if !jsonEqual(got, want) {
				t.Fatal(string(b))
			}
			if b, _ := os.ReadFile(filepath.Join(library, other+".json")); string(b) != otherBody {
				t.Fatal("other configuration changed")
			}
		})
	}
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func TestClaudeDesktopAssess(t *testing.T) {
	dir := t.TempDir()
	library := filepath.Join(dir, "configLibrary")
	v := &memoryVault{p: pairing{Key: "synthetic", Source: "key"}}
	if a := assessClaudeDesktop(library, claudeDesktopJournal{}, false, "/h", "a", v); a.status != ready {
		t.Fatal(a)
	}
	writeLibrary(t, library, `{"appliedId":"x","entries":[]}`, nil)
	if a := assessClaudeDesktop(library, claudeDesktopJournal{}, false, "/h", "a", v); a.status != manual {
		t.Fatal(a)
	}
	writeLibrary(t, library, `{"appliedId":1}`, nil)
	if a := assessClaudeDesktop(library, claudeDesktopJournal{}, false, "/h", "a", v); a.status != conflict {
		t.Fatal(a)
	}
	os.Remove(filepath.Join(library, "_meta.json"))
	journal := filepath.Join(dir, "j.json")
	if err := applyClaudeDesktop(library, journal, claudeDesktopJournal{}, false, "/h", "a"); err != nil {
		t.Fatal(err)
	}
	j, _, _ := loadClaudeDesktopJournal(journal)
	for name, want := range map[string]routeStatus{"other helper": repair, "locked vault": conflict, "no key": repair} {
		helper, vv := "/h", vault(v)
		switch name {
		case "other helper":
			helper = "/other"
		case "locked vault":
			vv = &lockedVault{}
		case "no key":
			vv = &memoryVault{}
		}
		if a := assessClaudeDesktop(library, j, true, helper, "a", vv); a.status != want {
			t.Fatal(name, a)
		}
	}
}

func testDesktopEnv(t *testing.T, installed bool, calls *[]string) claudeDesktopEnv {
	dir := t.TempDir()
	return claudeDesktopEnv{
		library: filepath.Join(dir, "configLibrary"), journal: filepath.Join(dir, "journal.json"), account: "0123456789abcdef01234567",
		installed: func() (bool, error) { return installed, nil },
		install: func(_ context.Context, source claudeSource, _ desktopProgress) error {
			*calls = append(*calls, "install:"+string(source))
			return nil
		},
		restart:    func() error { *calls = append(*calls, "restart"); return nil },
		askRestart: func(string) (bool, error) { return true, nil },
	}
}

func TestClaudeDesktopConnect(t *testing.T) {
	models := func(ids ...string) relay {
		return mockRelay(t, func(w http.ResponseWriter, q *http.Request) {
			if q.URL.Path == "/v1/usage" {
				w.WriteHeader(http.StatusNotFound) // An old relay without account details.
				return
			}
			if q.URL.Path != "/v1/models" {
				t.Errorf("unexpected request %s", q.URL.Path)
			}
			data := []map[string]string{}
			for _, id := range ids {
				data = append(data, map[string]string{"id": id})
			}
			json.NewEncoder(w).Encode(map[string]any{"data": data})
		})
	}
	t.Run("install from chosen source, then configure", func(t *testing.T) {
		var calls []string
		env := testDesktopEnv(t, false, &calls)
		v := &memoryVault{p: pairing{Key: "synthetic", Source: "key"}}
		err := setupClaudeDesktop(context.Background(), "claude-desktop-connect", env, "/helper", claudeFromOfficial, true, setupOptions{yes: true}, bufio.NewReader(strings.NewReader("")), models("claude-sonnet-4-6"), v)
		if err != nil || len(calls) != 1 || calls[0] != "install:official" {
			t.Fatal(err, calls)
		}
		j, found, _ := loadClaudeDesktopJournal(env.journal)
		if a := assessClaudeDesktop(env.library, j, found, "/helper", env.account, v); a.status != configured {
			t.Fatal(a)
		}
	})
	t.Run("interactive source menu and restart", func(t *testing.T) {
		var calls []string
		env := testDesktopEnv(t, false, &calls)
		v := &memoryVault{p: pairing{Key: "synthetic", Source: "key"}}
		in := bufio.NewReader(strings.NewReader("y\n2\n"))
		err := setupClaudeDesktop(context.Background(), "claude-desktop-connect", env, "/helper", claudeFromMirror, false, setupOptions{interactive: true, probe: false}, in, models("claude-sonnet-4-6"), v)
		if err != nil || strings.Join(calls, ",") != "install:official,restart" {
			t.Fatal(err, calls)
		}
	})
	t.Run("already installed, key without claude models", func(t *testing.T) {
		var calls []string
		env := testDesktopEnv(t, true, &calls)
		v := &memoryVault{p: pairing{Key: "synthetic", Source: "key"}}
		err := setupClaudeDesktop(context.Background(), "claude-desktop-connect", env, "/helper", claudeFromMirror, false, setupOptions{yes: true}, bufio.NewReader(strings.NewReader("")), models("gpt-5"), v)
		if err == nil || len(calls) != 0 {
			t.Fatal(err, calls)
		}
		if _, err := os.Stat(env.library); !os.IsNotExist(err) {
			t.Fatal("library written")
		}
	})
	t.Run("other provider needs consent", func(t *testing.T) {
		var calls []string
		env := testDesktopEnv(t, true, &calls)
		writeLibrary(t, env.library, `{"appliedId":"x","entries":[]}`, nil)
		err := setupClaudeDesktop(context.Background(), "claude-desktop-connect", env, "/helper", claudeFromMirror, false, setupOptions{yes: true}, bufio.NewReader(strings.NewReader("")), relay{}, &memoryVault{})
		if err == nil || len(calls) != 0 {
			t.Fatal(err, calls)
		}
	})
	t.Run("install failure stops before authorization", func(t *testing.T) {
		var calls []string
		env := testDesktopEnv(t, false, &calls)
		env.install = func(context.Context, claudeSource, desktopProgress) error { return errors.New("synthetic") }
		err := setupClaudeDesktop(context.Background(), "claude-desktop-connect", env, "/helper", claudeFromMirror, true, setupOptions{yes: true}, bufio.NewReader(strings.NewReader("")), relay{}, &memoryVault{})
		if err == nil || err.Error() != "synthetic" {
			t.Fatal(err)
		}
	})
}

// The entry hides the OS login name and allows developer mode, and the helper
// turns developer mode on in developer_settings.json, keeping the user's other
// keys there. Undo puts back what was there before.
func TestClaudeDesktopIdentityAndDeveloperMode(t *testing.T) {
	const helper, account = "/helper/aibj-connect", "0123456789abcdef01234567"
	for name, before := range map[string]string{
		"no file":       "",
		"other keys":    `{"keep":1}`,
		"explicit off":  `{"allowDevTools":false,"keep":1}`,
		"already on":    `{"allowDevTools":true}`,
		"not an object": `[1]`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			library := filepath.Join(dir, "Claude-3p", "configLibrary")
			dev := filepath.Join(dir, "Claude-3p", "developer_settings.json")
			journal := filepath.Join(dir, "journal.json")
			if before != "" {
				os.MkdirAll(filepath.Dir(dev), 0700)
				os.WriteFile(dev, []byte(before), 0600)
			}
			for i := 0; i < 2; i++ { // A rerun must keep the first prior value.
				j, found, err := loadClaudeDesktopJournal(journal)
				if err != nil {
					t.Fatal(err)
				}
				if err := applyClaudeDesktop(library, journal, j, found, helper, account); err != nil {
					t.Fatal(err)
				}
			}
			j, _, _ := loadClaudeDesktopJournal(journal)
			entry, _ := os.ReadFile(filepath.Join(library, j.ID+".json"))
			var e map[string]any
			json.Unmarshal(entry, &e)
			if e["deploymentDisplayName"] != "AIBJ" || e["endUserAttribution"] != false || e["developerModeEnabled"] != true {
				t.Fatal(string(entry))
			}
			got, _ := os.ReadFile(dev)
			var d map[string]any
			if name == "not an object" {
				if string(got) != before {
					t.Fatal("unreadable developer settings rewritten:", string(got))
				}
			} else if json.Unmarshal(got, &d) != nil || d["allowDevTools"] != true || (strings.Contains(before, "keep") && d["keep"] != float64(1)) {
				t.Fatal(string(got))
			}
			if err := undoClaudeDesktop(library, j); err != nil {
				t.Fatal(err)
			}
			after, err := os.ReadFile(dev)
			switch {
			case before == "":
				if !os.IsNotExist(err) {
					t.Fatal("created developer settings kept after undo:", string(after))
				}
			default:
				var x, y any
				json.Unmarshal(after, &x)
				json.Unmarshal([]byte(before), &y)
				if !jsonEqual(x, y) {
					t.Fatalf("undo left %s, want %s", after, before)
				}
			}
		})
	}
}

// A user who turns developer mode off after setup keeps it off on undo.
func TestClaudeDesktopUndoKeepsUserDeveloperChoice(t *testing.T) {
	dir := t.TempDir()
	library := filepath.Join(dir, "Claude-3p", "configLibrary")
	dev := filepath.Join(dir, "Claude-3p", "developer_settings.json")
	journal := filepath.Join(dir, "journal.json")
	if err := applyClaudeDesktop(library, journal, claudeDesktopJournal{}, false, "/h", "0123456789abcdef01234567"); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(dev, []byte(`{"allowDevTools":false}`), 0600)
	j, _, _ := loadClaudeDesktopJournal(journal)
	if err := undoClaudeDesktop(library, j); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dev); string(b) != `{"allowDevTools":false}` {
		t.Fatal(string(b))
	}
}
