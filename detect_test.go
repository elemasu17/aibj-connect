package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSelectedRelay(t *testing.T) {
	const custom = "[model_providers.external]\nbase_url='https://z.aibj.me/v1/'\n"
	for _, tc := range []struct{ name, config, message string }{
		{"existing custom", "model_provider='external'\n" + custom, "已经接入"},
		{"built-in", "openai_base_url='https://Z.AIBJ.ME:443/v1'\n", "已经接入 AIBJ（https://z.aibj.me/v1）"},
		{"inactive", custom, ""},
		{"another provider", "model_provider='other'\nopenai_base_url='https://z.aibj.me/v1'\n" + custom, ""},
		{"unselected profile", custom + "[profiles.dev]\nmodel_provider='external'\n", ""},
		{"legacy selected", "profile='dev'\n" + custom + "[profiles.dev]\nmodel_provider='external'\n", "旧版默认 profile"},
		{"legacy overrides root", "profile='dev'\nmodel_provider='external'\n" + custom + "[profiles.dev]\nmodel_provider='openai'\n", "旧版默认 profile"},
		{"legacy inherited", "profile='dev'\nmodel_provider='external'\n" + custom + "[profiles.dev]\nmodel='changed'\n", "已经接入"},
		{"unrelated path", "openai_base_url='https://z.aibj.me/v2'", ""},
		{"different host", "openai_base_url='https://z.aibj.me.example.org/v1'", ""},
		{"userinfo", "openai_base_url='https://me@z.aibj.me/v1'", ""},
		{"wrong port", "openai_base_url='https://z.aibj.me:9443/v1'", ""},
		{"query string", "openai_base_url='https://z.aibj.me/v1?route=other'", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg, e := configuredMessage([]byte(tc.config))
			if e != nil || (tc.message == "") != (msg == "") || !strings.Contains(msg, tc.message) {
				t.Fatalf("message %q, err %v", msg, e)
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
		if (args[0] == "connect" || args[0] == "connect-wrapper" || expected == "configured") && !strings.Contains(stderr.String(), accountURL) {
			t.Fatalf("missing account link: %q", stderr.String())
		}
		if bytes.Contains(b, []byte(completionURL)) {
			t.Fatal("preflight should not offer setup completion")
		}
	}
	for i := 0; i < 2; i++ {
		invoke(0, "尚未测试连接", "connect", "-yes")
	}
	invoke(0, "configured", "detect")
	invoke(10, "已经接入", "connect-wrapper")
	invoke(0, "ready", "detect", "-reconfigure")
	invoke(0, "用量记录核对请求时间及模型", "test")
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
}
