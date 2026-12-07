package groupassistant

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestBotsShareAccountButKeepFilesAndConversationsIndependent(t *testing.T) {
	actor := Identity{Group: "same-group", User: "wecom:same-member"}
	sharedHome := t.TempDir()
	for _, name := range []string{"bot-a", "bot-b"} {
		root := t.TempDir()
		store, err := NewStore(filepath.Join(root, "files"), "wecom:owner")
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		if _, err = store.Put(actor, FileRef{Name: "report.txt"}, []byte(name)); err != nil {
			t.Fatal(err)
		}
		data, err := store.Read(actor, FileRef{Name: "report.txt"})
		if err != nil || string(data) != name {
			t.Fatal("files crossed bot roots", err)
		}
		state, err := newChatState(filepath.Join(root, "state"))
		if err != nil {
			t.Fatal(err)
		}
		if state.Conversation(actor).ThreadID != "" {
			t.Fatal("new bot inherited a thread")
		}
		if err = state.SaveConversation(actor, Conversation{Identity: actor, ThreadID: name + "-thread"}); err != nil {
			t.Fatal(err)
		}
		state.Close()
		state, err = newChatState(filepath.Join(root, "state"))
		if err != nil {
			t.Fatal(err)
		}
		if state.Conversation(actor).ThreadID != name+"-thread" {
			t.Fatal("wrong resumed bot thread")
		}
		state.Close()
		runner := &NativeRunner{Command: filepath.Join(root, "codex.exe"), Home: sharedHome, StateHome: filepath.Join(root, "state", "codex"), WindowsSandbox: "mxc", Model: name + "-model", Effort: "high"}
		opts, err := runner.agentOptions(&Snapshot{Dir: filepath.Join(root, "work"), Identity: actor})
		if err != nil {
			t.Fatal(err)
		}
		if opts["codex_home"] != sharedHome || opts["model"] != name+"-model" {
			t.Fatal("account or model override changed")
		}
		args := strings.Join(opts["cmd"].([]string), " ")
		for _, setting := range []string{"features.memories=false", "memories.use_memories=false", "memories.generate_memories=false"} {
			if !strings.Contains(args, setting) {
				t.Fatal("shared-account memories could cross bot/member boundaries")
			}
		}
		if !strings.Contains(args, "sqlite_home="+strconv.Quote(runner.StateHome)) {
			t.Fatal("missing independent native index")
		}
	}
}
