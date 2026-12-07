package groupassistant

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestReplyPreferencesAuthorizationScopeAndRestart(t *testing.T) {
	var prompt string
	run := runnerFunc(func(_ context.Context, _ *Snapshot, request string) (string, error) {
		prompt = request
		return "reply", nil
	})
	original, store := testService(t, run)
	cfg := original.cfg
	cfg.StateDir = t.TempDir()
	cfg.Groups = []string{"group", "other"}
	cfg.Members = map[string][]string{"group": {"alice", "bob"}, "other": {"alice"}}
	svc, err := NewService(cfg, store, run)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()
	next := 0
	send := func(group, user, command string) string {
		next++
		msg := memberMessage(user, fmt.Sprint(next), command)
		msg.ChannelID = group
		return svc.Handle(context.Background(), msg).Text
	}
	denied := svc.T(core.MsgGroupDenied)
	if send("group", "guest", "/role set unauthorized") != denied ||
		send("group", "alice", "/grouprule add unauthorized") != denied {
		t.Fatal("unauthorized setting accepted")
	}
	send("group", "alice", "/role set original-role")
	send("group", "bob", "/role set current-role")
	if role := send("group", "alice", "/role"); role != "current-role" {
		t.Fatal(role)
	}
	if got := send("group", "alice", "/rule add alice-preference-with-private-tail"); got != svc.T(core.MsgGroupRuleAdded, 1) {
		t.Fatal(got)
	}
	send("group", "alice", "/rule add second-preference")
	send("group", "owner", "/grouprule add shared-rule")
	if got := send("group", "bob", "/rule del 1"); got != denied {
		t.Fatal(got)
	}
	if got := send("group", "alice", "/rule list"); strings.Contains(got, "private-tail") || !strings.Contains(got, "#1") || !strings.Contains(got, "#2") {
		t.Fatal(got)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, err := NewService(cfg, store, run)
	if err != nil {
		t.Fatal(err)
	}
	svc = restarted
	send("group", "alice", "hello")
	for _, expected := range []string{"current-role", "alice-preference-with-private-tail", "second-preference", "shared-rule"} {
		if !strings.Contains(prompt, expected) {
			t.Fatalf("prompt missing %q", expected)
		}
	}
	if strings.Contains(prompt, "original-role") {
		t.Fatal("replaced role remained active")
	}
	send("group", "bob", "hello")
	if !strings.Contains(prompt, "shared-rule") || strings.Contains(prompt, "alice-preference") {
		t.Fatal("personal rule crossed member boundary")
	}
	send("other", "alice", "hello")
	if strings.Contains(prompt, "shared-rule") || strings.Contains(prompt, "current-role") {
		t.Fatal("group settings crossed group boundary")
	}
	send("group", "bob", "/role clear")
	send("group", "owner", "/rule del 1")
	send("group", "alice", "/rule del 2")
	send("group", "owner", "/grouprule del 3")
	send("group", "alice", "hello again")
	for _, deleted := range []string{"current-role", "alice-preference", "second-preference", "shared-rule"} {
		if strings.Contains(prompt, deleted) {
			t.Fatalf("removed setting %q was still injected", deleted)
		}
	}
}
