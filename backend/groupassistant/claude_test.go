package groupassistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
	"github.com/google/uuid"
)

func TestExistingClaudeProfileUsesLoginOrConfiguredGateway(t *testing.T) {
	home := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ExistingClaudeProfile(home, nil); err == nil {
		t.Fatal("an empty account must ask the user to sign in")
	}
	write(".credentials.json", "native CLI owns this synthetic credential file")
	login, err := ExistingClaudeProfile(home, []string{"CC_GROUP_BOT_SECRET=fixture"})
	if err != nil || login.AccountDirectory() != home || len(login.Env) != 0 {
		t.Fatalf("native login did not stay in the original CLI account directory: %v", err)
	}
	write("settings.json", `{"env":{"ANTHROPIC_BASE_URL":"https://gateway.example","ANTHROPIC_AUTH_TOKEN":"synthetic","PATH":"ignored"},"hooks":{"anything":"ignored"},"model":"fixture-model"}`)
	gateway, err := ExistingClaudeProfile(home, []string{"ANTHROPIC_AUTH_TOKEN=lower-priority", "ANTHROPIC_API_KEY=unused", "CC_GROUP_BOT_SECRET=fixture"})
	if err != nil || gateway.AccountDirectory() != "" || len(gateway.Env) != 2 || gateway.Env["ANTHROPIC_AUTH_TOKEN"] != "synthetic" || gateway.Model != "fixture-model" || gateway.scope == login.scope {
		t.Fatalf("existing gateway did not use only its selected provider settings: %v", err)
	}
}

func TestClaudeExternalProfile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private-settings.json")
	load := func(value string) (ClaudeProfile, error) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		return ReadClaudeProfile(path)
	}
	first, err := load(`{"env":{"ANTHROPIC_BASE_URL":"https://proxy.example","ANTHROPIC_AUTH_TOKEN":"fixture"},"model":"vendor/model","models":[{"id":"vendor/large","efforts":["high"]}]}`)
	if err != nil || len(first.models()) != 2 || first.models()[0].Model != "vendor/model" {
		t.Fatalf("external profile or model catalog rejected: %v", err)
	}
	rotated, err := load(`{"env":{"ANTHROPIC_BASE_URL":"https://proxy.example/","ANTHROPIC_AUTH_TOKEN":"fixture-rotated"},"model":"vendor/large"}`)
	if err != nil || rotated.scope != first.scope {
		t.Fatalf("credential or model rotation changed session identity: %v", err)
	}
	changed, err := load(`{"env":{"ANTHROPIC_BASE_URL":"https://other.example","ANTHROPIC_AUTH_TOKEN":"fixture"},"model":"vendor/model"}`)
	if err != nil || changed.scope == first.scope {
		t.Fatalf("gateway change did not change session identity: %v", err)
	}
	for _, value := range []string{
		`{"env":{"ANTHROPIC_API_KEY":"fixture","PATH":"other"}}`,
		`{"env":{"ANTHROPIC_API_KEY":"fixture","ANTHROPIC_AUTH_TOKEN":"also-fixture"}}`,
		`{"env":{"ANTHROPIC_BASE_URL":"https://user:fixture@proxy.example","ANTHROPIC_AUTH_TOKEN":"fixture"}}`,
		`{"env":{"ANTHROPIC_API_KEY":"fixture"},"hooks":{}}`,
	} {
		if _, err := load(value); err == nil {
			t.Error("accepted conflicting or executable configuration")
		}
	}
}

func TestClaudeEngineSwitchKeepsOwnedSessionsAndStopsHistoryTransfer(t *testing.T) {
	dir := t.TempDir()
	main, err := newChatState(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { main.Close() }()
	id := Identity{Group: "fixture-group", User: "fixture-user"}
	save := func(state *ChatState, thread string) {
		t.Helper()
		if err := state.SaveConversation(id, Conversation{Identity: id, ThreadID: thread}); err != nil {
			t.Fatal(err)
		}
	}
	open := func(runner Runner) *ChatState {
		t.Helper()
		state, err := prepareAgentState(dir, main, runner)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	history := func(value string) {
		t.Helper()
		if err := main.SaveHistory(id.Group, []string{value}); err != nil {
			t.Fatal(err)
		}
	}
	codex := &NativeRunner{}
	claude := &ClaudeRunner{profile: ClaudeProfile{scope: "claude-" + digestID("fixture-gateway")}}
	save(main, "codex-thread")
	history("old Codex context")
	current := open(claude)
	if len(main.History(id.Group)) != 0 || current.Conversation(id).ThreadID != "" {
		t.Fatal("Codex history reached Claude")
	}
	thread := uuid.NewString()
	save(current, thread)
	current.Close()
	history("old Claude context")
	if open(codex).Conversation(id).ThreadID != "codex-thread" || len(main.History(id.Group)) != 0 {
		t.Fatal("Codex could not resume independently of Claude")
	}
	main.Close()
	main, err = newChatState(dir)
	if err != nil {
		t.Fatal(err)
	}
	current = open(claude)
	if current.Conversation(id).ThreadID != thread {
		t.Fatal("Claude session was lost after switching back")
	}
	current.Close()
	claude.profile.scope = "claude-" + digestID("other-fixture-gateway")
	current = open(claude)
	if current.Conversation(id).ThreadID != "" {
		t.Fatal("old Claude session passed to new gateway")
	}
	current.Close()
	claude.profile.scope = "claude-" + digestID("fixture-gateway")
	current = open(claude)
	defer current.Close()
	if current.Conversation(id).ThreadID != "" {
		t.Fatal("returning to a gateway unexpectedly restored an archived session")
	}
}

func TestClaudeToolBrokerRejectsUnknownCallerAndTools(t *testing.T) {
	calls := 0
	broker := &claudeToolServer{host: "127.0.0.1:1234", key: "fixture-local", ctx: context.Background(),
		active: make(chan struct{}, 1), tools: []core.DynamicTool{claudeShellTool},
		call: func(_ context.Context, name string, args json.RawMessage) (string, error) {
			calls++
			return "synthetic tool output", nil
		}}
	request := func(auth, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://"+broker.host+"/mcp", strings.NewReader(body))
		req.Header.Set("Authorization", auth)
		res := httptest.NewRecorder()
		broker.ServeHTTP(res, req)
		return res
	}
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	if request("", list).Code != http.StatusForbidden || !strings.Contains(request("Bearer fixture-local", list).Body.String(), "workspace_run") {
		t.Fatal("incorrect authentication or catalog")
	}
	for _, name := range []string{"unknown", "workspace_run"} {
		response := request("Bearer fixture-local", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"`+name+`","arguments":{"command":"Get-Location"}}}`)
		if response.Code != http.StatusOK {
			t.Fatal("invalid tool protocol status")
		}
	}
	if calls != 1 {
		t.Fatalf("expected one authorized call, got %d", calls)
	}
}

func TestClaudeReplyMustMatchExpectedSession(t *testing.T) {
	id := uuid.NewString()
	success := `{"type":"result","subtype":"success","session_id":"` + id + `","result":"done"}`
	reply, err := readClaudeReply(strings.NewReader(success), id, nil)
	if err != nil || reply.Result != "done" {
		t.Fatalf("valid stream rejected: %v", err)
	}
	for _, stream := range []string{success + "\n" + success, strings.Replace(success, id, uuid.NewString(), 1),
		`{"type":"system","subtype":"model_refusal_fallback"}` + "\n" + success} {
		if _, err := readClaudeReply(strings.NewReader(stream), id, nil); err == nil {
			t.Error("invalid stream was accepted")
		}
	}
}
