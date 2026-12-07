package main

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/chenhg5/cc-connect/core"
)

type bindingResult struct {
	Success    bool
	Expired    bool   `json:",omitempty"`
	Owner      string `json:",omitempty"`
	FirstGroup string `json:",omitempty"`
}

func bindingCandidate(msg *core.Message, platform, code string) (bindingResult, bool) {
	if msg == nil || msg.Platform != platform || msg.ChatName == "" || msg.FromVoice || msg.Recalled || msg.IsPermissionResponse {
		return bindingResult{}, false
	}
	parts := strings.Fields(msg.Content)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "/bind") ||
		subtle.ConstantTimeCompare([]byte(strings.ToUpper(parts[1])), []byte(code)) != 1 {
		return bindingResult{}, false
	}
	for _, id := range []string{msg.UserID, msg.ChannelID} {
		if id == "" || len(id) > 250 || strings.IndexFunc(id, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r)
		}) >= 0 {
			return bindingResult{}, false
		}
	}
	return bindingResult{Success: true, Owner: msg.UserID, FirstGroup: msg.ChannelID}, true
}

func serveBindingProbe(ctx context.Context, p core.Platform, platform, code string, onReady func() error) (result bindingResult, err error) {
	candidates := make(chan bindingResult, 1)
	ready := make(chan struct{})
	if onReady == nil {
		close(ready)
	}
	var once sync.Once
	// Use the pre-download path for all four platforms, including WeCom.
	handle := func(_ core.Platform, msg *core.Message) {
		select {
		case <-ready:
		default:
			return
		}
		if ctx.Err() == nil {
			if result, ok := bindingCandidate(msg, platform, code); ok {
				once.Do(func() { candidates <- result })
			}
		}
	}
	p.(core.InboundMediaConfigurer).SetInboundMediaGuard(identityOnlyMediaGuard{}, func(_ context.Context, p core.Platform, msg *core.Message) {
		handle(p, msg)
	})
	if err := p.Start(handle); err != nil {
		return bindingResult{}, fmt.Errorf("start binding connection: %w", err)
	}
	defer func() {
		if stopErr := p.Stop(); stopErr != nil && err == nil {
			result, err = bindingResult{}, fmt.Errorf("stop binding connection: %w", stopErr)
		}
	}()
	if onReady != nil {
		if err := waitForBindingConnection(ctx, p); err != nil {
			return bindingResult{}, err
		}
		close(ready)
		if err := onReady(); err != nil {
			return bindingResult{}, err
		}
	}
	wait, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	result = bindingResult{Expired: true}
	select {
	case candidate := <-candidates:
		if wait.Err() == nil {
			result = candidate
		}
	case <-wait.Done():
	}
	return result, nil
}

func waitForBindingConnection(ctx context.Context, p core.Platform) error {
	reporter, ok := p.(interface{ ConnectionStatus() (string, time.Time) })
	if !ok {
		return fmt.Errorf("binding platform cannot report its connection status")
	}
	wait, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for wait.Err() == nil {
		if state, _ := reporter.ConnectionStatus(); state == "connected" {
			return nil
		}
		select {
		case <-wait.Done():
		case <-tick.C:
		}
	}
	return fmt.Errorf("binding Stream connection was not established: %w", wait.Err())
}

func runBindingProbe(platform string, output io.Writer) error {
	code := os.Getenv("CC_GROUP_BIND_CODE")
	if _, err := hex.DecodeString(code); len(code) != 8 || err != nil || code != strings.ToUpper(code) {
		return fmt.Errorf("invalid binding code")
	}
	var p core.Platform
	var err error
	switch platform {
	case "wecom":
		p, err = newWecomProbePlatform()
	case "qq":
		p, err = newQQProbePlatform()
	default:
		p, err = newAppProbePlatform(platform, false)
	}
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(output)
	timeout := 2 * time.Minute
	var onReady func() error
	if (platform == "dingtalk" || platform == "feishu") && os.Getenv("CC_GROUP_BIND_REPORT_READY") == "1" {
		timeout += 20 * time.Second
		onReady = func() error { return encoder.Encode(struct{ Ready bool }{true}) }
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	result, err := serveBindingProbe(ctx, p, platform, code, onReady)
	if err != nil {
		return err
	}
	return encoder.Encode(result)
}
