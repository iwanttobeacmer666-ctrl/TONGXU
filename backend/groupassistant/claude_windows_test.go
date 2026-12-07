//go:build windows

package groupassistant

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// Opt-in test. It makes no external model requests and uses no personal login.
func TestClaudeCLIWithSyntheticGateway(t *testing.T) {
	claude, codex := os.Getenv("TONGXU_TEST_CLAUDE"), os.Getenv("TONGXU_TEST_CODEX")
	if claude == "" || codex == "" {
		t.Skip("requires explicit local Claude and Codex executables")
	}
	root := t.TempDir()
	work := filepath.Join(root, "work")
	for _, dir := range []string{filepath.Join(work, "public"), filepath.Join(work, ".ccga-tmp")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "protected.txt"), []byte("outside fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "public", "reference.txt"), []byte("public fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	var calls, toolResults atomic.Int32
	var handedOff atomic.Bool
	var script string
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer synthetic-tongxu-test" {
			t.Error("the mock gateway did not receive its synthetic credential")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
		if err != nil {
			t.Error("unexpected request size")
			return
		}
		if strings.Contains(string(body), "TONGXU_PERSONAL_INSTRUCTIONS_FIXTURE") {
			t.Error("personal Claude instructions were sent to the model")
		}
		var request struct {
			Model string
			Tools []struct{ Name string }
		}
		if json.Unmarshal(body, &request) != nil || request.Model != "claude-sonnet-4-6" {
			t.Error("invalid gateway request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		sse := func(event string, data any) {
			payload, _ := json.Marshal(data)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, payload)
		}
		sse("message_start", map[string]any{"type": "message_start", "message": map[string]any{
			"type": "message", "id": "msg_tongxu", "role": "assistant", "model": request.Model,
			"content": []string{}, "usage": map[string]int{"input_tokens": 42, "output_tokens": 0},
		}})
		reason := "end_turn"
		if !handedOff.Swap(true) {
			found := false
			const name = "mcp__tongxu__workspace_run"
			encoded, _ := json.Marshal(map[string]string{"command": script})
			for _, tool := range request.Tools {
				found = found || tool.Name == name
				if tool.Name != name && tool.Name != "EndConversation" {
					t.Errorf("unexpected tool exposed: %s", tool.Name)
				}
			}
			if !found {
				t.Error("controlled shell tool missing from gateway request")
			}
			sse("content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{
				"type": "tool_use", "id": "toolu_tongxu", "name": name, "input": map[string]string{},
			}})
			sse("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0,
				"delta": map[string]string{"type": "input_json_delta", "partial_json": string(encoded)}})
			reason = "tool_use"
		} else {
			if strings.Contains(string(body), "TONGXU_TOOL_BOUNDARY_OK") {
				toolResults.Add(1)
			}
			sse("content_block_start", map[string]any{"type": "content_block_start", "index": 0,
				"content_block": map[string]string{"type": "text", "text": ""}})
			sse("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0,
				"delta": map[string]string{"type": "text_delta", "text": "TONGXU_CONNECTION_OK"}})
		}
		sse("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
		sse("message_delta", map[string]any{"type": "message_delta", "delta": map[string]string{"stop_reason": reason},
			"usage": map[string]int{"output_tokens": 10}})
		sse("message_stop", map[string]string{"type": "message_stop"})
	}))
	defer gateway.Close()
	endpoint, _ := url.Parse(gateway.URL)
	script = `$ErrorActionPreference='Stop'
if($env:ANTHROPIC_AUTH_TOKEN -or $env:ANTHROPIC_API_KEY -or $env:CC_GROUP_BOT_SECRET){throw 'unexpected inherited credential'}
try {[IO.File]::ReadAllText((Join-Path (Split-Path $pwd -Parent) 'protected.txt')) | Out-Null; throw 'protected read succeeded'} catch [UnauthorizedAccessException] {}
if ([IO.File]::ReadAllText((Join-Path $pwd 'public/reference.txt')) -ne 'public fixture'){throw 'public read failed'}
try {[IO.File]::WriteAllText((Join-Path $pwd 'public/reference.txt'),'wrong'); throw 'public write succeeded'} catch [UnauthorizedAccessException] {}
$socket=[Net.Sockets.TcpClient]::new()
try {try {$task=$socket.ConnectAsync('127.0.0.1',` + endpoint.Port() + `); $null=$task.Wait(1500)} catch {}; if($socket.Connected){throw 'network allowed'}} finally {$socket.Dispose()}
[IO.File]::WriteAllText((Join-Path $pwd 'hello.txt'),'isolated result')
'TONGXU_TOOL_BOUNDARY_OK'
`
	account := filepath.Join(root, "account")
	if err := os.Mkdir(account, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(account, "CLAUDE.md"), []byte("TONGXU_PERSONAL_INSTRUCTIONS_FIXTURE"), 0600); err != nil {
		t.Fatal(err)
	}
	profile, err := ExistingClaudeProfile(account, []string{"ANTHROPIC_AUTH_TOKEN=synthetic-tongxu-test",
		"ANTHROPIC_BASE_URL=" + gateway.URL, "ANTHROPIC_MODEL=claude-sonnet-4-6"})
	if err != nil {
		t.Fatal(err)
	}
	n := NewClaudeRunner(Config{ClaudeCommand: claude, CodexCommand: codex, StateDir: root, Owner: "fixture-owner"}, profile, filepath.Join(root, "state"), true)
	id := Identity{Group: "fixture-group", User: "fixture-member"}
	snap := &Snapshot{Dir: work, Identity: id, Approve: func(context.Context, core.Event) (bool, error) { return true, nil },
		Report: func(c Conversation) error { return nil }}
	var thread string
	snap.Report = func(c Conversation) error { thread = c.ThreadID; return nil }
	ctx, stop := context.WithTimeout(context.Background(), 50*time.Second)
	defer stop()
	reply, err := n.Run(ctx, snap, "Make an authorized tool call.")
	if err != nil || reply != "TONGXU_CONNECTION_OK" || thread == "" || toolResults.Load() == 0 {
		t.Fatalf("native Claude tool round failed: err=%v calls=%d toolResults=%d", err, calls.Load(), toolResults.Load())
	}
	created, err := os.ReadFile(filepath.Join(work, "hello.txt"))
	if err != nil || string(created) != "isolated result" {
		t.Fatalf("authorized output missing: %v", err)
	}
	snap.ResumeID = thread
	reply, err = n.Run(ctx, snap, "Continue the current session.")
	if err != nil || reply != "TONGXU_CONNECTION_OK" || thread != snap.ResumeID {
		t.Fatalf("resume failed: err=%v calls=%d", err, calls.Load())
	}
	before := calls.Load()
	if err = CheckClaudeStartup(ctx, claude, codex, root); err != nil || before != calls.Load() {
		t.Fatalf("local startup check failed or used the gateway: %v", err)
	}

	// Use an isolated fake home to exercise the stored-login runner's native
	// transcript routing without accessing the Windows user's credentials.
	profile.accountDir = account
	n = NewClaudeRunner(Config{ClaudeCommand: claude, CodexCommand: codex, StateDir: root, Owner: "fixture-owner"}, profile, filepath.Join(root, "account-state"), true)
	snap.ResumeID = ""
	if _, err = n.Run(ctx, snap, "Start an account-backed session."); err != nil {
		t.Fatal(err)
	}
	project, err := claudeAccountProject(account, n.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(project, thread+".jsonl")); err != nil {
		t.Fatal("session was not stored in the bot's namespace", err)
	}
	snap.ResumeID = thread
	if _, err = n.Run(ctx, snap, "Resume the owned account-backed session."); err != nil {
		t.Fatal(err)
	}
	if err := deleteClaudeTranscripts(n.stateDir, account, []string{thread}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(project, thread+".jsonl")); !os.IsNotExist(err) {
		t.Fatal("owned transcript was not removed", err)
	}
	if _, err := os.Stat(filepath.Join(account, "CLAUDE.md")); err != nil {
		t.Fatal("personal account file was changed", err)
	}
}
