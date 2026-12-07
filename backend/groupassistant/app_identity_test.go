package groupassistant

import (
	"context"
	"errors"
	"github.com/chenhg5/cc-connect/core"
	"testing"
)

func TestApplicationPlatformsKeepAuthorizationAndStorageIsolated(t *testing.T) {
	for _, platform := range []string{"feishu", "dingtalk"} {
		t.Run(platform, func(t *testing.T) {
			owner, group, user := AppIdentity(platform, "app1", "owner"), AppIdentity(platform, "app1", "cidA=="), AppIdentity(platform, "app1", "alice")
			store, err := NewStore(t.TempDir(), owner)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			calls := 0
			runner := runnerFunc(func(_ context.Context, snap *Snapshot, _ string) (string, error) {
				calls++
				if snap.Identity.User != user {
					t.Error("wrong file actor")
				}
				return "ok", nil
			})
			svc, err := NewService(Config{Platform: platform, Owner: owner, Groups: []string{group}, Members: map[string][]string{group: {user}}, WorkDir: t.TempDir(), StateDir: t.TempDir()}, store, runner)
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()
			msg := &core.Message{Platform: platform, ChannelID: group, UserID: user, ChatName: "test", MessageID: "1", Content: "hello"}
			if got := svc.Handle(context.Background(), msg); got.Text != "ok" {
				t.Fatal(got.Text)
			}
			for _, change := range []func(*core.Message){func(m *core.Message) { m.Platform = "wecom" }, func(m *core.Message) { m.UserID = "alice" }, func(m *core.Message) { m.UserID = AppIdentity(platform, "app2", "alice") }, func(m *core.Message) { m.ChannelID = AppIdentity(platform, "app2", "cidA==") }, func(m *core.Message) { m.ChatName = "" }} {
				bad := *msg
				change(&bad)
				if _, err := svc.identity(&bad); !errors.Is(err, ErrDenied) {
					t.Fatal("forged identity accepted", bad, err)
				}
			}
			if calls != 1 || MemberPrincipal(user) != user {
				t.Fatal("unexpected runner or principal")
			}
			if err := svc.ApplyMember(context.Background(), group, user, false, func() error { return nil }); err != nil {
				t.Fatal(err)
			}
			if _, err := svc.AdmitMedia(context.Background(), msg, 1); !errors.Is(err, ErrDenied) {
				t.Fatal("revoked member may download", err)
			}
			if err := svc.ApplyRoster(context.Background(), []string{AppIdentity(platform, "app2", "other")}, nil, func() error { return nil }); err == nil {
				t.Fatal("foreign app enrolled")
			}
		})
	}
}

func TestApplicationEnrollmentRejectsOtherNamespaces(t *testing.T) {
	group := AppIdentity("feishu", "cli_demo", "oc_chat")
	for _, user := range []string{"alice", "qq:999:alice", "dingtalk:cli_demo:alice", "feishu:other:alice", "feishu:cli_demo:a:b"} {
		if ValidateMembers("owner", []string{group}, map[string][]string{group: {user}}) == nil {
			t.Fatal(user)
		}
	}
	if MemberPrincipal("alice") != "wecom:alice" {
		t.Fatal("legacy identity changed")
	}
}
