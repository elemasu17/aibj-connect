package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	toml "github.com/pelletier/go-toml/v2"
)

func TestManualAuthChoice(t *testing.T) {
	for _, tc := range []struct {
		input, requested, expected string
		saved                      pairing
	}{
		{"1\n", "", "login", pairing{}}, {"2\n", "", "register", pairing{}}, {"3\n", "", "key", pairing{}},
		{"\n", "", "register", pairing{}}, {"", "", "", pairing{}}, {"q\n", "", "", pairing{}}, {"0\n", "", "", pairing{}},
		{"9\n3\n", "", "key", pairing{}}, {"", "device", "device", pairing{}},
		{"", "key", "key", pairing{}}, {"", "other", "", pairing{}},
		{"", "", "key", pairing{Key: "synthetic", Source: "key"}}, {"", "device", "", pairing{Key: "synthetic", Source: "key"}},
		{"", "", "device", pairing{Device: "legacy-pending"}},
	} {
		got, e := authChoice(bufio.NewReader(strings.NewReader(tc.input)), tc.requested, tc.saved, false)
		if got != tc.expected || (e != nil) != (tc.expected == "") {
			t.Fatalf("requested=%q expected=%q got=%q error=%v", tc.requested, tc.expected, got, e)
		}
	}
}

func TestAuthorizedKeyAppliesConfigWithoutSecondApplicationPrompt(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config.toml")
	state := filepath.Join(dir, "undo.json")
	v := &memoryVault{p: pairing{Key: "synthetic-authorized-key", Source: "device"}}
	modelRequests, probeRequests := 0, 0
	r := mockRelay(t, func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/v1/models" {
			modelRequests++
			json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "synthetic-model"}}})
			return
		}
		if q.URL.Path == "/v1/responses" {
			probeRequests++
			t.Error("paid probe must stay opt-in")
		}
		http.Error(w, "unexpected request", http.StatusBadRequest)
		t.Errorf("unexpected request %s", q.URL.Path)
	})
	err := setupGateway(context.Background(), "connect", config, state,
		setupOptions{}, bufio.NewReader(strings.NewReader("y\n")),
		r, v)
	if err != nil {
		t.Fatal(err)
	}
	if modelRequests != 1 || probeRequests != 0 {
		t.Fatalf("models=%d probes=%d", modelRequests, probeRequests)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyAppliedConfig(config, state, "synthetic-model", exe); err != nil {
		t.Fatal(err)
	}
	if err := verifyAppliedConfig(config, state, "synthetic-model", "/other/helper"); err == nil {
		t.Fatal("wrong helper accepted")
	}
	src, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	record, found, err := loadJournal(state)
	if err != nil || !found || digest(src) != record.After {
		t.Fatalf("missing durable applied state: %v", err)
	}
}

func TestConsoleInputDoesNotConsumeTheNextAnswer(t *testing.T) {
	for _, end := range []string{"\r", "\n", "\r\n"} {
		in := bufio.NewReader(&consoleInput{source: strings.NewReader(end + "3" + end + "y" + end + "n" + end)})
		if method, err := accountKeys(in, io.Discard); err != nil || method != "register" {
			t.Fatal(method, err)
		}
		if group, err := menuKeys(in, io.Discard, []string{"a", "b", "c"}, 0); err != nil || group != 2 {
			t.Fatal(group, err)
		}
		if !confirm(in, "first") || confirm(in, "second") {
			t.Fatal("console input consumed another answer")
		}
	}
}

func TestCompletionAfterConfigReadback(t *testing.T) {
	for _, tc := range []struct {
		name, action string
		options      setupOptions
		browserFails bool
		dialogFails  bool
		restartNow   bool
		restartFails bool
		wantOpen     bool
		wantLinks    bool
		wantErr      bool
	}{
		{name: "restart now", action: "connect", options: setupOptions{interactive: true}, restartNow: true, wantOpen: true, wantLinks: true},
		{name: "restart later", action: "connect", options: setupOptions{interactive: true}, wantOpen: true, wantLinks: true},
		{name: "restart failed", action: "connect", options: setupOptions{interactive: true}, restartNow: true, restartFails: true, wantOpen: true, wantLinks: true},
		{name: "terminal confirmation", action: "connect", options: setupOptions{interactive: true}, dialogFails: true, restartNow: true, wantOpen: true, wantLinks: true},
		{name: "terminal default", action: "connect", options: setupOptions{interactive: true}, dialogFails: true, wantOpen: true, wantLinks: true},
		{name: "browser unavailable", action: "connect", options: setupOptions{interactive: true}, browserFails: true, wantOpen: true, wantLinks: true},
		{name: "automatic", action: "connect", options: setupOptions{interactive: true, yes: true}, wantLinks: true},
		{name: "redirected", action: "connect", wantLinks: true},
		{name: "setup failed", action: "connect", options: setupOptions{interactive: true, model: "unavailable"}, wantErr: true},
		{name: "test only", action: "test", options: setupOptions{interactive: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			config, state := filepath.Join(dir, "config.toml"), filepath.Join(dir, "undo.json")
			capture, err := os.CreateTemp(dir, "messages-*")
			if err != nil {
				t.Fatal(err)
			}
			original := os.Stderr
			os.Stderr = capture
			t.Cleanup(func() { os.Stderr = original; capture.Close() })
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			opens := 0
			tc.options.openBrowser = func(u string) error {
				opens++
				if u != completionURL {
					t.Fatalf("unexpected URL: %s", u)
				}
				if err := verifyAppliedConfig(config, state, "available", exe); err != nil {
					t.Fatalf("browser opened before configuration was ready: %v", err)
				}
				if tc.browserFails {
					return errors.New("simulated browser failure")
				}
				return nil
			}
			questions, restarts := 0, 0
			tc.options.askRestart = func(question string) (bool, error) {
				questions++
				if err := verifyAppliedConfig(config, state, "available", exe); err != nil {
					t.Fatalf("restart offered before successful configuration: %v", err)
				}
				if !strings.Contains(question, "需要重启 ChatGPT 客户端，配置才能生效。是否现在重启？") || !strings.Contains(question, "强制退出") {
					t.Fatalf("unexpected restart prompt: %q", question)
				}
				if tc.dialogFails {
					return false, errors.New("dialog unavailable")
				}
				return tc.restartNow, nil
			}
			tc.options.restart = func() error {
				restarts++
				if questions != 1 || !tc.restartNow {
					t.Fatal("restart without confirmation")
				}
				if tc.restartFails {
					return errors.New("synthetic restart failure")
				}
				return nil
			}
			v := &memoryVault{p: pairing{Key: "synthetic-test-key", Source: "key"}}
			r := mockRelay(t, func(w http.ResponseWriter, q *http.Request) {
				if q.URL.Path != "/v1/models" {
					t.Errorf("unexpected network call %s", q.URL.Path)
				}
				fmt.Fprint(w, `{"data":[{"id":"available"}]}`)
			})
			input := "n\n"
			if tc.action == "connect" {
				input = "y\nn\n"
				if tc.dialogFails && tc.restartNow {
					input = "y\ny\nn\n"
				} else if tc.dialogFails {
					input = "y\n\nn\n"
				}
			}
			if tc.action == "test" {
				if err := applyConfig(config, state, "available", exe); err != nil {
					t.Fatal(err)
				}
			}
			err = setupGateway(context.Background(), tc.action, config, state, tc.options, bufio.NewReader(strings.NewReader(input)), r, v)
			if (err != nil) != tc.wantErr || (opens == 1) != tc.wantOpen || opens > 1 {
				t.Fatalf("setup err=%v browser opens=%d", err, opens)
			}
			if (questions == 1) != tc.wantOpen || questions > 1 || (restarts == 1) != tc.restartNow || restarts > 1 {
				t.Fatalf("restart questions=%d attempts=%d", questions, restarts)
			}
			if _, err := capture.Seek(0, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			log, err := io.ReadAll(capture)
			if err != nil {
				t.Fatal(err)
			}
			out := string(log)
			if strings.Contains(out, "-key") || strings.Contains(out, "请求已验证") {
				t.Fatal("disclosed a key fragment or reported an unverified request")
			}
			started := tc.restartNow && !tc.restartFails
			if strings.Contains(out, "ChatGPT 客户端已启动") != started ||
				strings.Contains(out, "未能自动重启") != tc.restartFails ||
				strings.Contains(out, "完全退出并重新打开 ChatGPT") != (tc.wantLinks && !started) {
				t.Fatalf("unexpected restart result %q", out)
			}
			if strings.Contains(out, completionURL) != tc.wantLinks || strings.Contains(out, accountURL) != tc.wantLinks ||
				strings.Contains(out, "请手动打开上方接入完成页") != tc.browserFails {
				t.Fatalf("unexpected messages %q", out)
			}
			if tc.wantLinks && !tc.options.yes && strings.Index(out, completionURL) > strings.Index(out, "发送一次极短") {
				t.Fatal("completion should precede the optional probe")
			}
			if tc.wantOpen && strings.LastIndex(out, "ChatGPT 客户端") > strings.Index(out, "发送一次极短") {
				t.Fatal("restart should precede the optional probe")
			}
		})
	}
}

func TestActivationCompletesBeforeAutomaticApply(t *testing.T) {
	for _, tc := range []struct {
		name                           string
		options                        setupOptions
		input                          string
		wantAck, wantModels, wantProbe int
	}{
		{"EOF before consent", setupOptions{}, "", 0, 0, 0},
		{"after consent and EOF", setupOptions{}, "y\n", 1, 1, 0},
		{"unattended setup", setupOptions{yes: true}, "", 1, 1, 0},
		{"explicit paid test", setupOptions{yes: true, probe: true}, "", 1, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			config, state := filepath.Join(dir, "config.toml"), filepath.Join(dir, "undo.json")
			const key = "synthetic-approved-key"
			v := &memoryVault{p: pairing{Device: "pending-device", Key: key, Group: 12}}
			acks, models, probes := 0, 0, 0
			r := mockRelay(t, func(w http.ResponseWriter, q *http.Request) {
				switch q.URL.Path {
				case "/api/v1/auth/codex-device/ack":
					acks++
					envelope(w, map[string]string{"status": "active"})
				case "/v1/models":
					models++
					if v.p.Device != "" || q.Header.Get("Authorization") != "Bearer "+key {
						t.Error("activated key expected")
					}
					fmt.Fprint(w, `{"data":[{"id":"synthetic-model"}]}`)
				case "/v1/responses":
					probes++
					if _, err := os.Stat(config); err != nil {
						t.Error("probe before config applied")
					}
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"synthetic\",\"status\":\"completed\"}}\n\n")
				default:
					t.Errorf("unexpected request %s", q.URL.Path)
					http.NotFound(w, q)
				}
			})
			err := setupGateway(context.Background(), "connect", config, state, tc.options, bufio.NewReader(strings.NewReader(tc.input)), r, v)
			if (err != nil) != (tc.wantAck == 0) || acks != tc.wantAck || models != tc.wantModels || probes != tc.wantProbe {
				t.Fatalf("err=%v ack=%d models=%d probes=%d", err, acks, models, probes)
			}
			_, exists, err := readOptional(config)
			if err != nil || exists != (tc.wantAck == 1) {
				t.Fatal("unexpected configuration state")
			}
		})
	}
}

func TestAccountMenuArrows(t *testing.T) {
	for _, tc := range []struct{ keys, want string }{
		{"\r", "register"}, {"\x1b[A\r", "login"}, {"\x1bOB\r", "key"},
		{"\x1b[B\x1b[A\r", "register"}, {"1\r", "login"}, {"2\r", "register"}, {"3\r", "key"}, {"3\x1bOA\r", "register"},
		{"q", ""}, {"0", ""}, {"\x03", ""}, {"\x04", ""}, {"", ""},
	} {
		var out bytes.Buffer
		got, err := accountKeys(bufio.NewReader(strings.NewReader(tc.keys)), &out)
		if got != tc.want || (tc.want == "" && !errors.Is(err, errMenuCanceled)) || (tc.want != "" && err != nil) {
			t.Errorf("keys=%q: selected %q, error %v", tc.keys, got, err)
		}
	}
}

func TestBrowserAccountIntent(t *testing.T) {
	if accountURL != "https://z.aibj.me/redeem" || completionURL != "https://aibj.me/codex/complete" {
		t.Fatalf("incorrect completion or account link: %s, %s", completionURL, accountURL)
	}
	const code = "ABCD-EFGH-IJKL"
	for _, tc := range []struct{ method, query string }{
		{"login", "?group=12&groups=1&intent=login"}, {"register", "?group=12&groups=1&intent=register"}, {"device", "?group=12&groups=1"}, {"unknown", "?group=12&groups=1"},
	} {
		want := "https://z.aibj.me/codex/connect" + tc.query + "#" + code
		if got := pairingURL(tc.method, code, 12); got != want {
			t.Errorf("%s: got %q, want %q", tc.method, got, want)
		}
	}
}

func TestConsoleGroupSelection(t *testing.T) {
	wantLabels := []string{"稳定020（推荐分组）", "稳定015（均衡分组）", "特惠010（可能会断货）"}
	for i, group := range deviceGroups {
		got, err := groupArgument(group.slug)
		if err != nil || got != group.id || group.label != wantLabels[i] {
			t.Fatalf("unexpected group option: %v", group)
		}
	}
	for _, tc := range []struct {
		keys string
		want int
	}{
		{"\r", 12}, {"1\r", 12}, {"2\r", 11}, {"3\r", 9},
		{"\x1b[B\r", 11}, {"\x1b[B\x1b[B\r", 9}, {"q", 0},
	} {
		i, err := menuKeys(bufio.NewReader(strings.NewReader(tc.keys)), io.Discard, wantLabels, 0)
		if tc.want == 0 {
			if !errors.Is(err, errMenuCanceled) {
				t.Fatal("quit was ignored")
			}
		} else if err != nil || deviceGroups[i].id != tc.want {
			t.Fatalf("keys %q: %v %v", tc.keys, i, err)
		}
	}
	if got, err := selectDeviceGroup(nil, false); err != nil || got != 12 {
		t.Fatal("noninteractive default must not read stdin")
	}
	if _, err := groupArgument("invalid"); err == nil {
		t.Fatal("accepted invalid group")
	}
	for _, tc := range []struct {
		saved     pairing
		arg, want int
		conflict  bool
	}{
		{pairing{}, 11, 11, false}, {pairing{Device: "pending", Group: 11}, 0, 11, false},
		{pairing{Device: "pending", Group: 11}, 11, 11, false}, {pairing{Device: "pending", Group: 11}, 12, 0, true},
		{pairing{Device: "legacy"}, 9, 0, false}, {pairing{Device: "legacy"}, 12, 0, true},
		{pairing{Key: "active", Group: 12}, 11, 0, true},
	} {
		got, err := resolveDeviceGroup(tc.saved, tc.arg, func() (int, error) { t.Fatal("unexpected prompt"); return 0, nil })
		if got != tc.want || (err != nil) != tc.conflict {
			t.Fatalf("%+v: got %v, %v", tc, got, err)
		}
	}
}

func TestManualKey(t *testing.T) {
	const key = "synthetic-relay-key"
	for _, tc := range []struct {
		name          string
		group, readOK bool
		input         string
		status        int
		ok            bool
	}{
		{"normal", true, true, key, 200, true}, {"group unconfirmed", false, true, key, 200, false},
		{"input canceled", true, false, key, 200, false}, {"empty key", true, true, "", 200, false},
		{"control character", true, true, key + "\n", 200, false}, {"unauthorized", true, true, key, 401, false}, {"unavailable", true, true, key, 503, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := new(memoryVault)
			reads, requests := 0, 0
			r := mockRelay(t, func(w http.ResponseWriter, q *http.Request) {
				requests++
				if q.Method != "GET" || q.URL.Path != "/v1/models" || q.Header.Get("Authorization") != "Bearer "+key {
					t.Error("unexpected request")
				}
				w.WriteHeader(tc.status)
				if tc.status == 200 {
					fmt.Fprint(w, `{"data":[{"id":"allowed"}]}`)
				} else {
					fmt.Fprint(w, key)
				}
			})
			input := []byte(tc.input)
			read := func() ([]byte, error) {
				reads++
				if !tc.readOK {
					return input, errors.New(key)
				}
				return input, nil
			}
			got, ids, e := importKey(context.Background(), r, v, tc.group, read)
			if (e == nil) != tc.ok {
				t.Fatalf("ok=%t error=%v", tc.ok, e)
			}
			if tc.ok {
				if got != key || v.p.Source != "key" || v.p.Key != key || len(ids) != 1 || requests != 1 {
					t.Fatal("missing validated key")
				}
			} else if got != "" || v.p.Key != "" || strings.Contains(e.Error(), key) {
				t.Fatal("invalid input persisted or reported")
			}
			if !tc.group && (reads != 0 || requests != 0) {
				t.Fatal("unconfirmed group accessed key")
			}
			if reads > 0 && !bytes.Equal(input, make([]byte, len(input))) {
				t.Fatal("retained input buffer")
			}
		})
	}
}

func TestDeviceGroups(t *testing.T) {
	const code = "ABCD-EFGH-IJKL"
	if pairingURL("login", code, 0) != "https://z.aibj.me/codex/connect?intent=login#"+code {
		t.Fatal("legacy link must keep the pending session's original group")
	}
	for _, tc := range []struct {
		selected, returned int
		accepted           bool
	}{
		{12, 12, true}, {11, 11, true}, {9, 9, true}, {12, 9, false}, {11, 12, false}, {9, 11, false}, {12, 0, false},
		{0, 12, false}, {0, 9, true},
	} {
		v := &memoryVault{p: pairing{Group: tc.selected, Device: "synthetic-device-code", User: code, Deadline: time.Now().Add(time.Hour), Interval: 1}}
		r := mockRelay(t, func(w http.ResponseWriter, q *http.Request) {
			switch q.URL.Path {
			case "/api/v1/auth/codex-device/token":
				envelope(w, map[string]any{"status": "approved", "api_key": "synthetic-local-key", "group_id": tc.returned})
			case "/api/v1/auth/codex-device/ack":
				if !tc.accepted {
					t.Fatal("acknowledged unexpected group")
				}
				envelope(w, map[string]string{"status": "active"})
			default:
				t.Fatal("unexpected request for a pending session")
			}
		})
		_, err := r.pair(context.Background(), v, tc.selected, func(_ string, selected int) {
			if selected != tc.selected {
				t.Fatal("incorrect capability on resumed device")
			}
		}, noWait)
		if (err == nil) != tc.accepted {
			t.Fatalf("selected=%d returned=%d: %v", tc.selected, tc.returned, err)
		}
	}
}

func TestMergeRetryUndo(t *testing.T) {
	d := t.TempDir()
	config := filepath.Join(d, "config.toml")
	state := filepath.Join(d, "undo.json")
	src := []byte("# top\n'model' = '''previous''' # keep\nmodel_provider = \"elsewhere\"\n[model_providers.other]\nname='keep'\n[tools]\nflag=true\n")
	if e := os.WriteFile(config, src, 0600); e != nil {
		t.Fatal(e)
	}
	helper := filepath.Join(d, "aibj connect")
	if e := applyConfig(config, state, "m1", helper); e != nil {
		t.Fatal(e)
	}
	b, _, _ := readOptional(config)
	if !bytes.Contains(b, []byte("# keep")) || !bytes.Contains(b, []byte("name='keep'")) {
		t.Fatal("comments or unknown tables changed")
	}
	var c map[string]any
	if e := toml.Unmarshal(b, &c); e != nil {
		t.Fatal(e)
	}
	def := c["model_providers"].(map[string]any)[providerID].(map[string]any)
	auth := def["auth"].(map[string]any)
	args := auth["args"].([]any)
	if c["model_provider"] != providerID || c["model"] != "m1" || def["base_url"] != "https://z.aibj.me/v1" || auth["command"] != helper || args[1] != digest([]byte(d))[:24] {
		t.Fatal("invalid provider configuration")
	}
	if e := applyConfig(config, state, "m1", helper); e != nil {
		t.Fatal(e)
	}
	edited := append(bytes.Clone(b), []byte("# user's change\n")...)
	if e := os.WriteFile(config, edited, 0600); e != nil {
		t.Fatal(e)
	}
	// Undo after an outside edit restores the original and backs up the edit.
	if e := undoConfig(config, state); e != nil {
		t.Fatal(e)
	}
	restored, _, _ := readOptional(config)
	if !bytes.Equal(restored, src) {
		t.Fatal("backup did not restore exact bytes")
	}
	if got := backedUp(t, state, "config.toml"); !bytes.Equal(got, edited) {
		t.Fatal("user edits must survive in the backup")
	}
}
func TestFreshAndUnsafeConfigs(t *testing.T) {
	d := t.TempDir()
	cfg := filepath.Join(d, "config.toml")
	state := filepath.Join(d, "undo.json")
	if err := applyConfig(cfg, state, "m1", "/test"); err != nil {
		t.Fatal(err)
	}
	if err := undoConfig(cfg, state); err != nil {
		t.Fatal(err)
	}
	if _, e := os.Stat(cfg); !errors.Is(e, os.ErrNotExist) {
		t.Fatal(e)
	}
	for _, src := range []string{"[invalid\n", "model=12\n"} {
		if _, e := newConfig([]byte(src), "m", "test", "scope"); e == nil {
			t.Fatal("unsafe input accepted")
		}
	}
}

type memoryVault struct {
	p       pairing
	failKey bool
}

func (m *memoryVault) load() (pairing, error) { return m.p, nil }
func (m *memoryVault) save(p pairing) error {
	if m.failKey && p.Key != "" {
		return errors.New("locked")
	}
	m.p = p
	return nil
}
func (m *memoryVault) clear() error               { m.p = pairing{}; return nil }
func noWait(context.Context, time.Duration) error { return nil }
func mockRelay(t *testing.T, fn http.HandlerFunc) relay {
	t.Helper()
	s := httptest.NewServer(fn)
	t.Cleanup(s.Close)
	return relay{s.URL, s.Client()}
}
func envelope(w http.ResponseWriter, data any) {
	json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
}
func TestPairRecoversFromSaveAndAckFailure(t *testing.T) {
	v := new(memoryVault)
	starts, tokens, acks := 0, 0, 0
	r := mockRelay(t, func(w http.ResponseWriter, q *http.Request) {
		if q.Method != "POST" || q.Header.Get("Authorization") != "" {
			t.Error("unexpected enrollment header")
		}
		switch q.URL.Path {
		case "/api/v1/auth/codex-device/start":
			if q.URL.Query().Get("groups") != "1" {
				t.Fatal("missing group-choice capability")
			}
			var request map[string]int
			if err := json.NewDecoder(q.Body).Decode(&request); err != nil || len(request) != 1 || request["group_id"] != 11 {
				t.Error("missing selected group in start request")
			}
			starts++
			envelope(w, map[string]any{"device_code": "synthetic-device-code", "user_code": "ABCD-EFGH-IJKL", "expires_in": 60, "interval": 1})
		case "/api/v1/auth/codex-device/token":
			tokens++
			if tokens == 1 {
				envelope(w, map[string]any{"status": "pending"})
				return
			}
			envelope(w, map[string]any{"status": "approved", "group_id": 11, "api_key": "synthetic-local-key"})
		case "/api/v1/auth/codex-device/ack":
			acks++
			if v.p.Key == "" {
				t.Error("ack before durable key")
			}
			if acks == 1 {
				http.Error(w, "unavailable", 503)
				return
			}
			envelope(w, map[string]string{"status": "active"})
		default:
			t.Error(q.URL.Path)
		}
	})
	check := func(code string, group int) {
		if code != "ABCD-EFGH-IJKL" || group != 11 {
			t.Error("user code")
		}
	}
	v.failKey = true
	if _, e := r.pair(context.Background(), v, 11, check, noWait); e == nil || acks != 0 || v.p.Device == "" || v.p.Group != 11 {
		t.Fatal("local save failure not preserved")
	}
	v.failKey = false
	if _, e := r.pair(context.Background(), v, 11, check, noWait); !errors.Is(e, httpStatus(503)) {
		t.Fatal(e)
	}
	key, e := r.pair(context.Background(), v, 11, check, noWait)
	if e != nil || key != "synthetic-local-key" || v.p.Device != "" {
		t.Fatal(e)
	}
	if _, e = r.pair(context.Background(), v, 11, check, noWait); e != nil || starts != 1 || tokens != 3 || acks != 2 {
		t.Fatalf("replay: %v, starts %d tokens %d ack %d", e, starts, tokens, acks)
	}
}
func TestExpiredAndWrongGroup(t *testing.T) {
	for _, scenario := range []string{"expired", "wrong group"} {
		t.Run(scenario, func(t *testing.T) {
			v := &memoryVault{p: pairing{Device: "synthetic-device-code", User: "ABCD-EFGH-IJKL", Interval: 1, Deadline: time.Now().Add(time.Hour)}}
			r := mockRelay(t, func(w http.ResponseWriter, q *http.Request) {
				if strings.HasSuffix(q.URL.Path, "ack") {
					t.Fatal("unexpected ack")
				}
				if scenario == "expired" {
					w.WriteHeader(410)
					return
				}
				envelope(w, map[string]any{"status": "approved", "api_key": "synthetic-key", "group_id": 8})
			})
			if _, e := r.pair(context.Background(), v, 0, func(string, int) {}, noWait); e == nil || v.p.Key != "" {
				t.Fatal("invalid pairing accepted")
			}
			if scenario == "expired" && v.p.Device != "" {
				t.Fatal("stale association retained")
			}
		})
	}
}
func TestStreamingProbe(t *testing.T) {
	for _, tc := range []struct {
		name, body, contentType string
		pass                    bool
	}{
		{"success", "event: response.completed\r\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_mock\",\"status\":\"completed\"}}\r\n\r\n", "text/event-stream; charset=utf-8", true},
		{"partial", "event: response.completed\n\n", "text/event-stream", false},
		{"incomplete", "data: {\"type\":\"response.incomplete\"}\n\n", "text/event-stream", false},
		{"html", "<html>ok</html>", "text/html", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := mockRelay(t, func(w http.ResponseWriter, q *http.Request) {
				if q.Header.Get("Authorization") != "Bearer test-key" {
					t.Error("wrong key")
				}
				if q.URL.Path == "/v1/models" {
					fmt.Fprint(w, `{"data":[{"id":"available"}]}`)
					return
				}
				if q.URL.Path != "/v1/responses" || q.Method != "POST" {
					t.Error("wrong route")
				}
				w.Header().Set("Content-Type", tc.contentType)
				fmt.Fprint(w, tc.body)
			})
			if ids, e := r.models(context.Background(), "test-key"); e != nil || ids[0] != "available" {
				t.Fatal(e)
			}
			if (r.probe(context.Background(), "test-key", "available") == nil) != tc.pass {
				t.Fatal("unexpected probe result")
			}
		})
	}
}
