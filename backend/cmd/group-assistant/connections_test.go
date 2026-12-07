package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/groupassistant"
)

type fakeConnection struct {
	name, status, sent string
	started, stopped   bool
}

func (p *fakeConnection) Name() string                                     { return p.name }
func (p *fakeConnection) Start(core.MessageHandler) error                  { p.started = true; return nil }
func (p *fakeConnection) Stop() error                                      { p.stopped = true; return nil }
func (p *fakeConnection) Send(_ context.Context, _ any, text string) error { p.sent = text; return nil }
func (p *fakeConnection) Reply(ctx context.Context, r any, text string) error {
	return p.Send(ctx, r, text)
}
func (p *fakeConnection) ConnectionStatus() (string, time.Time) { return p.status, time.Time{} }

type commandReplyRunner struct{}

func (commandReplyRunner) Run(context.Context, *groupassistant.Snapshot, string) (string, error) {
	return "", errors.New("commands should not start inference")
}

func (commandReplyRunner) Inspect(context.Context, *groupassistant.Snapshot, string) (groupassistant.NativeInspection, error) {
	used := 25
	return groupassistant.NativeInspection{
		Models: []core.NativeModel{{Model: "demo-model", DisplayName: "Demo model"}},
		Quota:  []core.NativeQuota{{Name: "codex", Windows: []core.NativeQuotaWindow{{UsedPercent: &used}}}},
	}, nil
}

type commandReplyConnection struct {
	fakeConnection
	repliedTo any
}

func (p *commandReplyConnection) Reply(_ context.Context, replyCtx any, text string) error {
	p.repliedTo = replyCtx
	p.sent = text
	return nil
}

func (*commandReplyConnection) Send(context.Context, any, string) error {
	return errProactiveDisabled
}

var errProactiveDisabled = errors.New("proactive messages disabled")

func TestQQCommandRepliesWithProactiveMessagesDisabled(t *testing.T) {
	const owner, group = "qq:999:owner", "qq:999:group"
	store, err := groupassistant.NewStore(t.TempDir(), groupassistant.MemberPrincipal(owner))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	service, err := groupassistant.NewService(groupassistant.Config{
		Platform: "qq", Owner: owner, Groups: []string{group}, WorkDir: t.TempDir(), Language: "zh",
	}, store, commandReplyRunner{})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	for _, tc := range []struct{ command, want string }{
		{"/help", "/model"},
		{"/model", "Demo model"},
		{"/token", "75%"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			ctx := context.Background()
			msg := &core.Message{
				Platform: "qq", UserID: owner, ChannelID: group, ChatName: "test",
				MessageID: tc.command, Content: tc.command, ReplyCtx: "original-message",
			}
			response := service.Handle(ctx, msg)
			p := &commandReplyConnection{fakeConnection: fakeConnection{name: "qq"}}
			if err := sendGroupReply(ctx, p, msg.ReplyCtx, response.Text, response.Followup); err != nil {
				t.Fatal(err)
			}
			if p.repliedTo != msg.ReplyCtx || !strings.Contains(p.sent, tc.want) {
				t.Fatalf("reply to %v contained %q, want %q on the original message", p.repliedTo, p.sent, tc.want)
			}
		})
	}
}

func TestNonQQFollowupUsesSend(t *testing.T) {
	p := &commandReplyConnection{fakeConnection: fakeConnection{name: "wecom"}}
	if err := sendGroupReply(context.Background(), p, "original-message", "result", true); !errors.Is(err, errProactiveDisabled) {
		t.Fatalf("follow-up should use Send, got %v", err)
	}
}

func TestQQApprovalUsesOriginalMessageWithProactiveMessagesDisabled(t *testing.T) {
	p := &commandReplyConnection{fakeConnection: fakeConnection{name: "qq"}}
	set := &connectionSet{platforms: []core.Platform{p}}
	msg := &core.Message{Platform: "qq", ReplyCtx: "original"}
	if err := set.sendForMessage(context.Background(), msg, "approval"); err != nil {
		t.Fatal(err)
	}
	if p.repliedTo != msg.ReplyCtx || p.sent != "approval" {
		t.Fatal("approval did not reply to the initiating message")
	}
}

func TestConcurrentConnectionsKeepApprovalOriginAndIndependentStatus(t *testing.T) {
	w, q := &fakeConnection{name: "wecom", status: "connected"}, &fakeConnection{name: "qq", status: "connecting"}
	set := &connectionSet{platforms: []core.Platform{w, q}}
	if err := set.Start(nil); err != nil {
		t.Fatal(err)
	}
	if !w.started || !q.started {
		t.Fatal("not concurrently available")
	}
	if err := set.sendForMessage(context.Background(), &core.Message{Platform: "qq"}, "approval"); err != nil {
		t.Fatal(err)
	}
	if q.sent != "approval" || w.sent != "" {
		t.Fatal("approval delivered to wrong platform")
	}
	states := set.ConnectionStatuses()
	if len(states) != 2 || states[0].State != "connected" || states[1].State != "connecting" {
		t.Fatal(states)
	}
	if err := set.sendForMessage(context.Background(), &core.Message{Platform: "weixin"}, "secret"); err == nil {
		t.Fatal("unknown platform routed")
	}
	if err := set.Stop(); err != nil {
		t.Fatal(err)
	}
	if !w.stopped || !q.stopped {
		t.Fatal("not all connections stopped")
	}
}

func TestQQSettingsRequireOfficialAppID(t *testing.T) {
	for _, app := range []string{"", "0", "001", "not-an-app", "123/456"} {
		if validateQQSettings(&qqSettings{AppID: app}) == nil {
			t.Fatal("invalid AppID accepted", app)
		}
	}
	if err := validateQQSettings(&qqSettings{AppID: "999"}); err != nil {
		t.Fatal(err)
	}
}

func TestIndependentQQConnectionNeedsNoWeComCredentials(t *testing.T) {
	t.Setenv("CC_GROUP_BOT_ID", "")
	t.Setenv("CC_GROUP_BOT_SECRET", "")
	t.Setenv("CC_GROUP_BOT_SECRET", "synthetic-official-secret")
	cfg := settings{Config: groupassistant.Config{Platform: "qq", Owner: "qq:999:42"}, QQ: &qqSettings{AppID: "999", Discovery: true}}
	p, err := newConnections(cfg)
	if err != nil {
		t.Fatal("QQ required WeCom credentials", err)
	}
	set := p.(*connectionSet)
	if len(set.platforms) != 1 || set.platforms[0].Name() != "qq" {
		t.Fatal("QQ instance started another platform")
	}
	for _, owner := range []string{"owner", "qq:888:42", "qq:999:999"} {
		bad := cfg
		bad.Owner = owner
		if validateConnectionRoster(bad) == nil {
			t.Fatal("invalid owner accepted", owner)
		}
	}
	bad := cfg
	bad.Groups = []string{"qq:888:123"}
	if validateConnectionRoster(bad) == nil {
		t.Fatal("cross-account group accepted")
	}
	bad = cfg
	bad.QQ = nil
	if validateConnectionRoster(bad) == nil {
		t.Fatal("missing QQ connection accepted")
	}
	bad = cfg
	bad.Platform = "wecom"
	if validateConnectionRoster(bad) == nil {
		t.Fatal("QQ config attached to explicit WeCom instance")
	}
}
