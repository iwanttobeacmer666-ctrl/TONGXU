package groupassistant

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func TestConfiguredAttachmentReachesWorkspaceAfterLimitDecrease(t *testing.T) {
	const attachmentBytes = 15 << 20
	svc, store := testService(t, func(_ context.Context, snap *Snapshot, _ string) (string, error) {
		for logical := range snap.Entries {
			info, err := os.Stat(filepath.Join(snap.Dir, filepath.FromSlash(logical)))
			if err == nil && info.Size() == attachmentBytes {
				return "read upload", nil
			}
		}
		return "", errors.New("large attachment did not reach workspace")
	})
	set := func(policy TaskLimitPolicy) {
		t.Helper()
		if err := svc.ApplyTaskLimits(policy, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	set(TaskLimitPolicy{Bot: TaskLimits{AttachmentMiB: 16, Downloads: 2}, Groups: map[string]TaskLimits{"group": {Attachments: 1}}})
	msg := memberMessage("owner", "large", "review my presentation")
	if _, err := svc.AdmitMedia(context.Background(), msg, 2); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	a, err := svc.AdmitMedia(context.Background(), msg, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if a.MaxBytes != 16<<20 || a.MaxCount != 1 {
		t.Fatalf("unexpected admission %+v", a)
	}
	b, err := svc.AdmitMedia(context.Background(), memberMessage("alice", "other", "file"), 1)
	if err != nil {
		t.Fatal("second download did not fit", err)
	}
	defer b.Close()
	if _, err := svc.AdmitMedia(context.Background(), memberMessage("bob", "third", "file"), 1); !errors.Is(err, errMediaBusy) {
		t.Fatal(err)
	}
	set(TaskLimitPolicy{})
	b.Close()
	msg.Files = []core.FileAttachment{{FileName: "presentation.pptx", Data: make([]byte, attachmentBytes)}}
	a.Downloaded()
	response := svc.Handle(a.Context, msg)
	if response.Text != "read upload" {
		t.Fatal(response.Text)
	}
	names, err := store.List(Identity{"group", "wecom:owner"}, "mine")
	if err != nil || len(names) != 1 {
		t.Fatal(names, err)
	}
	data, err := store.read(Identity{"group", "wecom:owner"}, FileRef{Name: names[0]}, MaxStoredFileBytes)
	if err != nil || len(data) != attachmentBytes {
		t.Fatal(len(data), err)
	}
	_, feishu := (TaskLimitPolicy{Bot: TaskLimits{AttachmentMiB: 16}}).limits("feishu:app:group")
	if feishu.AttachmentMiB != 8 {
		t.Fatal(feishu)
	}
}

func TestTaskLimitParallelMembersAndLiveDecrease(t *testing.T) {
	svc, _ := testService(t, func(context.Context, *Snapshot, string) (string, error) { return "", nil })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	policy := TaskLimitPolicy{Bot: TaskLimits{Running: 2, MemberTasks: 2}, Groups: map[string]TaskLimits{"group": {TimeoutSeconds: 120}}}
	if err := svc.ApplyTaskLimits(policy, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	add := func(user string) *groupTask {
		t.Helper()
		task, _, err := svc.addTask(ctx, Identity{"group", "wecom:" + user})
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	alice1, alice2, bob := add("alice"), add("alice"), add("bob")
	if limits, err := svc.awaitTask(ctx, alice1); err != nil || limits.TimeoutSeconds != 120 {
		t.Fatal(limits, err)
	}
	wait, stop := context.WithTimeout(ctx, 25*time.Millisecond)
	defer stop()
	if _, err := svc.awaitTask(wait, alice2); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("same member ran concurrently", err)
	}
	if _, err := svc.awaitTask(ctx, bob); err != nil {
		t.Fatal("different members should run in parallel", err)
	}
	if err := svc.ApplyTaskLimits(TaskLimitPolicy{}, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	blocked := func() {
		t.Helper()
		wait, stop := context.WithTimeout(ctx, 25*time.Millisecond)
		defer stop()
		if _, err := svc.awaitTask(wait, alice2); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("task ran over limit", err)
		}
	}
	blocked()
	svc.finishTask(alice1)
	blocked() // Bob continues after lowering the cap, so Alice still waits.
	svc.finishTask(bob)
	if limits, err := svc.awaitTask(ctx, alice2); err != nil || limits.TimeoutSeconds != 300 {
		t.Fatal(limits, err)
	}
	svc.finishTask(alice2)
}
