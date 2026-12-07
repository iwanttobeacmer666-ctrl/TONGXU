package qqbot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func (p *Platform) authContext() (context.Context, context.CancelFunc) {
	ctx := p.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, 20*time.Second)
}

func (p *Platform) refreshGuardedToken() error {
	p.authMu.Lock()
	defer p.authMu.Unlock()
	ctx, cancel := p.authContext()
	defer cancel()
	body, _ := json.Marshal(map[string]string{"appId": p.appID, "clientSecret": p.appSecret})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, p.apiBase()+"/app/getAppAccessToken", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	client := *core.HTTPClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("QQ token transport failed")
	}
	defer resp.Body.Close()
	var result struct {
		Token   string      `json:"access_token"`
		Expires json.Number `json:"expires_in"`
		Code    int64       `json:"code"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&result) != nil || result.Code != 0 || result.Token == "" {
		return fmt.Errorf("QQ token response invalid (HTTP %d)", resp.StatusCode)
	}
	seconds, err := result.Expires.Int64()
	if err != nil || seconds <= 0 || seconds > 86400 {
		return fmt.Errorf("QQ token lifetime invalid")
	}
	p.tokenMu.Lock()
	defer p.tokenMu.Unlock()
	expires := time.Now().Add(time.Duration(seconds) * time.Second)
	if p.token == result.Token && !p.tokenExpiry.IsZero() && p.tokenExpiry.Before(expires) {
		expires = p.tokenExpiry
	}
	p.token, p.tokenExpiry = result.Token, expires
	return nil
}

func (p *Platform) guardedGateway(token string) (string, error) {
	ctx, cancel := p.authContext()
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, p.apiBase()+"/gateway", nil)
	req.Header.Set("Authorization", "QQBot "+token)
	client := *core.HTTPClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("QQ gateway request failed")
	}
	defer resp.Body.Close()
	var result struct {
		URL  string `json:"url"`
		Code int64  `json:"code"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&result) != nil || result.Code != 0 {
		return "", fmt.Errorf("QQ gateway response invalid")
	}
	u, err := url.Parse(result.URL)
	if err != nil || u.Scheme != "wss" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Port() != "" && u.Port() != "443" || !(u.Hostname() == "qq.com" || strings.HasSuffix(u.Hostname(), ".qq.com")) {
		return "", fmt.Errorf("QQ gateway URL invalid")
	}
	return result.URL, nil
}
