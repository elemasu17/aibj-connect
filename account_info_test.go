package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestMaskedEmail(t *testing.T) {
	for in, want := range map[string]string{
		"ab***@qq.com": "ab***@qq.com", "a***@163.com": "a***@163.com",
		"alice@qq.com": "", "abc***@qq.com": "", "ab*@qq.com": "", "ab***": "", "ab***@qq.com<script>": "", "": "",
	} {
		if got := maskedEmail(in); got != want {
			t.Errorf("maskedEmail(%q) = %q", in, got)
		}
	}
}

func TestAccountInfoFromUsage(t *testing.T) {
	for name, c := range map[string]struct {
		body  string
		label string
		want  float64
		email string
	}{
		"wallet":       {`{"mode":"unrestricted","planName":"钱包余额","remaining":12.345,"balance":12.345,"email_masked":"ab***@qq.com"}`, "钱包余额", 12.35, "ab***@qq.com"},
		"key quota":    {`{"mode":"quota_limited","remaining":3.5}`, "密钥剩余额度", 3.5, ""},
		"unmasked":     {`{"mode":"unrestricted","balance":1,"email_masked":"alice@qq.com"}`, "钱包余额", 1, ""},
		"subscription": {`{"mode":"unrestricted","planName":"月卡","remaining":7}`, "月卡 剩余", 7, ""},
	} {
		r := mockRelay(t, func(w http.ResponseWriter, q *http.Request) {
			if q.URL.Path != "/v1/usage" || q.Header.Get("Authorization") != "Bearer synthetic" {
				t.Errorf("unexpected request %s", q.URL.Path)
			}
			w.Write([]byte(c.body))
		})
		got, err := r.account(context.Background(), "synthetic")
		if err != nil || !got.Connected || !got.HasAmount || got.Balance != c.want || got.Label != c.label || got.Email != c.email {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
	r := mockRelay(t, func(w http.ResponseWriter, q *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	if _, err := r.account(context.Background(), "revoked"); err == nil {
		t.Fatal("revoked key reported as connected")
	}
	b, _ := json.Marshal(accountInfo{Connected: true, Email: "ab***@qq.com"})
	if strings.Contains(string(b), "synthetic") {
		t.Fatal("key leaked")
	}
}

func TestSavedAccountPrompt(t *testing.T) {
	usage := func(t *testing.T, seen *[]string) relay {
		return mockRelay(t, func(w http.ResponseWriter, q *http.Request) {
			*seen = append(*seen, q.URL.Path)
			switch q.URL.Path {
			case "/v1/usage":
				w.Write([]byte(`{"mode":"unrestricted","balance":2,"email_masked":"ab***@qq.com"}`))
			case "/v1/models":
				json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "m"}}})
			default:
				t.Errorf("unexpected request %s", q.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		})
	}
	group := func() (int, error) { return 12, nil }
	opts := setupOptions{interactive: true, askSavedAccount: true}

	var seen []string
	v := &memoryVault{p: pairing{Key: "synthetic", Source: "device", Group: 12}}
	key, _, err := obtainKey(context.Background(), "Codex", opts, bufio.NewReader(strings.NewReader("\n")), usage(t, &seen), v, v.p, group)
	if err != nil || key != "synthetic" || v.p.Email != "ab***@qq.com" {
		t.Fatal("keep:", key, err, v.p)
	}

	// Choosing another account forgets the local key, then shows the login menu; Q stops there.
	seen = nil
	v = &memoryVault{p: pairing{Key: "synthetic", Source: "device", Group: 12, Email: "ab***@qq.com"}}
	if _, _, err := obtainKey(context.Background(), "Codex", opts, bufio.NewReader(strings.NewReader("2\nq\n")), usage(t, &seen), v, v.p, group); err == nil {
		t.Fatal("expected the login menu to be canceled")
	}
	if v.p.Key != "" || len(seen) != 0 {
		t.Fatal("switch:", v.p, seen)
	}

	// Scripted runs keep the saved key without asking.
	seen = nil
	v = &memoryVault{p: pairing{Key: "synthetic", Source: "device", Group: 12}}
	if key, _, err := obtainKey(context.Background(), "Codex", setupOptions{yes: true}, bufio.NewReader(strings.NewReader("")), usage(t, &seen), v, v.p, group); err != nil || key != "synthetic" {
		t.Fatal("scripted:", key, err)
	}
}
