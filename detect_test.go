package main

import (
	"bytes"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

func applyConfig(config, state, model, helper string) error {
	s, err := readSnapshot(config, state)
	if err != nil {
		return err
	}
	return s.apply(config, state, model, helper)
}

func TestSelectedRelay(t *testing.T) {
	const custom = "[model_providers.external]\nbase_url='https://z.aibj.me/v1/'\n"
	for _, tc := range []struct {
		name, config string
		want         routeStatus
	}{
		{"fresh", "", ready},
		{"existing custom", "model_provider='external'\n" + custom, manual},
		{"built-in", "openai_base_url='https://Z.AIBJ.ME:443/v1'\n", manual},
		{"inactive", custom, ready},
		{"another provider", "model_provider='other'\nopenai_base_url='https://z.aibj.me/v1'\n" + custom, ready},
		{"unselected profile", custom + "[profiles.dev]\nmodel_provider='external'\n", ready},
		{"legacy selected", "profile='dev'\n" + custom + "[profiles.dev]\nmodel_provider='external'\n", conflict},
		{"legacy overrides root", "profile='dev'\nmodel_provider='external'\n" + custom + "[profiles.dev]\nmodel_provider='openai'\n", conflict},
		{"legacy inherited", "profile='dev'\nmodel_provider='external'\n" + custom + "[profiles.dev]\nmodel='changed'\n", manual},
		{"same address different providers", "profile='dev'\nopenai_base_url='" + relayBaseURL + "'\n" + custom + "[profiles.dev]\nmodel_provider='external'\n", conflict},
		{"malformed override", "profile='dev'\nopenai_base_url=[]\n[profiles.dev]\nopenai_base_url=[]", conflict},
		{"missing profile", "profile='missing'", conflict},
		{"profile after switch", "profile='dev'\n[profiles.dev.model_providers.aibj-connect]\nenv_key='other'", conflict},
		{"orphan definition", "model_provider='aibj-connect'\n[model_providers.aibj-connect]\nbase_url='" + relayBaseURL + "'", conflict},
		{"inactive reserved name", "[model_providers.aibj-connect]\nbase_url='" + relayBaseURL + "'", conflict},
		{"missing definition", "model_provider='aibj-connect'", repair},
		{"unrelated path", "openai_base_url='https://z.aibj.me/v2'", ready},
		{"different host", "openai_base_url='https://z.aibj.me.example.org/v1'", ready},
		{"userinfo", "openai_base_url='https://me@z.aibj.me/v1'", ready},
		{"wrong port", "openai_base_url='https://z.aibj.me:9443/v1'", ready},
		{"query string", "openai_base_url='https://z.aibj.me/v1?route=other'", ready},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := configSnapshot{src: []byte(tc.config), exists: tc.config != ""}
			a, e := s.assess("config.toml", nil)
			if e != nil || a.status != tc.want || a.canConnect(true) != (tc.want != conflict) || a.canConnect(false) != (tc.want == ready) {
				t.Fatalf("got %+v, err %v", a, e)
			}
		})
	}
}

func TestManagedReconfigureKeepsOriginalUndo(t *testing.T) {
	dir := t.TempDir()
	config, state := filepath.Join(dir, "config.toml"), filepath.Join(dir, "undo.json")
	source := []byte("model='original'\n# keep this\n")
	if e := os.WriteFile(config, source, 0600); e != nil {
		t.Fatal(e)
	}
	for _, m := range []string{"first", "second"} {
		if e := applyConfig(config, state, m, "/synthetic-helper"); e != nil {
			t.Fatal(e)
		}
	}
	b, e := os.ReadFile(config)
	if e != nil {
		t.Fatal(e)
	}
	model, e := configModel(b)
	if e != nil || model != "second" {
		t.Fatal("model repair failed")
	}
	if e = undoConfig(config, state); e != nil {
		t.Fatal(e)
	}
	b, e = os.ReadFile(config)
	if e != nil || !bytes.Equal(b, source) {
		t.Fatal("repair lost original config")
	}
}

// Exercise the real executable entry points without using the user's HOME, vault, or network.
func TestPreflightBeforeSetup(t *testing.T) {
	if os.Getenv("AIBJ_TEST_DETECT_CHILD") == "1" {
		for i, arg := range os.Args {
			if arg == "--" {
				os.Args = append([]string{"aibj-connect"}, os.Args[i+1:]...)
				http.DefaultTransport = msixTransport(func(*http.Request) (*http.Response, error) {
					panic("unexpected network call during preflight")
				})
				keyring.MockInit()
				if err := (osVault{accountFor(filepath.Join(os.Getenv("CODEX_HOME"), "config.toml"))}).save(pairing{Key: "synthetic-sensitive", Source: "key"}); err != nil {
					os.Exit(2)
				}
				main()
				os.Exit(0)
			}
		}
		os.Exit(1)
	}
	base := t.TempDir()
	dir := filepath.Join(base, "test-config")
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	file := filepath.Join(dir, "config.toml")
	src := []byte("model_provider='third-party'\n[model_providers.third-party]\nbase_url='https://z.aibj.me/v1/'\nexperimental_bearer_token='synthetic-sensitive'\n")
	if e := os.WriteFile(file, src, 0600); e != nil {
		t.Fatal(e)
	}
	invoke := func(code int, expected string, args ...string) {
		t.Helper()
		cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestPreflightBeforeSetup$", "--"}, args...)...)
		cmd.Env = append(os.Environ(), "AIBJ_TEST_DETECT_CHILD=1", "CODEX_HOME="+dir, "XDG_CONFIG_HOME="+filepath.Join(base, "side-effects"), "HOME="+base, "APPDATA="+filepath.Join(base, "side-effects"))
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		stdout, e := cmd.Output()
		b := append(stdout, stderr.Bytes()...)
		if (e != nil) != (code != 0) || cmd.ProcessState.ExitCode() != code || !strings.Contains(string(b), expected) || bytes.Contains(b, []byte("synthetic-sensitive")) {
			t.Fatalf("%v: status %v output %q", args, e, b)
		}
		if args[0] == "detect" && strings.TrimSpace(string(stdout)) != expected {
			t.Fatalf("unexpected detect stdout: %q", stdout)
		}
		if bytes.Contains(b, []byte("已经接入")) || bytes.Contains(b, []byte("请求已验证")) {
			t.Fatal("a local check overstated connectivity")
		}
		if bytes.Contains(b, []byte(completionURL)) {
			t.Fatal("preflight should not offer setup completion")
		}
	}
	for i := 0; i < 2; i++ {
		invoke(1, "仅地址指向", "connect", "-yes")
	}
	invoke(0, "manual", "detect")
	invoke(1, "-Reconfigure", "connect-wrapper")
	invoke(0, "ready", "detect", "-reconfigure")
	invoke(1, "用量记录核对请求时间", "test", "-probe")
	if b, e := os.ReadFile(file); e != nil || !bytes.Equal(b, src) {
		t.Fatal("existing configuration changed")
	}
	if entries, e := os.ReadDir(base); e != nil || len(entries) != 1 {
		t.Fatalf("side effects in temporary user home: %v %v", entries, e)
	}
	if e := os.Remove(file); e != nil {
		t.Fatal(e)
	}
	invoke(0, "ready", "detect")
	invoke(1, "未发送测试请求", "test", "-yes")
	if e := os.WriteFile(file, []byte("openai_base_url='"+relayBaseURL+"'"), 0600); e != nil {
		t.Fatal(e)
	}
	invoke(0, "manual", "detect")
	invoke(1, "未发送测试请求", "test", "-yes")
	t.Setenv("HOME", base)
	t.Setenv("APPDATA", filepath.Join(base, "side-effects"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "side-effects"))
	t.Setenv("CODEX_HOME", dir)
	_, work, err := location()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(work, "undo.json")
	if err := applyConfig(file, state, "available", filepath.Join(base, "missing")); err != nil {
		t.Fatal(err)
	}
	invoke(0, "repair", "detect")
	invoke(1, "-reconfigure", "connect", "-yes")
	invoke(1, "未发送测试请求", "test", "-probe")
	if err := applyConfig(file, state, "available", exe); err != nil {
		t.Fatal(err)
	}
	invoke(0, "configured", "detect")
	invoke(0, "助手配置完整", "connect", "-yes")
	invoke(10, "尚未验证模型请求", "connect-wrapper")
	invoke(0, "ready", "detect", "-reconfigure")
	current, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, append(current, []byte("# user edit\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	invoke(0, "conflict", "detect", "-reconfigure")
	invoke(1, "助手之外修改", "connect", "-yes", "-reconfigure")
	invoke(1, "未发送测试请求", "test", "-probe")
}
