package main

import (
	"context"
	"testing"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/groupassistant"
)

func TestOperatorTaskLimitsPersistAndApplyOnline(t *testing.T) {
	m, _ := extendedManager(t)
	ctx := context.Background()
	get := manageRequest{Action: "limits-get", Group: "group"}
	initial := m.handle(ctx, get)
	if !initial.Success || initial.Limits.Defaults.AttachmentMiB != 8 {
		t.Fatalf("%+v", initial)
	}
	req := manageRequest{
		Action: "limits-save", Group: "group", Version: initial.Version,
		BotLimits:   &groupassistant.TaskLimits{AttachmentMiB: 16},
		GroupLimits: &groupassistant.TaskLimits{AttachmentMiB: 15, Attachments: 1},
	}
	saved := m.handle(ctx, req)
	if !saved.Success || !saved.Applied || saved.Version == initial.Version {
		t.Fatalf("%+v", saved)
	}
	if stale := m.handle(ctx, req); stale.Success {
		t.Fatal("stale settings overwrite accepted")
	}
	offline := &operatorManager{path: m.path}
	loaded := offline.handle(ctx, get)
	if !loaded.Success || loaded.Limits.Bot.AttachmentMiB != 16 || loaded.Limits.Group.AttachmentMiB != 15 {
		t.Fatalf("limits not persisted: %+v", loaded)
	}
	other := offline.handle(ctx, manageRequest{Action: "limits-get", Group: "other"})
	if !other.Success || other.Limits.Group != (groupassistant.TaskLimits{}) {
		t.Fatalf("other group was modified: %+v", other)
	}
	msg := &core.Message{ChannelID: "group", ChatName: "group", UserID: "alice", Content: "work"}
	admission, err := m.service.AdmitMedia(ctx, msg, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer admission.Close()
	if admission.MaxBytes != 15<<20 || admission.MaxCount != 1 {
		t.Fatalf("limits were not applied: %+v", admission)
	}
}
