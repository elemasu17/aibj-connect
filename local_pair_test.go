package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fixtureToken(b byte) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat(string(b), 32)))
}

func TestLocalPairLifecycle(t *testing.T) {
	for _, method := range []string{"login", "register", "device"} {
		t.Run(method, func(t *testing.T) {
			started := make(chan map[string]any, 1)
			exchange := make(chan map[string]string, 1)
			const grantUser = "WXYZ-ABCD-2345"
			r := mockRelay(t, func(w http.ResponseWriter, q *http.Request) {
				if q.Method != "POST" || q.Header.Get("Authorization") != "" {
					t.Error("unexpected authentication request")
				}
				switch q.URL.Path {
				case "/api/v1/auth/codex-local/start":
					var m map[string]any
					if json.NewDecoder(q.Body).Decode(&m) != nil {
						t.Error("missing start data")
					}
					started <- m
					envelope(w, map[string]any{"user_code": "ABCD-EFGH-2345", "expires_in": 900})
				case "/api/v1/auth/codex-local/exchange":
					var m map[string]string
					if json.NewDecoder(q.Body).Decode(&m) != nil {
						t.Error("missing exchange data")
					}
					exchange <- m
					envelope(w, map[string]any{"user_code": grantUser, "device_code": fixtureToken('d'), "group_id": 11, "interval": 3, "expires_in": 900})
				case "/api/v1/auth/codex-device/token", "/api/v1/auth/codex-device/ack":
					var m map[string]string
					if json.NewDecoder(q.Body).Decode(&m) != nil || m["device_code"] != fixtureToken('d') {
						t.Error("wrong device credential")
					}
					if strings.HasSuffix(q.URL.Path, "/token") {
						envelope(w, map[string]any{"status": "approved", "api_key": "synthetic-secret", "group_id": 11})
					} else {
						envelope(w, map[string]any{"status": "active"})
					}
				default:
					t.Error("unexpected route", q.URL.Path)
					w.WriteHeader(500)
				}
			})
			visit := func(link string) {
				m := <-started
				redirect := m["redirect_uri"].(string)
				u, e := url.Parse(link)
				expectedIntent := method
				if method == "device" {
					expectedIntent = ""
				}
				if e != nil || u.Host != "z.aibj.cc" || u.Scheme != "https" || u.Path != "/codex/connect" || u.Query().Get("intent") != expectedIntent || u.Query().Get("local") != "1" || u.Query().Get("group") != "11" || u.Query().Get("groups") != "1" || u.Fragment != "ABCD-EFGH-2345" {
					t.Fatal("incorrect browser link")
				}
				cb, _ := url.Parse(redirect)
				if cb.Scheme != "http" || cb.Hostname() != "127.0.0.1" || cb.Port() == "" || cb.Path != callbackPath || cb.RawQuery != "" || cb.Fragment != "" || len(m) != 5 || m["code_challenge_method"] != "S256" || m["group_id"] != float64(11) {
					t.Fatal("incorrect local registration")
				}
				code, state := fixtureToken('c'), m["state"].(string)
				if !validURLToken(state) || strings.Contains(link, state) {
					t.Fatal("invalid state")
				}
				browser := &http.Client{Timeout: 2 * time.Second}
				response, err := browser.Get(redirect + "?" + url.Values{"state": {state}, "code": {code}}.Encode())
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(response.Body)
				response.Body.Close()
				if err != nil || response.StatusCode != 200 || response.Header.Get("Referrer-Policy") != "no-referrer" || !strings.Contains(string(body), "浏览器授权成功") || strings.Contains(string(body), "synthetic-secret") || strings.Contains(string(body), code) {
					t.Fatal("invalid callback confirmation")
				}
				replay, err := browser.Get(redirect + "?" + url.Values{"state": {state}, "code": {code}}.Encode())
				if err != nil {
					t.Fatal(err)
				}
				replay.Body.Close()
				if replay.StatusCode != 409 {
					t.Fatal("repeat callback accepted")
				}
				payload := <-exchange
				verifier := payload["code_verifier"]
				h := sha256.Sum256([]byte(verifier))
				if !validURLToken(verifier) || verifier == state || m["code_challenge"] != base64.RawURLEncoding.EncodeToString(h[:]) || len(payload) != 3 || payload["code"] != code || payload["redirect_uri"] != redirect {
					t.Fatal("invalid PKCE exchange")
				}
			}
			v := new(memoryVault)
			key, err := r.pairWithBrowser(context.Background(), v, method, 11, visit, func(string, int) { t.Fatal("unexpected legacy page") }, nil, noWait)
			if err != nil || key != "synthetic-secret" || v.p.Key != key || v.p.Group != 11 || v.p.Device != "" {
				t.Fatal("pairing incomplete", err)
			}
		})
	}
}

func TestLocalCallbackInput(t *testing.T) {
	host, code, state := "127.0.0.1:54321", fixtureToken('c'), fixtureToken('s')
	valid := "/codex/callback?code=" + code + "&state=" + state
	for _, test := range []struct {
		method, host, path, remote string
		ok                         bool
	}{
		{"GET", host, valid, "127.0.0.1:1000", true},
		{"POST", host, valid, "127.0.0.1:1000", false},
		{"GET", "localhost:54321", valid, "127.0.0.1:1000", false},
		{"GET", host, valid, "192.0.2.7:1000", false},
		{"GET", host, valid + "&state=" + state, "127.0.0.1:1000", false},
		{"GET", host, valid + "&code=" + code, "127.0.0.1:1000", false},
		{"GET", host, strings.Replace(valid, state, code, 1), "127.0.0.1:1000", false},
		{"GET", host, strings.Replace(valid, "/codex/", "/other/", 1), "127.0.0.1:1000", false},
		{"GET", host, strings.Replace(valid, "callback", "%63allback", 1), "127.0.0.1:1000", false},
		{"GET", host, strings.Replace(valid, code, "short", 1), "127.0.0.1:1000", false},
		{"GET", host, valid + "&extra=1", "127.0.0.1:1000", false},
	} {
		req := httptest.NewRequest(test.method, test.path, nil)
		req.Host = test.host
		req.RemoteAddr = test.remote
		if got := callbackCode(req, host, state); (got == code) != test.ok {
			t.Error("callback validation", test.method, test.host, test.remote)
		}
	}
}

func TestLocalCancelAndExpiryCloseListener(t *testing.T) {
	for _, early := range []bool{true, false} {
		r := mockRelay(t, func(w http.ResponseWriter, req *http.Request) {
			envelope(w, map[string]any{"user_code": "ABCD-EFGH-2345", "expires_in": 1})
		})
		ctx, cancel := context.WithCancel(context.Background())
		v := new(memoryVault)
		_, err := r.pairWithBrowser(ctx, v, "login", 9, func(string) {
			if early {
				cancel()
			}
		}, nil, func(error) bool {
			if early {
				t.Error("offered fallback after cancel")
			}
			return false
		}, noWait)
		cancel()
		if early && !errors.Is(err, context.Canceled) || !early && !errors.Is(err, errLocalUnavailable) || v.p.Device != "" {
			t.Fatal("invalid cancellation or expiry", err)
		}
	}
}

func TestLocalUnavailableRequiresFreshExplicitLegacyConsent(t *testing.T) {
	for _, allow := range []bool{false, true} {
		var starts, shown atomic.Int32
		r := mockRelay(t, func(w http.ResponseWriter, req *http.Request) {
			switch req.URL.Path {
			case "/api/v1/auth/codex-local/start":
				w.WriteHeader(http.StatusNotFound)
			case "/api/v1/auth/codex-device/start":
				starts.Add(1)
				envelope(w, map[string]any{"user_code": "WXYZ-ABCD-2345", "device_code": fixtureToken('d'), "interval": 1, "expires_in": 900})
			default:
				t.Error("unexpected route")
				w.WriteHeader(500)
			}
		})
		_, err := r.pairWithBrowser(context.Background(), new(memoryVault), "login", 12, func(string) { t.Fatal("unexpected link") }, func(user string, group int) {
			if user != "WXYZ-ABCD-2345" || group != 12 {
				t.Error("incorrect fallback grant")
			}
			shown.Add(1)
		}, func(error) bool { return allow }, func(context.Context, time.Duration) error { return context.Canceled })
		if !allow && (!errors.Is(err, errLocalUnavailable) || starts.Load() != 0 || shown.Load() != 0) || allow && (!errors.Is(err, context.Canceled) || starts.Load() != 1 || shown.Load() != 1) {
			t.Fatal("unexpected fallback", allow, err)
		}
	}
}

func TestLocalResumePendingGrants(t *testing.T) {
	for _, source := range []string{"", "device"} {
		v := &memoryVault{p: pairing{Source: source, Device: fixtureToken('d'), User: "ABCD-EFGH-2345", Deadline: time.Now().Add(time.Minute), Interval: 1}}
		seen := false
		_, err := (relay{}).pairWithBrowser(context.Background(), v, "device", 0, func(string) { t.Fatal("unexpected new registration") }, func(_ string, group int) {
			seen = true
			if group != 0 {
				t.Error("old compatibility group")
			}
		}, nil, func(context.Context, time.Duration) error { return context.Canceled })
		if !errors.Is(err, context.Canceled) || seen != (source == "") {
			t.Error("resumed incorrect flow")
		}
	}
}
