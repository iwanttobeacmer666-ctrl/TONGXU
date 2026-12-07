package groupassistant

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestQQEnrollmentAndPlatformNamespaces(t *testing.T) {
	var actors []Identity
	svc, store := testService(t, func(_ context.Context, snap *Snapshot, prompt string) (string, error) {
		if !strings.Contains(prompt, "shared-qq-context") || strings.Contains(prompt, "other-group-private") {
			t.Fatal("QQ public group context missing or crossed group boundary")
		}
		actors = append(actors, snap.Identity)
		return "ok", nil
	})
	t.Cleanup(func() { svc.Close() })
	group, user := QQIdentity("999", "123"), QQIdentity("999", "456")
	groups := []string{"group", group, QQIdentity("888", "123")}
	members := map[string][]string{"group": {"alice"}, group: {user}, QQIdentity("888", "123"): {QQIdentity("888", "456")}}
	if err := svc.ApplyRoster(context.Background(), groups, members, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	svc.history[group] = []string{"shared-qq-context"}
	svc.history["group"] = []string{"other-group-private"}
	msg := &core.Message{Platform: "qq", UserID: user, ChannelID: group, ChatName: "test", MessageID: "1", Content: "hello"}
	if got := svc.Handle(context.Background(), msg); got.Text != "ok" {
		t.Fatal(got.Text)
	}
	if len(actors) != 1 || actors[0] != (Identity{Group: group, User: user}) {
		t.Fatal(actors)
	}
	putTestFile(t, store, actors[0], "private.txt", "private")
	if _, err := store.Read(Identity{Group: QQIdentity("888", "123"), User: QQIdentity("888", "456")}, FileRef{Name: "private.txt"}); err == nil {
		t.Fatal("cross-account file leak")
	}
	for _, change := range []func(*core.Message){
		func(m *core.Message) { m.Platform = "wecom" },
		func(m *core.Message) { m.UserID = QQIdentity("888", "456") },
		func(m *core.Message) { m.UserID = QQIdentity("999", "777") },
		func(m *core.Message) { m.UserID = "owner" },
		func(m *core.Message) { m.ChannelID = "group" },
	} {
		bad := *msg
		bad.MessageID = "bad"
		change(&bad)
		if _, err := svc.identity(&bad); !errors.Is(err, ErrDenied) {
			t.Fatal("forged identity accepted", bad, err)
		}
	}
	unknown := *msg
	unknown.UserID = QQIdentity("999", "777")
	unknown.Content = "/whoami"
	unknown.MessageID = "whoami"
	if got := svc.Handle(context.Background(), &unknown); !strings.Contains(got.Text, unknown.UserID) {
		t.Fatal(got.Text)
	}
	if len(actors) != 1 {
		t.Fatal("identity query executed model")
	}
	if err := svc.ApplyMember(context.Background(), group, user, false, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AdmitMedia(context.Background(), msg, 1); !errors.Is(err, ErrDenied) {
		t.Fatal("revoked member admitted media", err)
	}
	if got := MemberPrincipal("alice"); got != "wecom:alice" {
		t.Fatal("legacy storage key changed", got)
	}
	if got := MemberPrincipal(user); got != user {
		t.Fatal(got)
	}
}

func TestQQEnrollmentRejectsMixedAccountAndLegacyIDs(t *testing.T) {
	group := QQIdentity("999", "123")
	for _, user := range []string{"alice", "wecom:alice", QQIdentity("888", "456"), "qq:999:invalid/path"} {
		if ValidateMembers("owner", []string{group}, map[string][]string{group: {user}}) == nil {
			t.Fatal("mixed namespace enrolled", user)
		}
	}
	if ValidateMembers("owner", []string{"group"}, map[string][]string{"group": {QQIdentity("999", "456")}}) == nil {
		t.Fatal("QQ identity enrolled into legacy group")
	}
}

func TestQQCodexThreadsResumeOnlyForTheirOriginalMember(t *testing.T) {
	group := QQIdentity("999", "123")
	alice, bob := QQIdentity("999", "456"), QQIdentity("999", "789")
	store, err := NewStore(t.TempDir(), "wecom:owner")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	resumed := map[string]string{}
	runner := runnerFunc(func(_ context.Context, snap *Snapshot, _ string) (string, error) {
		if snap.ResumeID != resumed[snap.Identity.User] {
			t.Fatal("wrong member thread resumed", snap.Identity, snap.ResumeID)
		}
		thread := "thread-" + digestID(snap.Identity.User)[:12]
		if err := snap.Report(Conversation{Identity: snap.Identity, ThreadID: thread}); err != nil {
			return "", err
		}
		resumed[snap.Identity.User] = thread
		return "ok", nil
	})
	cfg := Config{Owner: "owner", Groups: []string{group}, Members: map[string][]string{group: {alice, bob}}, WorkDir: t.TempDir(), StateDir: t.TempDir()}
	svc, err := NewService(cfg, store, runner)
	if err != nil {
		t.Fatal(err)
	}
	for i, user := range []string{alice, bob, alice} {
		m := &core.Message{Platform: "qq", ChannelID: group, ChatName: "test", UserID: user, MessageID: string(rune('a' + i)), Content: "hello"}
		if response := svc.Handle(context.Background(), m); response.Text != "ok" {
			t.Fatal(response.Text)
		}
	}
	if err = svc.Close(); err != nil {
		t.Fatal(err)
	}
	svc, err = NewService(cfg, store, runner)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	if response := svc.Handle(context.Background(), &core.Message{Platform: "qq", ChannelID: group, ChatName: "test", UserID: bob, MessageID: "after-restart", Content: "hello"}); response.Text != "ok" {
		t.Fatal(response.Text)
	}
}
