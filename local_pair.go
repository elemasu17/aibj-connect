package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"
)

const callbackPath = "/codex/callback"

var errLocalUnavailable = errors.New("此环境无法完成同机浏览器授权")

func (r relay) pairWithBrowser(ctx context.Context, v vault, method string, group int, openLocal func(string), showLegacy func(string, int), allowLegacy func(error) bool, wait func(context.Context, time.Duration) error) (string, error) {
	p, err := v.load()
	if err != nil {
		return "", err
	}
	if p.Key == "" && p.Device == "" {
		if _, ok := pairingGroup(group); !ok {
			return "", errors.New("请选择有效的设备分组")
		}
		p, err = r.localAuthorization(ctx, method, group, openLocal)
		if err != nil {
			if ctx.Err() == nil && errors.Is(err, errLocalUnavailable) && allowLegacy != nil && allowLegacy(err) {
				return r.pair(ctx, v, group, showLegacy, wait)
			}
			return "", err
		}
		if err = v.save(p); err != nil {
			return "", err
		}
	}
	// Old pending grants still require the device-code page. Local exchange already approved this grant.
	if p.Source == "device" && p.Device != "" {
		showLegacy = func(string, int) {}
	}
	return r.pair(ctx, v, group, showLegacy, wait)
}

func randomURLToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func validURLToken(value string) bool {
	if len(value) != 43 {
		return false
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(value)
	return err == nil && len(b) == 32
}

func (r relay) localPost(ctx context.Context, action string, body, out any) error {
	resp, err := r.request(ctx, "/api/v1/auth/codex-local/"+action, "", body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var env struct {
		Code *int
		Data json.RawMessage
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 32768)).Decode(&env) != nil || env.Code == nil || *env.Code != 0 || json.Unmarshal(env.Data, out) != nil {
		return errors.New("同机授权服务返回格式错误")
	}
	return nil
}

func (r relay) localAuthorization(ctx context.Context, method string, group int, openLocal func(string)) (pairing, error) {
	var empty pairing
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return empty, fmt.Errorf("%w：无法监听本机临时端口", errLocalUnavailable)
	}
	defer listener.Close()
	addr := listener.Addr().(*net.TCPAddr)
	if addr.Port < 1024 {
		return empty, fmt.Errorf("%w：本机临时端口超出范围", errLocalUnavailable)
	}
	redirect := "http://" + addr.String() + callbackPath
	state, err := randomURLToken()
	if err != nil {
		return empty, err
	}
	verifier, err := randomURLToken()
	if err != nil {
		return empty, err
	}
	digest := sha256.Sum256([]byte(verifier))
	var started struct {
		User    string `json:"user_code"`
		Expires int    `json:"expires_in"`
	}
	err = r.localPost(ctx, "start", map[string]any{
		"group_id": group, "redirect_uri": redirect, "state": state,
		"code_challenge_method": "S256", "code_challenge": base64.RawURLEncoding.EncodeToString(digest[:]),
	}, &started)
	if errors.Is(err, httpStatus(http.StatusNotFound)) {
		return empty, fmt.Errorf("%w：服务端未启用此入口", errLocalUnavailable)
	}
	if err != nil {
		return empty, err
	}
	if !validCode.MatchString(started.User) || started.Expires < 1 || started.Expires > 900 {
		return empty, errors.New("同机授权参数无效")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(started.Expires)*time.Second)
	defer cancel()
	type outcome struct {
		grant pairing
		err   error
	}
	done := make(chan outcome, 1)
	var claimed atomic.Bool
	handler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		code := callbackCode(req, addr.String(), state)
		if code == "" {
			http.Error(w, "回调地址或参数无效，请返回授权页面。", http.StatusBadRequest)
			return
		}
		if !claimed.CompareAndSwap(false, true) {
			http.Error(w, "此授权已提交，请返回安装助手。", http.StatusConflict)
			return
		}
		grant, err := r.exchangeLocal(ctx, code, verifier, redirect, group)
		if err != nil {
			http.Error(w, "授权未完成，请返回安装助手重新开始。", http.StatusBadGateway)
		} else {
			fmt.Fprintln(w, "浏览器授权成功。请返回安装助手，继续配置 Codex。")
		}
		done <- outcome{grant, err}
	})
	srv := &http.Server{Handler: handler, ReadTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 4096}
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(listener) }()
	defer func() {
		stop, finish := context.WithTimeout(context.Background(), time.Second)
		defer finish()
		if srv.Shutdown(stop) != nil {
			_ = srv.Close()
		}
	}()
	u, _ := url.Parse(pairingURL(method, started.User, group))
	query := u.Query()
	query.Set("local", "1")
	u.RawQuery = query.Encode()
	openLocal(u.String())
	select {
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return empty, fmt.Errorf("%w：授权已超时，请重新开始", errLocalUnavailable)
		}
		return empty, ctx.Err()
	case <-serveErr:
		return empty, fmt.Errorf("%w：本机回调监听已停止", errLocalUnavailable)
	case result := <-done:
		return result.grant, result.err
	}
}

func callbackCode(req *http.Request, host, state string) string {
	peer, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil || peer != "127.0.0.1" || req.Host != host || req.Method != http.MethodGet ||
		req.URL.IsAbs() || req.URL.EscapedPath() != callbackPath || len(req.URL.RawQuery) > 256 {
		return ""
	}
	q, err := url.ParseQuery(req.URL.RawQuery)
	if err != nil || len(q) != 2 || len(q["state"]) != 1 || len(q["code"]) != 1 ||
		subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 || !validURLToken(q.Get("code")) {
		return ""
	}
	return q.Get("code")
}

func (r relay) exchangeLocal(ctx context.Context, code, verifier, redirect string, group int) (pairing, error) {
	var out struct {
		Device   string `json:"device_code"`
		User     string `json:"user_code"`
		Group    int    `json:"group_id"`
		Interval int    `json:"interval"`
		Expires  int    `json:"expires_in"`
	}
	err := r.localPost(ctx, "exchange", map[string]string{"code": code, "code_verifier": verifier, "redirect_uri": redirect}, &out)
	if err != nil {
		return pairing{}, fmt.Errorf("授权兑换未确认，请重新开始：%w", err)
	}
	if !validURLToken(out.Device) || !validCode.MatchString(out.User) || out.Group != group || out.Interval < 1 || out.Interval > 300 || out.Expires < 1 || out.Expires > 900 {
		return pairing{}, errors.New("收到的设备授权与本次请求不符，请重新开始")
	}
	return pairing{Source: "device", Group: group, Device: out.Device, User: out.User, Interval: out.Interval, Deadline: time.Now().Add(time.Duration(out.Expires) * time.Second)}, nil
}
