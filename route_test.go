package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	toml "github.com/pelletier/go-toml/v2"
)

type lockedVault struct{ memoryVault }

func (*lockedVault) load() (pairing, error) { return pairing{}, errors.New("synthetic-sensitive") }

func TestManagedRoute(t *testing.T) {
	d := t.TempDir()
	config := filepath.Join(d, "config.toml")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	unknown := filepath.Join(d, "synthetic-sensitive")
	marker := filepath.Join(d, "executed")
	if err := os.WriteFile(unknown, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	src, err := newConfig(nil, "available", exe, accountFor(config))
	if err != nil || bytes.Contains(src, []byte("requires_openai_auth")) {
		t.Fatal("unexpected auth configuration", err)
	}
	valid := &memoryVault{p: pairing{Key: "synthetic-sensitive", Source: "key"}}
	for _, tc := range []struct {
		name   string
		change func(root, p, auth table)
		v      vault
		want   routeStatus
	}{
		{"valid", nil, valid, configured},
		{"missing key", nil, &memoryVault{}, repair},
		{"pending", nil, &memoryVault{p: pairing{Key: "synthetic-sensitive", Device: "pending"}}, repair},
		{"locked", nil, &lockedVault{}, conflict},
		{"inactive", func(r, p, a table) { r["model_provider"] = "openai"; r["openai_base_url"] = relayBaseURL }, nil, repair},
		{"wrong endpoint", func(r, p, a table) { p["base_url"] = relayBaseURL + "/other" }, nil, repair},
		{"wire", func(r, p, a table) { p["wire_api"] = "chat" }, nil, repair},
		{"missing auth", func(r, p, a table) { delete(p, "auth") }, nil, repair},
		{"login", func(r, p, a table) { p["requires_openai_auth"] = true }, nil, repair},
		{"env", func(r, p, a table) { p["env_key"] = "synthetic-sensitive" }, nil, repair},
		{"token", func(r, p, a table) { p["experimental_bearer_token"] = "synthetic-sensitive" }, nil, repair},
		{"header", func(r, p, a table) { p["http_headers"] = table{"Authorization": "synthetic-sensitive"} }, nil, repair},
		{"oauth", func(r, p, a table) { p["gateway_oauth"] = table{} }, nil, repair},
		{"unknown command", func(r, p, a table) { a["command"] = unknown }, nil, repair},
		{"relative path", func(r, p, a table) { a["command"] = filepath.Base(exe) }, nil, repair},
		{"wrong case", func(r, p, a table) { delete(a, "command"); a["Command"] = exe }, nil, repair},
		{"wrong action", func(r, p, a table) { a["args"] = []string{"connect", accountFor(config)} }, nil, repair},
		{"wrong home", func(r, p, a table) {
			a["args"] = []string{"credential", accountFor(filepath.Join(d, "other", "config.toml"))}
		}, nil, repair},
		{"extra argument", func(r, p, a table) { a["args"] = []string{"credential", accountFor(config), "synthetic-sensitive"} }, nil, repair},
		{"missing args", func(r, p, a table) { delete(a, "args") }, nil, repair},
		{"working directory", func(r, p, a table) { a["cwd"] = d }, nil, repair},
		{"timeout", func(r, p, a table) { a["timeout_ms"] = 0 }, nil, repair},
		{"selected override", func(r, p, a table) {
			r["profile"] = "old"
			r["profiles"] = table{"old": table{"model_providers": table{providerID: table{"env_key": "other"}}}}
		}, nil, repair},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var root table
			if err := toml.Unmarshal(src, &root); err != nil {
				t.Fatal(err)
			}
			p := subtable(subtable(root, "model_providers"), providerID)
			if tc.change != nil {
				tc.change(root, p, subtable(p, "auth"))
			}
			b, err := toml.Marshal(root)
			if err != nil {
				t.Fatal(err)
			}
			// Matching the journal alone must not make an old configuration valid.
			s := configSnapshot{src: b, exists: true, record: journal{After: digest(b)}, found: true}
			a, err := s.assess(config, tc.v)
			if err != nil || a.status != tc.want || strings.Contains(a.message(), "synthetic-sensitive") {
				t.Fatalf("unexpected result %+v, %v", a, err)
			}
		})
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("untrusted helper ran")
	}
}

func TestRepairAndUndo(t *testing.T) {
	for _, tc := range []struct {
		name  string
		src   string
		stale bool
	}{
		{"built-in", "openai_base_url='" + relayBaseURL + "'\r\n# keep\r\n", false},
		{"third party", "model_provider='custom'\n[model_providers.custom]\nbase_url='" + relayBaseURL + "'\nenv_key='MY_API_KEY'\n", false},
		{"stale helper", "model='original'\n# keep\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			config, state := filepath.Join(dir, "config.toml"), filepath.Join(dir, "undo.json")
			if err := os.WriteFile(config, []byte(tc.src), 0600); err != nil {
				t.Fatal(err)
			}
			login := filepath.Join(dir, "auth.json")
			if err := os.WriteFile(login, []byte("synthetic-login"), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.stale {
				if err := applyConfig(config, state, "available", filepath.Join(dir, "old-helper")); err != nil {
					t.Fatal(err)
				}
			}
			initial, err := readSnapshot(config, state)
			if err != nil {
				t.Fatal(err)
			}
			requests := 0
			r := mockRelay(t, func(w http.ResponseWriter, q *http.Request) {
				requests++
				if q.URL.Path != "/v1/models" {
					t.Error("unexpected probe")
				}
				fmt.Fprint(w, `{"data":[{"id":"available"}]}`)
			})
			v := &memoryVault{p: pairing{Key: "synthetic-sensitive", Source: "key"}}
			invoke := func(action, input string, opts setupOptions) error {
				return setupGateway(context.Background(), action, config, state, opts, bufio.NewReader(strings.NewReader(input)), r, v)
			}
			if invoke("connect", "y\n", setupOptions{yes: true}) == nil ||
				invoke("connect", "n\n", setupOptions{reconfigure: true}) == nil ||
				invoke("test", "y\n", setupOptions{probe: true}) == nil || requests != 0 || initial.checkCurrent(config, state) != nil {
				t.Fatal("altered or tested an unconfirmed configuration")
			}
			if err := invoke("connect", "y\nn\n", setupOptions{reconfigure: true}); err != nil {
				t.Fatal(err)
			}
			fixed, err := readSnapshot(config, state)
			if err != nil {
				t.Fatal(err)
			}
			a, err := fixed.assess(config, v)
			if err != nil || a.status != configured || string(fixed.record.Before) != tc.src || !bytes.Contains(fixed.src, []byte(strings.Split(tc.src, "\n")[1])) {
				t.Fatal("repair did not preserve existing settings", a, err)
			}
			if err := invoke("connect", "", setupOptions{yes: true}); err != nil || requests != 1 || fixed.checkCurrent(config, state) != nil || v.p.Key != "synthetic-sensitive" {
				t.Fatal("repeat setup changed state", err)
			}
			if err := invoke("undo", "y\n", setupOptions{}); err != nil {
				t.Fatal(err)
			}
			if restored, err := os.ReadFile(config); err != nil || string(restored) != tc.src {
				t.Fatal("lost original configuration")
			}
			if b, err := os.ReadFile(login); err != nil || string(b) != "synthetic-login" {
				t.Fatal("login changed")
			}
			if _, err := os.Stat(state); !os.IsNotExist(err) {
				t.Fatal("undo journal not consumed")
			}
		})
	}
}

func TestRepairProtectsConcurrentChanges(t *testing.T) {
	dir := t.TempDir()
	config, state := filepath.Join(dir, "config.toml"), filepath.Join(dir, "undo.json")
	if err := os.WriteFile(config, []byte("openai_base_url='"+relayBaseURL+"'"), 0600); err != nil {
		t.Fatal(err)
	}
	change := []byte("# user's replacement\n")
	r := mockRelay(t, func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path != "/v1/models" {
			t.Error("unexpected probe")
		}
		if err := os.WriteFile(config, change, 0600); err != nil {
			t.Error(err)
		}
		fmt.Fprint(w, `{"data":[{"id":"available"}]}`)
	})
	v := &memoryVault{p: pairing{Key: "synthetic-sensitive", Source: "key"}}
	err := setupGateway(context.Background(), "connect", config, state, setupOptions{yes: true, reconfigure: true}, nil, r, v)
	if err == nil || !strings.Contains(err.Error(), "其他程序修改") {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(config); err != nil || !bytes.Equal(b, change) {
		t.Fatal("concurrent change lost")
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatal("unexpected undo record")
	}
}

func TestGatewayTestRequiresConfiguredModel(t *testing.T) {
	dir := t.TempDir()
	config, state := filepath.Join(dir, "config.toml"), filepath.Join(dir, "undo.json")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := applyConfig(config, state, "configured-model", exe); err != nil {
		t.Fatal(err)
	}
	v := &memoryVault{p: pairing{Key: "synthetic-sensitive", Source: "key"}}
	for _, tc := range []struct {
		model                       string
		probe, wantErr, wantRequest bool
	}{
		{"other-model", true, true, false},
		{"configured-model", false, false, false},
		{"configured-model", true, false, true},
	} {
		probes := 0
		r := mockRelay(t, func(w http.ResponseWriter, q *http.Request) {
			switch q.URL.Path {
			case "/v1/models":
				fmt.Fprintf(w, `{"data":[{"id":%q}]}`, tc.model)
			case "/v1/responses":
				probes++
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"synthetic\",\"status\":\"completed\"}}\n\n")
			default:
				t.Errorf("unexpected request %s", q.URL.Path)
			}
		})
		err := setupGateway(context.Background(), "test", config, state, setupOptions{yes: true, probe: tc.probe}, nil, r, v)
		if (err != nil) != tc.wantErr || (probes == 1) != tc.wantRequest || probes > 1 {
			t.Fatalf("test model %s probe %v, got %d requests, %v", tc.model, tc.probe, probes, err)
		}
	}
}

func TestGatewayTestStopsAfterEditAtRestart(t *testing.T) {
	d := t.TempDir()
	config, state := filepath.Join(d, "config.toml"), filepath.Join(d, "undo.json")
	v := &memoryVault{p: pairing{Key: "synthetic-sensitive", Source: "key"}}
	r := mockRelay(t, func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path != "/v1/models" {
			t.Error("unexpected probe after edit")
		}
		fmt.Fprint(w, `{"data":[{"id":"available"}]}`)
	})
	opts := setupOptions{
		probe: true, interactive: true,
		openBrowser: func(string) error { return nil },
		askRestart: func(string) (bool, error) {
			if err := os.WriteFile(config, []byte("# user edit\n"), 0600); err != nil {
				t.Fatal(err)
			}
			return false, nil
		},
	}
	err := setupGateway(context.Background(), "connect", config, state, opts, bufio.NewReader(strings.NewReader("y\n")), r, v)
	if err == nil || !strings.Contains(err.Error(), "未发送测试请求") {
		t.Fatal(err)
	}
	if err := undoConfig(config, state); err != nil {
		t.Fatal(err)
	}
	if got := backedUp(t, state, "config.toml"); string(got) != "# user edit\n" {
		t.Fatal("undo lost a user edit")
	}
}

// backedUp returns the newest backup of name written next to the undo record.
func backedUp(t *testing.T, state, name string) []byte {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join(filepath.Dir(state), "backups", "*"))
	if err != nil || len(dirs) == 0 {
		t.Fatal("no backup", err)
	}
	slices.Sort(dirs)
	b, err := os.ReadFile(filepath.Join(dirs[len(dirs)-1], name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Deleting the whole config folder, or editing the file by hand, must not
// block setup. The helper backs up what is there and connects again.
func TestReconnectAfterOutsideChange(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(config string) error
		want   string
	}{
		{"deleted", func(config string) error { return os.RemoveAll(filepath.Dir(config)) }, ""},
		{"edited", func(config string) error { return os.WriteFile(config, []byte("model='mine'\n# note\n"), 0600) }, "# note"},
		{"old provider kept", func(config string) error {
			return os.WriteFile(config, []byte("model_provider='aibj-connect'\n[model_providers.aibj-connect]\nname='old'\nenv_key='X'\n[tools]\nflag=true\n"), 0600)
		}, "flag=true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			config, state := filepath.Join(d, "codex", "config.toml"), filepath.Join(d, "data", "undo.json")
			for _, p := range []string{config, state} {
				if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
					t.Fatal(err)
				}
			}
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			// The user had a config before the first connect.
			if err := os.WriteFile(config, []byte("model='gpt'\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := applyConfig(config, state, "available", exe); err != nil {
				t.Fatal(err)
			}
			oldRecord, err := os.ReadFile(state)
			if err != nil {
				t.Fatal(err)
			}
			if err := tc.change(config); err != nil {
				t.Fatal(err)
			}
			before, existed, _ := readOptional(config)
			v := &memoryVault{p: pairing{Key: "synthetic-sensitive", Source: "key"}}
			s, err := readSnapshot(config, state)
			if err != nil {
				t.Fatal(err)
			}
			if a, err := s.assess(config, v); err != nil || a.status != repair || !a.canConnect(true) {
				t.Fatalf("not repairable: %+v %v", a, err)
			}
			r := mockRelay(t, func(w http.ResponseWriter, q *http.Request) { fmt.Fprint(w, `{"data":[{"id":"available"}]}`) })
			err = setupGateway(context.Background(), "connect", config, state, setupOptions{yes: true, reconfigure: true}, nil, r, v)
			if err != nil {
				t.Fatal(err)
			}
			if err := verifyAppliedConfig(config, state, "available", exe); err != nil {
				t.Fatal(err)
			}
			if got := backedUp(t, state, "undo.json"); !bytes.Equal(got, oldRecord) {
				t.Fatal("old undo record not backed up")
			}
			if existed {
				if got := backedUp(t, state, "config.toml"); !bytes.Equal(got, before) {
					t.Fatal("current config not backed up")
				}
			}
			now, _ := os.ReadFile(config)
			if tc.want != "" && !bytes.Contains(now, []byte(tc.want)) {
				t.Fatal("unrelated settings lost")
			}
			// Undo returns to the state found before this reconnect.
			if err := undoConfig(config, state); err != nil {
				t.Fatal(err)
			}
			after, exists, _ := readOptional(config)
			if exists != existed || !bytes.Equal(after, before) {
				t.Fatal("undo did not restore the pre-reconnect config")
			}
		})
	}
}
