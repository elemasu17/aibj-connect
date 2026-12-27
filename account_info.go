package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
)

// accountInfo is what the launchers show at the top of the window.
type accountInfo struct {
	Connected bool    `json:"connected"`
	Email     string  `json:"email,omitempty"`
	Balance   float64 `json:"balance"`
	HasAmount bool    `json:"has_amount"`
	Label     string  `json:"label,omitempty"` // 钱包余额, or the key's quota.
	BuyURL    string  `json:"buy_url"`
	RedeemURL string  `json:"redeem_url"`
}

// account reads the balance behind an API key from /v1/usage. The relay
// answers with the wallet balance, a key quota or a subscription remainder.
func (r relay) account(ctx context.Context, key string) (accountInfo, error) {
	var info accountInfo
	resp, err := r.request(ctx, "/v1/usage", key, nil)
	if err != nil {
		return info, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return info, httpStatus(resp.StatusCode)
	}
	var u struct {
		Mode      string   `json:"mode"`
		PlanName  string   `json:"planName"`
		Remaining *float64 `json:"remaining"`
		Balance   *float64 `json:"balance"`
		Email     string   `json:"email_masked"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&u) != nil {
		return info, errors.New("账户信息格式无效")
	}
	info.Connected = true
	info.Email = maskedEmail(u.Email)
	amount := u.Remaining
	if u.Balance != nil {
		amount = u.Balance
	}
	if amount != nil && !math.IsNaN(*amount) && !math.IsInf(*amount, 0) {
		info.Balance, info.HasAmount = math.Round(*amount*100)/100, true
	}
	switch {
	case u.Balance != nil:
		info.Label = "钱包余额"
	case u.Mode == "quota_limited":
		info.Label = "密钥剩余额度"
	case u.PlanName != "":
		info.Label = cleanNotes(u.PlanName) + " 剩余"
	}
	return info, nil
}

// purchaseURL is the relay's public "buy redeem codes" link, if it is HTTPS.
func (r relay) purchaseURL(ctx context.Context) string {
	resp, err := r.request(ctx, "/api/v1/settings/public", "", nil)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var env struct {
		Data struct {
			URL string `json:"redeem_purchase_url"`
		}
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&env) != nil {
		return ""
	}
	u := strings.TrimSpace(env.Data.URL)
	if !strings.HasPrefix(u, "https://") || len(u) > 512 || strings.ContainsAny(u, " \t\r\n\"'<>") {
		return ""
	}
	return u
}

// savedPairings lists the authorizations this user has saved, Codex first.
func savedPairings() []pairing {
	var out []pairing
	add := func(v vault) {
		if p, err := v.load(); err == nil && p.Key != "" && p.Device == "" {
			out = append(out, p)
		}
	}
	if _, work, err := location(); err == nil {
		add(osVault{account: baseName(work)})
	}
	if paths, err := claudeLocation(); err == nil {
		add(claudeVault(paths.account))
	}
	if library, err := claudeDesktopLibrary(); err == nil {
		add(claudeVault(digest([]byte(library))[:24]))
	}
	return out
}

func baseName(path string) string {
	i := strings.LastIndexAny(path, `/\`)
	return path[i+1:]
}

// runAccountInfo prints one JSON object for the launcher. It never prints a key.
func runAccountInfo(out io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	r := relay{relayOrigin, &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	info := accountInfo{RedeemURL: accountURL}
	if u := r.purchaseURL(ctx); u != "" {
		info.BuyURL = u
	} else {
		info.BuyURL = accountURL
	}
	for _, p := range savedPairings() {
		got, err := r.account(ctx, p.Key)
		if err != nil {
			continue
		}
		if got.Email == "" {
			got.Email = p.Email
		}
		got.BuyURL, got.RedeemURL = info.BuyURL, info.RedeemURL
		info = got
		break
	}
	return json.NewEncoder(out).Encode(info)
}

// accountLine is the single status line shown in the terminal flows.
func (a accountInfo) line() string {
	if !a.Connected {
		return "未接入"
	}
	s := "已接入"
	if a.Email != "" {
		s = a.Email
	}
	if a.HasAmount {
		s += fmt.Sprintf("   %s $%.2f", a.Label, a.Balance)
	}
	return s
}
