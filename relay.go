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
	"regexp"
	"strings"
	"time"

	"github.com/zalando/go-keyring"
)

const (
	relayHost    = "z.aibj.me"
	relayOrigin  = "https://" + relayHost
	relayBaseURL = relayOrigin + "/v1"
)

var validCode = regexp.MustCompile("^[A-Z2-7]{4}(-[A-Z2-7]{4}){2}$")
var validModel = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,127}$")

type httpStatus int

func (s httpStatus) Error() string {
	hint := map[httpStatus]string{401: "凭据无效", 402: "余额不足", 403: "无权限或额度", 404: "入口未启用或路由不存在", 409: "授权状态冲突", 410: "配对已过期", 429: "请求受限"}
	return fmt.Sprintf("HTTP %d %s", int(s), hint[s])
}

type relay struct {
	origin string
	client *http.Client
}

func (r relay) request(ctx context.Context, path, key string, body any) (*http.Response, error) {
	method := http.MethodGet
	var payload io.Reader
	if body != nil {
		b, e := json.Marshal(body)
		if e != nil {
			return nil, e
		}
		payload = bytes.NewReader(b)
		method = http.MethodPost
	}
	req, e := http.NewRequestWithContext(ctx, method, r.origin+path, payload)
	if e != nil {
		return nil, e
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if path == "/v1/responses" {
		req.Header.Set("Accept", "text/event-stream")
	}
	resp, e := r.client.Do(req)
	if e != nil {
		return nil, errors.New("网络请求未完成，请检查网络或代理后重试")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, httpStatus(resp.StatusCode)
	}
	return resp, nil
}
func (r relay) device(ctx context.Context, action string, input, dest any) error {
	resp, e := r.request(ctx, "/api/v1/auth/codex-device/"+action, "", input)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	var env struct {
		Code *int
		Data json.RawMessage
	}
	if e = json.NewDecoder(io.LimitReader(resp.Body, 32768)).Decode(&env); e != nil || env.Code == nil || *env.Code != 0 || len(env.Data) == 0 {
		return errors.New("配对服务返回格式错误")
	}
	if e = json.Unmarshal(env.Data, dest); e != nil {
		return errors.New("配对数据无效")
	}
	return nil
}

type pairing struct {
	Group    int    `json:",omitempty"`
	Source   string `json:",omitempty"`
	Email    string `json:",omitempty"` // Masked account email, for display only.
	Device   string
	User     string
	Deadline time.Time
	Interval int
	Key      string
}
type vault interface {
	load() (pairing, error)
	save(pairing) error
	clear() error
}
type osVault struct{ account string }

func (v osVault) load() (pairing, error) {
	var p pairing
	s, e := keyring.Get("cc.aibj.codex-connect", v.account)
	if errors.Is(e, keyring.ErrNotFound) {
		return p, nil
	}
	if e != nil {
		return p, errors.New("无法读取系统凭据库")
	}
	if e = json.Unmarshal([]byte(s), &p); e != nil {
		return p, errors.New("系统中保存的关联状态无效")
	}
	return p, nil
}
func (v osVault) save(p pairing) error {
	s, e := json.Marshal(p)
	if e != nil {
		return e
	}
	if e = keyring.Set("cc.aibj.codex-connect", v.account, string(s)); e != nil {
		return errors.New("无法写入系统凭据库，请解锁后重试")
	}
	return nil
}
func (v osVault) clear() error {
	e := keyring.Delete("cc.aibj.codex-connect", v.account)
	if errors.Is(e, keyring.ErrNotFound) {
		return nil
	}
	return e
}

func (r relay) pair(ctx context.Context, v vault, group int, show func(string, int), wait func(context.Context, time.Duration) error) (string, error) {
	p, e := v.load()
	if e != nil {
		return "", e
	}
	if p.Key != "" && p.Device == "" {
		return p.Key, nil
	}
	if p.Device == "" {
		if _, ok := pairingGroup(group); !ok {
			return "", errors.New("请选择有效的设备分组")
		}
		var s struct {
			Device   string `json:"device_code"`
			User     string `json:"user_code"`
			Expires  int    `json:"expires_in"`
			Interval int    `json:"interval"`
		}
		if e = r.device(ctx, "start?groups=1", map[string]int{"group_id": group}, &s); e != nil {
			return "", e
		}
		if len(s.Device) < 16 || len(s.Device) > 512 || !validCode.MatchString(s.User) || s.Interval < 1 || s.Interval > 300 || s.Expires < 1 || s.Expires > 86400 {
			return "", errors.New("无效的配对参数")
		}
		p = pairing{Group: group, Device: s.Device, User: s.User, Interval: s.Interval, Deadline: time.Now().Add(time.Duration(s.Expires) * time.Second)}
		if e = v.save(p); e != nil {
			return "", e
		}
	}
	if p.Group != group {
		return "", errors.New("当前分组与已保存的设备配对不一致")
	}
	req := map[string]string{"device_code": p.Device}
	if p.Key == "" {
		show(p.User, p.Group)
		for p.Key == "" {
			if !time.Now().Before(p.Deadline) {
				return "", expired(v)
			}
			if e = wait(ctx, time.Duration(p.Interval)*time.Second); e != nil {
				return "", e
			}
			var result struct {
				Status string
				Key    string `json:"api_key"`
				Group  int    `json:"group_id"`
				Email  string `json:"email_masked"`
			}
			e = r.device(ctx, "token", req, &result)
			if errors.Is(e, httpStatus(410)) {
				return "", expired(v)
			}
			if e != nil {
				return "", e
			}
			switch result.Status {
			case "pending":
				continue
			case "approved":
				expected := p.Group
				if expected == 0 {
					expected = 9
				}
				if result.Group != expected || len(result.Key) < 8 || len(result.Key) > 512 || strings.ContainsAny(result.Key, " \t\r\n") {
					return "", errors.New("服务端返回的分组或凭据无效")
				}
				p.Key = result.Key
				p.Email = maskedEmail(result.Email)
				if e = v.save(p); e != nil {
					return "", e
				}
			default:
				return "", errors.New("未知的配对状态")
			}
		}
	}
	var a struct{ Status string }
	e = r.device(ctx, "ack", req, &a)
	if errors.Is(e, httpStatus(410)) {
		// A previous activation response may have been lost beyond the ack replay window.
		_, probeErr := r.models(ctx, p.Key)
		if errors.Is(probeErr, httpStatus(401)) {
			return "", expired(v)
		}
		if probeErr != nil {
			return "", fmt.Errorf("无法确认此前激活结果，请重试或在账户检查该密钥: %w", probeErr)
		}
	} else if e != nil {
		return "", e
	} else if a.Status != "active" {
		return "", errors.New("服务端未确认激活")
	}
	p = pairing{Group: p.Group, Key: p.Key, Source: "device", Email: p.Email}
	if e = v.save(p); e != nil {
		return "", e
	}
	return p.Key, nil
}
func expired(v vault) error {
	if e := v.clear(); e != nil {
		return e
	}
	return errors.New("配对已失效；请重新运行安装入口进行授权")
}
func (r relay) models(ctx context.Context, key string) ([]string, error) {
	resp, e := r.request(ctx, "/v1/models", key, nil)
	if e != nil {
		return nil, e
	}
	defer resp.Body.Close()
	var result struct{ Data []struct{ ID string } }
	if e = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); e != nil {
		return nil, errors.New("模型清单格式无效")
	}
	var ids []string
	for _, m := range result.Data {
		if validModel.MatchString(m.ID) {
			ids = append(ids, m.ID)
		}
	}
	if len(ids) == 0 {
		return nil, errors.New("当前分组没有可用模型")
	}
	return ids, nil
}
func (r relay) probe(ctx context.Context, key, model string) error {
	resp, e := r.request(ctx, "/v1/responses", key, map[string]any{"model": model, "input": "Reply with OK.", "stream": true, "store": false})
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	if strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])) != "text/event-stream" {
		return errors.New("模型接口未返回 SSE 流")
	}
	reader := bufio.NewScanner(io.LimitReader(resp.Body, 4<<20))
	reader.Buffer(make([]byte, 4096), 1<<20)
	var data []string
	for reader.Scan() {
		line := reader.Text()
		if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
			continue
		}
		if line != "" || len(data) == 0 {
			continue
		}
		var ev struct {
			Type     string
			Response struct{ ID, Status string }
		}
		err := json.Unmarshal([]byte(strings.Join(data, "\n")), &ev)
		data = nil
		if err != nil {
			continue
		}
		switch ev.Type {
		case "response.completed":
			if ev.Response.Status == "completed" && ev.Response.ID != "" {
				return nil
			}
		case "response.failed", "response.incomplete", "error":
			return errors.New("模型返回失败或未完成事件")
		}
	}
	return errors.New("未收到有效的 response.completed 结束事件")
}
