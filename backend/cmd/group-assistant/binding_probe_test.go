package main

import (
	"context"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

type bindingTestPlatform struct {
	core.Platform
	onStart func(core.MessageHandler)
	guard   core.InboundMediaGuard
	guarded func(context.Context, core.Platform, *core.Message)
	stopped bool
	state   string
}

func (p *bindingTestPlatform) ConnectionStatus() (string, time.Time) { return p.state, time.Time{} }

func (p *bindingTestPlatform) SetInboundMediaGuard(g core.InboundMediaGuard, h func(context.Context, core.Platform, *core.Message)) {
	p.guard, p.guarded = g, h
}

func (p *bindingTestPlatform) Start(h core.MessageHandler) error {
	p.onStart(h)
	return nil
}

func (p *bindingTestPlatform) Stop() error {
	p.stopped = true
	return nil
}

func TestBindingProbeReturnsOneAuthenticatedGroupCandidate(t *testing.T) {
	for _, platform := range []string{"wecom", "qq", "feishu", "dingtalk"} {
		t.Run(platform, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			p := &bindingTestPlatform{}
			p.onStart = func(direct core.MessageHandler) {
				valid := core.Message{Platform: platform, ChatName: "group", ChannelID: "group-id", UserID: "user-id", Content: " /bind a1b2c3d4 "}
				if platform != "wecom" {
					valid.ChannelID = platform + ":app:group-id"
					valid.UserID = platform + ":app:user-id"
				}
				deliver := direct
				if platform != "wecom" {
					deliver = func(pf core.Platform, msg *core.Message) { p.guarded(ctx, pf, msg) }
				}
				for _, bad := range []func(*core.Message){
					func(m *core.Message) { m.Content = "/bind FFFFFFFF" },
					func(m *core.Message) { m.Content, m.ExtraContent = "quoted", m.Content },
					func(m *core.Message) { m.ChatName = "" },
					func(m *core.Message) { m.FromVoice = true },
					func(m *core.Message) { m.IsPermissionResponse = true },
					func(m *core.Message) { m.Platform = "other" },
					func(m *core.Message) { m.UserID = "bad\nid" },
					func(m *core.Message) { m.Content += " extra" },
				} {
					msg := valid
					bad(&msg)
					deliver(p, &msg)
				}
				if admission, err := p.guard.AdmitMedia(ctx, &valid, 1); admission != nil || err != nil {
					t.Fatal("binding must not admit downloads")
				}
				deliver(p, &valid)
				replay := valid
				replay.UserID += "-replay"
				deliver(p, &replay)
			}
			result, err := serveBindingProbe(ctx, p, platform, "A1B2C3D4", nil)
			prefix := ""
			if platform != "wecom" {
				prefix = platform + ":app:"
			}
			if err != nil || !p.stopped || !result.Success || result.Owner != prefix+"user-id" || result.FirstGroup != prefix+"group-id" {
				t.Fatalf("unexpected binding: %+v, stopped=%v, err=%v", result, p.stopped, err)
			}
		})
	}
}

func TestBindingProbeExpiresAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := &bindingTestPlatform{onStart: func(h core.MessageHandler) {
		cancel()
		h(nil, &core.Message{Platform: "wecom", UserID: "user", ChannelID: "group", ChatName: "group", Content: "/bind A1B2C3D4"})
	}}
	result, err := serveBindingProbe(ctx, p, "wecom", "A1B2C3D4", nil)
	if err != nil || result != (bindingResult{Expired: true}) || !p.stopped {
		t.Fatalf("expired binding returned %+v, stopped=%v, err=%v", result, p.stopped, err)
	}
}

func TestBindingProbeWaitsForAppConnection(t *testing.T) {
	for _, platform := range []string{"dingtalk", "feishu"} {
		t.Run(platform, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			p := &bindingTestPlatform{state: "connected"}
			early := core.Message{Platform: platform, UserID: "early", ChannelID: "group", ChatName: "group", Content: "/bind A1B2C3D4"}
			p.onStart = func(h core.MessageHandler) { h(p, &early) }
			result, err := serveBindingProbe(ctx, p, platform, "A1B2C3D4", func() error {
				afterReady := early
				afterReady.UserID = "ready"
				p.guarded(ctx, p, &afterReady)
				return nil
			})
			if err != nil || !p.stopped || !result.Success || result.Owner != "ready" {
				t.Fatalf("expected binding after ready, got %+v, stopped=%v, err=%v", result, p.stopped, err)
			}
		})
	}
}

func TestDingTalkBindingConnectionFailureDoesNotRevealCode(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := &bindingTestPlatform{state: "connecting", onStart: func(core.MessageHandler) { cancel() }}
	result, err := serveBindingProbe(ctx, p, "dingtalk", "A1B2C3D4", func() error {
		t.Fatal("reported ready without a connection")
		return nil
	})
	if err == nil || !p.stopped || result != (bindingResult{}) {
		t.Fatalf("expected a connection failure, got %+v, stopped=%v, err=%v", result, p.stopped, err)
	}
}
