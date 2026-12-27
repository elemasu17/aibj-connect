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

const defaultRedeemURL = "https://z.aibj.me/redeem"

var (
	accountLabel uintptr
	account      = accountView{BuyURL: defaultRedeemURL, RedeemURL: defaultRedeemURL}
	accountQueue = make(chan accountView, 1)
)

func (a accountView) text() string {
	if !a.Connected {
		return "账户   未接入，点「安装并配置」登录或注册"
	}
	who := a.Email
	if who == "" {
		who = "已接入"
	}
	if !a.HasAmount {
		return "账户   " + who
	}
	return fmt.Sprintf("账户   %s    %s $%.2f", who, a.Label, a.Balance)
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
		if err != nil || json.Unmarshal(bytes.TrimSpace(out), &a) != nil {
			return // Offline: keep the default row and links.
		}
		a.BuyURL = safeURL(a.BuyURL, defaultRedeemURL)
		a.RedeemURL = safeURL(a.RedeemURL, defaultRedeemURL)
		accountQueue <- a
		user32.NewProc("PostMessageW").Call(hwnd, wmAccount, 0, 0)
	}()
}

func showAccount(a accountView) {
	account = a
	setText(accountLabel, a.text())
}

func openAccountLink(url, done string) {
	result := done
	if err := openBrowser(url); err != nil {
		result = "请在浏览器中打开 " + url
	}
	setText(status, result)
}
