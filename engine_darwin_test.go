package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Optional smoke test against an installed native client. All credentials and files are synthetic.
func TestBundledEngine(t *testing.T) {
	engine := os.Getenv("AIBJ_TEST_CODEX_BINARY")
	if engine == "" {
		t.Skip("set AIBJ_TEST_CODEX_BINARY to the native CLI executable")
	}
	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	codexDir := filepath.Join(dir, "codex")
	for _, p := range []string{work, codexDir} {
		if e := os.Mkdir(p, 0700); e != nil {
			t.Fatal(e)
		}
	}
	var seen atomic.Bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer synthetic-engine-only" {
			t.Error("unexpected auth or method")
			w.WriteHeader(401)
			return
		}
		seen.Store(true)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []string{
			`{"type":"response.created","response":{"id":"resp_synthetic","status":"in_progress"}}`,
			`{"type":"response.output_item.added","item":{"type":"message","id":"msg_synthetic","role":"assistant","content":[]}}`,
			`{"type":"response.output_text.delta","item_id":"msg_synthetic","output_index":0,"content_index":0,"delta":"gateway-ok"}`,
			`{"type":"response.output_item.done","item":{"type":"message","id":"msg_synthetic","role":"assistant","content":[{"type":"output_text","text":"gateway-ok"}]}}`,
			`{"type":"response.completed","response":{"id":"resp_synthetic","status":"completed","output":[]}}`,
		} {
			fmt.Fprintf(w, "data: %s\n\n", event)
		}
	}))
	defer s.Close()
	helper := filepath.Join(dir, "mock-helper")
	if e := os.WriteFile(helper, []byte("#!/bin/sh\n[ \"$1\" = credential ] && [ \"$2\" = mock ] && printf '%s\\n' synthetic-engine-only\n"), 0700); e != nil {
		t.Fatal(e)
	}
	// A retained built-in endpoint must stay inactive after switching providers.
	before := "cli_auth_credentials_store='file'\nopenai_base_url='" + s.URL + "/inactive'\n"
	cfg, e := newConfig([]byte(before), "gpt-6-sol", helper, "mock")
	if e != nil {
		t.Fatal(e)
	}
	cfg = []byte(strings.Replace(string(cfg), relayBaseURL, s.URL+"/v1", 1))
	if e = os.WriteFile(filepath.Join(codexDir, "config.toml"), cfg, 0600); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	profile := `(version 1)(allow default)(deny network-outbound)(allow network-outbound (remote ip "localhost:*"))`
	result := filepath.Join(dir, "last-message.txt")
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", "-p", profile, engine, "exec", "--ephemeral", "--skip-git-repo-check", "--sandbox", "read-only", "--strict-config", "--color", "never", "--output-last-message", result, "Reply with a short confirmation.")
	cmd.Dir = work
	cmd.Env = []string{"HOME=" + dir, "CODEX_HOME=" + codexDir, "PATH=/usr/bin:/bin", "TMPDIR=" + dir, "LANG=en_US.UTF-8"}
	b, e := cmd.CombinedOutput()
	last, readErr := os.ReadFile(result)
	if e != nil || !seen.Load() || readErr != nil || strings.TrimSpace(string(last)) != "gateway-ok" {
		t.Fatalf("engine=%v request=%v output=%s", e, seen.Load(), b)
	}
}
