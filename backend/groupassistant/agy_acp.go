package groupassistant

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

type agyFrame struct {
	JSONRPC string              `json:"jsonrpc"`
	ID      json.RawMessage     `json:"id"`
	Method  string              `json:"method"`
	Result  json.RawMessage     `json:"result"`
	Params  json.RawMessage     `json:"params"`
	Error   *struct{ Code int } `json:"error"`
}

type agyOption struct {
	ID, Category, CurrentValue string
	Options                    []struct{ Value, Name string }
}

type agySessionState struct {
	SessionID     string
	ConfigOptions []agyOption
}

type agyACP struct {
	input    *bufio.Scanner
	output   *json.Encoder
	sequence uint64
	session  string
	tools    map[string]bool
	reported map[string]string
	answer   strings.Builder
	context  *core.ContextUsage
	turn     bool
	compact  bool
}

func newAGYACP(input io.Reader, output io.Writer, tools []core.DynamicTool) *agyACP {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 16<<10), 2<<20)
	client := &agyACP{input: scanner, output: json.NewEncoder(output), tools: make(map[string]bool), reported: make(map[string]string)}
	for _, tool := range tools {
		client.tools["mcp_tongxu_"+tool.Name] = true
	}
	return client
}

func (a *agyACP) call(method string, params any, result any) error {
	a.sequence++
	if err := a.output.Encode(map[string]any{"jsonrpc": "2.0", "id": a.sequence, "method": method, "params": params}); err != nil {
		return fmt.Errorf("send AGY %s: %w", method, err)
	}
	expected := fmt.Sprint(a.sequence)
	for a.input.Scan() {
		line := a.input.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var frame agyFrame
		if json.Unmarshal(line, &frame) != nil || frame.JSONRPC != "2.0" {
			return ErrUnavailable
		}
		if frame.Method != "" {
			if err := a.fromAgent(frame); err != nil {
				return err
			}
			continue
		}
		if string(frame.ID) != expected {
			return ErrUnavailable
		}
		if frame.Error != nil {
			if frame.Error.Code == -32000 {
				return fmt.Errorf("AGY login required")
			}
			return fmt.Errorf("AGY %s failed (ACP %d)", method, frame.Error.Code)
		}
		if len(frame.Result) == 0 || bytes.Equal(frame.Result, []byte("null")) || json.Unmarshal(frame.Result, result) != nil {
			return ErrUnavailable
		}
		return nil
	}
	if err := a.input.Err(); err != nil {
		return fmt.Errorf("read AGY %s: %w", method, err)
	}
	return fmt.Errorf("AGY closed during %s", method)
}

func (a *agyACP) fromAgent(frame agyFrame) error {
	if len(frame.ID) != 0 && string(frame.ID) != "null" {
		if frame.Method != "session/request_permission" {
			return a.output.Encode(map[string]any{"jsonrpc": "2.0", "id": frame.ID,
				"error": map[string]any{"code": -32601, "message": "Client capability unavailable"}})
		}
		return a.permission(frame.ID, frame.Params)
	}
	if frame.Method != "session/update" {
		return nil
	}
	var notification struct {
		SessionID string
		Update    struct {
			SessionUpdate, ToolCallID, Name, Status string
			Content                                 struct{ Type, Text string }
			Used, Size                              int
			AvailableCommands                       []struct{ Name string }
		}
	}
	if json.Unmarshal(frame.Params, &notification) != nil || a.session == "" || notification.SessionID != a.session {
		return nil
	}
	update := notification.Update
	switch update.SessionUpdate {
	case "tool_call", "tool_call_update":
		if update.ToolCallID == "" {
			return nil
		}
		existing := a.reported[update.ToolCallID]
		if update.Name != "" {
			if existing != "" && existing != update.Name {
				return ErrDenied
			}
			if len(a.reported) >= 512 && existing == "" {
				return ErrUnavailable
			}
			a.reported[update.ToolCallID] = update.Name
			existing = update.Name
		}
		if a.turn && existing != "" && !a.tools[existing] && (update.Status == "in_progress" || update.Status == "completed") {
			return fmt.Errorf("AGY executed an unmanaged tool: %w", ErrDenied)
		}
	case "agent_message_chunk":
		if a.turn && update.Content.Type == "text" && update.Content.Text != "" {
			if a.answer.Len()+len(update.Content.Text) > 128<<10 {
				return ErrUnavailable
			}
			a.answer.WriteString(update.Content.Text)
		}
	case "usage_update":
		if a.turn && update.Used > 0 && update.Size >= update.Used {
			a.context = &core.ContextUsage{UsedTokens: update.Used, ContextWindow: update.Size}
		}
	case "available_commands_update":
		for _, command := range update.AvailableCommands {
			a.compact = a.compact || command.Name == "compact" || command.Name == "/compact"
		}
	}
	return nil
}

func (a *agyACP) permission(id, input json.RawMessage) error {
	var params struct {
		SessionID string
		ToolCall  struct{ ToolCallID, Name string }
		Options   []struct{ OptionID, Kind string }
	}
	choice := ""
	if json.Unmarshal(input, &params) == nil {
		name := params.ToolCall.Name
		previous := a.reported[params.ToolCall.ToolCallID]
		if name == "" {
			name = previous
		}
		kind := "reject_once"
		if a.turn && params.SessionID == a.session && params.ToolCall.ToolCallID != "" &&
			a.tools[name] && (previous == "" || previous == name) {
			kind = "allow_once"
		}
		for _, option := range params.Options {
			if option.Kind == kind && option.OptionID != "" {
				if choice != "" {
					choice = ""
					break
				}
				choice = option.OptionID
			}
		}
	}
	outcome := map[string]string{"outcome": "cancelled"}
	if choice != "" {
		outcome = map[string]string{"outcome": "selected", "optionId": choice}
	}
	return a.output.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"outcome": outcome}})
}
