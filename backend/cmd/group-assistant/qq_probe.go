package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/chenhg5/cc-connect/core"
)

type identityOnlyMediaGuard struct{}

func (identityOnlyMediaGuard) AdmitMedia(context.Context, *core.Message, int) (*core.InboundMediaAdmission, error) {
	return nil, nil
}
func (identityOnlyMediaGuard) MediaFailure(error) string { return "" }

func newQQProbePlatform() (core.Platform, error) {
	app := os.Getenv("CC_GROUP_BOT_ID")
	if err := validateQQSettings(&qqSettings{AppID: app}); err != nil {
		return nil, err
	}
	return core.CreatePlatform("qqbot", map[string]any{"group_assistant": true, "app_id": app, "app_secret": os.Getenv("CC_GROUP_BOT_SECRET"), "allow_from": "*"})
}

// Identity discovery does not load an agent, workspace, settings, or attachments.
func runQQProbe() error {
	p, err := newQQProbePlatform()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	p.(core.InboundMediaConfigurer).SetInboundMediaGuard(identityOnlyMediaGuard{}, func(ctx context.Context, p core.Platform, m *core.Message) {
		if reply := wecomProbeReply(m); reply != "" {
			_ = p.Reply(ctx, m.ReplyCtx, reply)
		}
	})
	if err := p.Start(nil); err != nil {
		return err
	}
	<-ctx.Done()
	return p.Stop()
}
