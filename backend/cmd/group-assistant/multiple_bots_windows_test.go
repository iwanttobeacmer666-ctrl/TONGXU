package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/groupassistant"
)

func TestMultipleBotsIndependentPipesAndOfflineManagement(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	paths := []string{operatorFixture(t), operatorFixture(t), operatorFixture(t)}
	cancels := make([]context.CancelFunc, 2)
	for i := 0; i < 2; i++ {
		childCtx, stop := context.WithCancel(ctx)
		cancels[i] = stop
		release, e := operatorLock(filepath.Join(filepath.Dir(paths[i]), "service.lock"))
		if e != nil {
			t.Fatal(e)
		}
		// The lock represents the real backend lifetime, not pipe availability.
		defer release()
		store, e := groupassistant.NewStore(t.TempDir(), "wecom:owner")
		if e != nil {
			t.Fatal(e)
		}
		defer store.Close()
		svc, e := groupassistant.NewService(groupassistant.Config{Owner: "owner", Groups: []string{"group", "other"}, Members: map[string][]string{"group": {"alice"}, "other": {"alice"}}, WorkDir: t.TempDir()}, store, managementRunner{})
		if e != nil {
			t.Fatal(e)
		}
		defer svc.Close()
		closePipe, e := startOperatorPipe(childCtx, paths[i], &operatorManager{path: paths[i], owner: "owner", service: svc, shutdown: stop})
		if e != nil {
			t.Fatal(e)
		}
		defer closePipe()
	}
	call := func(path string, request string) manageReply {
		t.Helper()
		command := exec.CommandContext(ctx, exe, "-manage-local", "-operator-settings", path)
		command.Stdin = strings.NewReader(request)
		data, e := command.Output()
		if e != nil {
			t.Fatalf("management failed: %v", e)
		}
		var reply manageReply
		if e = json.Unmarshal(data, &reply); e != nil || !reply.Success {
			t.Fatalf("invalid reply: %v %s", e, data)
		}
		return reply
	}
	for _, path := range paths[:2] {
		if !call(path, `{"Action":"status"}`).Online {
			t.Fatal("independent service missing")
		}
	}
	// Two real management endpoints are active, but the third bot is offline
	// and may still change its roster. The former global process scan denied it.
	offline := call(paths[2], `{"Action":"list"}`)
	if offline.Online {
		t.Fatal("offline bot inherited another bot's state")
	}
	changed := call(paths[2], `{"Action":"add","Group":"group","User":"charlie","Version":"`+offline.Version+`"}`)
	if changed.Online || !changed.Applied {
		t.Fatal("offline roster mutation failed")
	}
	active := call(paths[0], `{"Action":"list"}`)
	stopped := call(paths[0], `{"Action":"service-stop","Version":"`+active.Version+`"}`)
	if !stopped.Success {
		t.Fatal("stop rejected")
	}
	// The first pipe has closed, but its lifetime lock is deliberately still
	// held as during cleanup. There must be no offline fallback to that target.
	select {
	case <-time.After(100 * time.Millisecond):
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cmd := exec.CommandContext(ctx, exe, "-manage-local", "-operator-settings", paths[0])
	cmd.Stdin = strings.NewReader(`{"Action":"list"}`)
	if _, e := cmd.Output(); e == nil {
		t.Fatal("cleanup lock did not prevent offline fallback")
	}
	if !call(paths[1], `{"Action":"status"}`).Online {
		t.Fatal("stopping one bot affected another")
	}
	cancels[1]()
}
