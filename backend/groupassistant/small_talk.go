package groupassistant

import (
	"context"
	"errors"
	"strings"

	"github.com/chenhg5/cc-connect/core"
	"github.com/google/uuid"
)

// DraftText performs a fresh turn with no office session, files, or tool broker.
type TextDraftRunner interface {
	DraftText(context.Context, *Snapshot, string) (string, error)
}

func (n *NativeRunner) DraftText(ctx context.Context, snap *Snapshot, prompt string) (reply string, err error) {
	if err := n.Ready(); err != nil {
		return "", err
	}
	draft := &NativeRunner{Command: n.Command, Home: n.Home, WindowsSandbox: n.WindowsSandbox, StateHome: snap.Dir}
	opts, err := draft.agentOptions(&Snapshot{Dir: snap.Dir, Identity: snap.Identity, Settings: snap.Settings})
	if err != nil {
		return "", err
	}
	delete(opts, "dynamic_tools")
	delete(opts, "dynamic_tool_handler")
	opts["native_control_only"] = true // Ephemeral thread with no dynamic tools.
	opts["cmd"] = append(opts["cmd"].([]string),
		"-c", "features.shell_tool=false", "-c", "features.apply_patch_freeform=false",
		"-c", "features.multi_agent=false", "-c", "features.hooks=false",
		"-c", "mcp_servers={}", "-c", "plugins={}", "-c", `web_search="disabled"`)
	agent, err := core.CreateAgent("codex", opts)
	if err != nil {
		return "", err
	}
	defer agent.Stop()
	session, err := startNativeSession(ctx, agent, "")
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, session.Close()) }()
	if err := session.Send(prompt, "", nil, nil); err != nil {
		return "", err
	}
	var text strings.Builder
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case event, ok := <-session.Events():
			if !ok {
				return "", ErrUnavailable
			}
			switch event.Type {
			case core.EventToolUse, core.EventPermissionRequest, core.EventUserInputRequest, core.EventError:
				return "", ErrUnavailable
			case core.EventText:
				if text.Len()+len(event.Content) > 16<<10 {
					return "", ErrUnavailable
				}
				text.WriteString(event.Content)
			case core.EventResult:
				if event.Content != "" {
					return event.Content, nil
				}
				return text.String(), nil
			}
		}
	}
}

func (n *ClaudeRunner) DraftText(ctx context.Context, snap *Snapshot, prompt string) (string, error) {
	if err := n.Ready(); err != nil {
		return "", err
	}
	result, _, err := n.run(ctx, snap, prompt, uuid.NewString(), true)
	return result.Result, err
}

func (n *AGYRunner) DraftText(ctx context.Context, snap *Snapshot, prompt string) (string, error) {
	if err := n.Ready(); err != nil {
		return "", err
	}
	draft := NewAGYRunner(n.command, snap.Dir, GroupSettings{})
	var answer string
	err := draft.withSession(ctx, snap.Identity, "", nil, nil, func(client *agyACP, session agySessionState) error {
		if _, err := applyAGYSelection(client, session, snap.Settings, GroupSettings{}); err != nil {
			return err
		}
		client.turn = true
		var reply struct{ StopReason string }
		if err := client.call("session/prompt", map[string]any{
			"sessionId": client.session, "prompt": []map[string]string{{"type": "text", "text": prompt}},
		}, &reply); err != nil {
			return err
		}
		if reply.StopReason != "end_turn" {
			return ErrUnavailable
		}
		answer = client.answer.String()
		return nil
	})
	return answer, err
}
