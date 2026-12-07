package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/groupassistant"
	_ "github.com/chenhg5/cc-connect/platform/dingtalk"
	_ "github.com/chenhg5/cc-connect/platform/feishu"
	_ "github.com/chenhg5/cc-connect/platform/qqbot"
)

type qqSettings struct {
	AppID     string
	Discovery bool // Explicit identity-only replies for groups not yet enrolled.
}

type appSettings struct{ AppID, RobotCode string }

func appOptions(platform string, cfg *appSettings) map[string]any {
	opts := map[string]any{"group_assistant": true, "allow_from": "*", "group_only": true, "enable_feishu_card": false, "reaction_emoji": "none", "done_emoji": "none"}
	if platform == "feishu" {
		opts["app_id"] = cfg.AppID
		opts["app_secret"] = os.Getenv("CC_GROUP_BOT_SECRET")
	} else {
		opts["client_id"] = cfg.AppID
		opts["client_secret"] = os.Getenv("CC_GROUP_BOT_SECRET")
		opts["robot_code"] = cfg.RobotCode
	}
	return opts
}

type connectionState struct {
	Platform    string
	State       string
	ConnectedAt time.Time
}

type connectionSet struct{ platforms []core.Platform }

func validateQQSettings(cfg *qqSettings) error {
	if cfg == nil {
		return nil
	}
	account, err := strconv.ParseInt(cfg.AppID, 10, 64)
	if err != nil || account <= 0 || strconv.FormatInt(account, 10) != cfg.AppID {
		return fmt.Errorf("invalid official QQ AppID")
	}
	return nil
}

func newConnections(cfg settings) (core.Platform, error) {
	if err := validateConnectionRoster(cfg); err != nil {
		return nil, err
	}
	set := &connectionSet{}
	if cfg.Platform == "" || cfg.Platform == "wecom" {
		botID, secret := os.Getenv("CC_GROUP_BOT_ID"), os.Getenv("CC_GROUP_BOT_SECRET")
		if botID == "" || secret == "" {
			return nil, fmt.Errorf("set CC_GROUP_BOT_ID and CC_GROUP_BOT_SECRET locally")
		}
		wecom, err := core.CreatePlatform("wecom", map[string]any{"mode": "websocket", "bot_id": botID, "bot_secret": secret, "allow_from": "*"})
		if err != nil {
			return nil, err
		}
		set.platforms = append(set.platforms, wecom)
	}
	if cfg.QQ != nil && cfg.Platform != "wecom" {
		qq, err := core.CreatePlatform("qqbot", map[string]any{"group_assistant": true, "app_id": cfg.QQ.AppID, "app_secret": os.Getenv("CC_GROUP_BOT_SECRET"), "allow_from": "*"})
		if err != nil {
			return nil, err
		}
		set.platforms = append(set.platforms, qq)
	}
	if cfg.Platform == "feishu" || cfg.Platform == "dingtalk" {
		if os.Getenv("CC_GROUP_BOT_SECRET") == "" || os.Getenv("CC_GROUP_BOT_ID") != cfg.Application.AppID {
			return nil, fmt.Errorf("application credentials missing or mismatched")
		}
		p, err := core.CreatePlatform(cfg.Platform, appOptions(cfg.Platform, cfg.Application))
		if err != nil {
			return nil, fmt.Errorf("application platform configuration invalid")
		}
		set.platforms = append(set.platforms, p)
	}
	for _, p := range set.platforms {
		if _, ok := p.(core.InboundMediaConfigurer); !ok {
			return nil, fmt.Errorf("platform cannot enforce pre-download admission")
		}
	}
	return set, nil
}

func validateConnectionRoster(cfg settings) error {
	if cfg.Application != nil && cfg.Platform != "feishu" && cfg.Platform != "dingtalk" {
		return fmt.Errorf("application settings belong to another platform")
	}
	switch cfg.Platform {
	case "": // Legacy WeCom plus optional QQ settings remain readable.
		return nil
	case "wecom":
		if cfg.QQ != nil || strings.Contains(cfg.Owner, ":") {
			return fmt.Errorf("WeCom robot cannot contain QQ connection/owner")
		}
		for _, group := range cfg.Groups {
			if strings.HasPrefix(group, "qq:") || strings.HasPrefix(group, "feishu:") || strings.HasPrefix(group, "dingtalk:") {
				return fmt.Errorf("group belongs to another platform")
			}
		}
	case "qq":
		if cfg.QQ == nil {
			return fmt.Errorf("QQ connection settings required")
		}
		if err := validateQQSettings(cfg.QQ); err != nil {
			return err
		}
		validID := func(value string) bool {
			parts := strings.Split(value, ":")
			if len(parts) != 3 || parts[0] != "qq" || parts[1] != cfg.QQ.AppID {
				return false
			}
			return groupassistant.ValidQQIdentity(value, cfg.QQ.AppID)
		}
		if !validID(cfg.Owner) || cfg.Owner == groupassistant.QQIdentity(cfg.QQ.AppID, cfg.QQ.AppID) {
			return fmt.Errorf("QQ owner must belong to this account and differ from the bot")
		}
		if len(cfg.Groups) == 0 && !cfg.QQ.Discovery {
			return fmt.Errorf("configure a group or enable identity discovery")
		}
		for _, group := range cfg.Groups {
			if !validID(group) {
				return fmt.Errorf("QQ group account mismatch")
			}
		}
	case "feishu", "dingtalk":
		if cfg.Application == nil || cfg.QQ != nil {
			return fmt.Errorf("application connection settings required")
		}
		app := cfg.Application.AppID
		if !groupassistant.ValidAppIdentity(cfg.Owner, cfg.Platform, app) {
			return fmt.Errorf("application owner scope mismatch")
		}
		if cfg.Platform == "feishu" && cfg.Application.RobotCode != "" {
			return fmt.Errorf("Feishu does not use robot code")
		}
		if code := cfg.Application.RobotCode; code != "" && (len(code) > 128 || strings.ContainsAny(code, " \t\r\n\x00")) {
			return fmt.Errorf("invalid robot code")
		}
		for _, group := range cfg.Groups {
			if !groupassistant.ValidAppIdentity(group, cfg.Platform, app) {
				return fmt.Errorf("application group scope mismatch")
			}
		}
	default:
		return fmt.Errorf("unsupported message platform")
	}
	return nil
}

func (*connectionSet) Name() string { return "connections" }
func (s *connectionSet) Start(handler core.MessageHandler) error {
	for _, p := range s.platforms {
		if err := p.Start(handler); err != nil {
			_ = s.Stop()
			return err
		}
	}
	return nil
}
func (s *connectionSet) Stop() error {
	var wg sync.WaitGroup
	errors := make(chan error, len(s.platforms))
	for _, p := range s.platforms {
		wg.Add(1)
		go func(p core.Platform) { defer wg.Done(); errors <- p.Stop() }(p)
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			return err
		}
	}
	return nil
}

// Task notices use the same connection as their initiator.
func (s *connectionSet) sendForMessage(ctx context.Context, msg *core.Message, text string) error {
	for _, p := range s.platforms {
		if p.Name() == msg.Platform {
			return sendGroupReply(ctx, p, msg.ReplyCtx, text, true)
		}
	}
	return fmt.Errorf("originating connection unavailable")
}

func sendGroupReply(ctx context.Context, p core.Platform, replyCtx any, text string, followup bool) error {
	// QQ Reply uses the incoming message while its reply window and quota allow it.
	if followup && p.Name() != "qq" {
		return p.Send(ctx, replyCtx, text)
	}
	return p.Reply(ctx, replyCtx, text)
}

func (*connectionSet) Reply(context.Context, any, string) error {
	return fmt.Errorf("reply requires originating connection")
}
func (*connectionSet) Send(context.Context, any, string) error {
	return fmt.Errorf("send requires originating connection")
}

func (s *connectionSet) SetInboundMediaGuard(guard core.InboundMediaGuard, handler func(context.Context, core.Platform, *core.Message)) {
	for _, p := range s.platforms {
		p.(core.InboundMediaConfigurer).SetInboundMediaGuard(guard, handler)
	}
}
func (s *connectionSet) ConnectionStatuses() []connectionState {
	var out []connectionState
	for _, p := range s.platforms {
		entry := connectionState{Platform: p.Name(), State: "unknown"}
		if reporter, ok := p.(interface{ ConnectionStatus() (string, time.Time) }); ok {
			entry.State, entry.ConnectedAt = reporter.ConnectionStatus()
		}
		out = append(out, entry)
	}
	return out
}
func (s *connectionSet) ConnectionStatus() (string, time.Time) {
	state := "connected"
	var at time.Time
	for _, entry := range s.ConnectionStatuses() {
		if entry.State != "connected" {
			state = "connecting"
		}
		if entry.ConnectedAt.After(at) {
			at = entry.ConnectedAt
		}
	}
	return state, at
}
