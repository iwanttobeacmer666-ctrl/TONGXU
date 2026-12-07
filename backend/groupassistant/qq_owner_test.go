package groupassistant

import (
	"context"
	"errors"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestIndependentQQRobotOwnerPermissionsAndAccountBoundary(t *testing.T) {
	owner, group, member := QQIdentity("999", "42"), QQIdentity("999", "123"), QQIdentity("999", "456")
	store, err := NewStore(t.TempDir(), owner)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	calls := 0
	svc, err := NewService(Config{Platform: "qq", Owner: owner, Groups: []string{group}, Members: map[string][]string{group: {member}}, WorkDir: t.TempDir(), StateDir: t.TempDir()}, store, runnerFunc(func(_ context.Context, snap *Snapshot, _ string) (string, error) { calls++; return "ok", nil }))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	ctx := context.Background()
	for _, user := range []string{owner, member} {
		if r := svc.Handle(ctx, &core.Message{Platform: "qq", UserID: user, ChannelID: group, ChatName: group, MessageID: user, Content: "hello"}); r.Text != "ok" {
			t.Fatal("QQ owner/member could not run", r.Text)
		}
	}
	own := Identity{Group: group, User: owner}
	if r := svc.controlCommand(ctx, own, "/model", "1"); r.Text != svc.T(core.MsgGroupPickFirst, "/model") {
		t.Fatal("QQ owner not recognized by model control", r.Text)
	}
	if r := svc.controlCommand(ctx, Identity{Group: group, User: member}, "/model", "1"); r.Text != svc.failure(ErrDenied).Text {
		t.Fatal("member gained owner permissions")
	}
	if _, err = store.Put(own, FileRef{Owner: "public", Name: "shared.txt"}, []byte("owner-published")); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Put(Identity{Group: group, User: member}, FileRef{Owner: "public", Name: "forbidden.txt"}, []byte("member")); !errors.Is(err, ErrDenied) {
		t.Fatal("QQ member changed public files", err)
	}
	for _, msg := range []*core.Message{
		{Platform: "wecom", UserID: owner, ChannelID: group, ChatName: group},
		{Platform: "qq", UserID: QQIdentity("888", "42"), ChannelID: group, ChatName: group},
		{Platform: "qq", UserID: QQIdentity("999", "777"), ChannelID: group, ChatName: group},
	} {
		if _, err = svc.identity(msg); !errors.Is(err, ErrDenied) {
			t.Fatal("untrusted namespace admitted", msg, err)
		}
	}
	if calls != 2 {
		t.Fatal("denied request reached model", calls)
	}
}
