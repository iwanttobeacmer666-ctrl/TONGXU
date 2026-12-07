package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/chenhg5/cc-connect/groupassistant"
)

func TestQQManagementBootstrapsEmptyRosterAndKeepsOwnerIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	data := []byte(`{"Version":1,"Platform":"qq","Owner":"qq:999:42","BotID":"999","Groups":[],"QQ":{"AppID":"999","Discovery":true}}`)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	owner := "qq:999:42"
	store, err := groupassistant.NewStore(t.TempDir(), owner)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc, err := groupassistant.NewService(groupassistant.Config{Platform: "qq", Owner: owner, WorkDir: t.TempDir(), StateDir: t.TempDir()}, store, managementRunner{})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	m := &operatorManager{path: path, owner: owner, service: svc}
	ctx := context.Background()
	initial := m.handle(ctx, manageRequest{Action: "list"})
	if !initial.Success || len(initial.Groups) != 0 {
		t.Fatal(initial)
	}
	group := m.handle(ctx, manageRequest{Action: "group-add", Group: "123", Version: initial.Version})
	if !group.Success || group.Groups[0].ID != "qq:999:123" {
		t.Fatal(group)
	}
	member := m.handle(ctx, manageRequest{Action: "add", Group: "123", User: "456", Version: group.Version})
	if !member.Success || member.Groups[0].Members[0].ID != "qq:999:456" {
		t.Fatal(member)
	}
	denied := m.handle(ctx, manageRequest{Action: "add", Group: "123", User: "qq:888:456", Version: member.Version})
	if denied.Success {
		t.Fatal("foreign account enrolled")
	}
	if _, err = store.Put(groupassistant.Identity{Group: "qq:999:123", User: owner}, groupassistant.FileRef{Owner: "public", Name: "report.txt"}, []byte("synthetic")); err != nil {
		t.Fatal(err)
	}
	files := m.handle(ctx, manageRequest{Action: "documents", Group: "123", User: "public", Version: member.Version})
	if !files.Success {
		t.Fatal("QQ owner not recognized in file management", files)
	}
	unchanged := m.handle(ctx, manageRequest{Action: "list"})
	if unchanged.Version != member.Version {
		t.Fatal("rejected enrollment changed settings")
	}
}
