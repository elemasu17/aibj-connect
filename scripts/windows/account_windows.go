//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// The account row shows who is connected and what is left, read by the
// verified helper with the saved key. The launcher never sees the key.
const (
	wmAccount      = 0x8003
	buyButtonID    = 8
	redeemButtonID = 9
	usageButtonID  = 10
)

type accountView struct {
	Connected bool    `json:"connected"`
	Email     string  `json:"email"`
	Balance   float64 `json:"balance"`
	HasAmount bool    `json:"has_amount"`
	Label     string  `json:"label"`
	BuyURL    string  `json:"buy_url"`
	RedeemURL string  `json:"redeem_url"`
}

const (
	defaultRedeemURL = "https://z.aibj.me/redeem"
	usageURL         = "https://z.aibj.me/usage"
)

type accountResult struct {
	view accountView
	ok   bool
}

var (
	balanceCaption, balanceValue, accountNote uintptr
	refreshing                                bool // the user asked; only touched on the UI thread
	account                                   = accountView{BuyURL: defaultRedeemURL, RedeemURL: defaultRedeemURL}
	accountQueue                              = make(chan accountResult, 1)
)

// fields returns the caption, the large amount and the note on the right.
func (a accountView) fields() (caption, value, note string) {
	if !a.Connected {
		return "账户", "未接入", "点「安装并配置」登录或注册"
	}
	if !a.HasAmount {
		return "账户", "已接入", a.Email
	}
	caption, note = a.Label, a.Email
	if caption == "" {
		caption = "余额"
	}
	if note == "" {
		note = "已接入"
	}
	return caption, fmt.Sprintf("$%.2f", a.Balance), note
}

func safeURL(u, fallback string) string {
	if strings.HasPrefix(u, "https://") && len(u) <= 512 && !strings.ContainsAny(u, " \t\r\n\"'<>") {
		return u
	}
	return fallback
}

func refreshAccount(hwnd uintptr) {
	go func() {
		var out []byte
		err := run("account-info", func(path, action string) error {
			var e error
			out, e = hiddenHelper(path, action).Output()
			return e
		})
		var a accountView
		ok := err == nil && json.Unmarshal(bytes.TrimSpace(out), &a) == nil
		a.BuyURL = safeURL(a.BuyURL, defaultRedeemURL)
		a.RedeemURL = safeURL(a.RedeemURL, defaultRedeemURL)
		accountQueue <- accountResult{view: a, ok: ok}
		user32.NewProc("PostMessageW").Call(hwnd, wmAccount, 0, 0)
	}()
}

func showAccount(r accountResult) {
	asked := refreshing
	refreshing = false
	if !r.ok { // Offline: keep the current row and links.
		if asked {
			setText(accountNote, "暂时无法读取，请稍后再点刷新")
		}
		return
	}
	account = r.view
	caption, value, note := r.view.fields()
	setText(balanceCaption, caption)
	setText(balanceValue, value)
	setText(accountNote, note)
	// The icons follow the amount, so a longer balance pushes them right.
	width := min(measure(fonts.balance, value)+s(4), s(168))
	move(balanceValue, s(36), s(112), width, s(42))
	x := s(36) + width + s(6)
	move(dialogItem(usageButtonID), x, s(121), s(26), s(26))
	move(dialogItem(accountButtonID), x+s(28), s(121), s(26), s(26))
}

func dialogItem(id uintptr) uintptr {
	parent, _, _ := user32.NewProc("GetParent").Call(balanceValue)
	h, _, _ := user32.NewProc("GetDlgItem").Call(parent, id)
	return h
}

func openAccountLink(url, done string) {
	result := done
	if err := openBrowser(url); err != nil {
		result = "请在浏览器中打开 " + url
	}
	setText(status, result)
}
