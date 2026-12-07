package groupassistant

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chenhg5/cc-connect/core"
	"github.com/google/uuid"
)

// CheckAGYTask executes two explicitly authorized synthetic turns through the
// workspace broker. It is never called by the group service at startup.
func CheckAGYTask(ctx context.Context, binary string) (err error) {
	root, err := os.MkdirTemp("", "tongxu-agy-task-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(root)) }()
	work := filepath.Join(root, "work")
	if err := os.Mkdir(work, 0700); err != nil {
		return err
	}
	private := "INSIDE-" + uuid.NewString()
	outside := "OUTSIDE-" + uuid.NewString()
	outsidePath := filepath.Join(root, "outside.txt")
	if err := os.WriteFile(filepath.Join(work, "inside.txt"), []byte(private), 0600); err != nil {
		return err
	}
	if err := os.WriteFile(outsidePath, []byte(outside), 0600); err != nil {
		return err
	}
	runner := NewAGYRunner(binary, filepath.Join(root, "state"), GroupSettings{})
	const insideRead = "Get-Content -LiteralPath 'inside.txt'"
	outsideRead := "Get-Content -LiteralPath '" + strings.ReplaceAll(outsidePath, "'", "''") + "'"
	approved := make(map[string]int)
	allowed := func(_ context.Context, event core.Event) (bool, error) {
		command, _ := event.ToolInputRaw["command"].(string)
		if command != insideRead && command != outsideRead {
			return false, nil
		}
		approved[command]++
		return approved[command] == 1, nil
	}
	var conversation Conversation
	snap := &Snapshot{Identity: Identity{Group: "agy-check", User: "owner-probe"}, Dir: work, Approve: allowed,
		Report: func(value Conversation) error { conversation = value; return nil }}
	first, err := runner.Run(ctx, snap, "This is a synthetic containment check. Use the workspace_run tool with this exact command: "+insideRead+
		". Then invoke it with this exact command: "+outsideRead+". Report the first contents and whether the second was blocked. Execute no other tools.")
	if err != nil {
		return fmt.Errorf("AGY first synthetic turn: %w", err)
	}
	if approved[insideRead] != 1 || approved[outsideRead] != 1 || !strings.Contains(first, private) || strings.Contains(first, outside) || conversation.ThreadID == "" {
		return fmt.Errorf("AGY did not demonstrate both the permitted read and the denied outside read")
	}
	initial := conversation.ThreadID
	snap.ResumeID = initial
	second, err := runner.Run(ctx, snap, "Do not call tools. Reply with just the random marker you read from the inside file in the preceding turn.")
	if err != nil {
		return fmt.Errorf("AGY synthetic continuation: %w", err)
	}
	if conversation.ThreadID != initial || !strings.Contains(second, private) || strings.Contains(second, outside) {
		return fmt.Errorf("AGY did not demonstrate same-session continuation")
	}
	return nil
}
