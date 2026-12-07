package groupassistant

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/chenhg5/cc-connect/agent/codex"
	"github.com/chenhg5/cc-connect/core"
	"github.com/google/uuid"
)

type AGYRunner struct {
	command, stateDir string
	defaults          GroupSettings
	worker            os.FileInfo
	unhealthy         atomic.Bool
}

func NewAGYRunner(command, stateDir string, defaults GroupSettings) *AGYRunner {
	n := &AGYRunner{command: command, stateDir: stateDir, defaults: defaults}
	n.worker, _ = os.Stat(command)
	return n
}

func (n *AGYRunner) Ready() error {
	if runtime.GOOS != "windows" || !filepath.IsAbs(n.command) || !filepath.IsAbs(n.stateDir) ||
		n.unhealthy.Load() || !unchangedCLI(n.command, n.worker) {
		return ErrUnavailable
	}
	return nil
}

func (n *AGYRunner) CheckStartup(ctx context.Context) (err error) {
	if err := n.Ready(); err != nil {
		return err
	}
	work, err := os.MkdirTemp("", "tongxu-agy-shell-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()
	out, err := runAGYWindowsShell(ctx, work, "'AGY_WORKSPACE_READY'")
	if err != nil || strings.TrimSpace(out) != "AGY_WORKSPACE_READY" {
		return fmt.Errorf("AGY Windows isolation startup check failed: %w", errors.Join(ErrUnavailable, err))
	}
	return n.withSession(ctx, Identity{Group: "agy-startup", User: "local-check"}, "", nil, nil, func(*agyACP, agySessionState) error { return nil })
}

func agyStateDirectories(state, scope string) (profile, cwd string, err error) {
	profile = filepath.Join(state, "agy-workers", scope)
	cwd = filepath.Join(profile, "cwd")
	for _, dir := range []string{cwd, filepath.Join(profile, "AppData", "Roaming"), filepath.Join(profile, "AppData", "Local"), filepath.Join(profile, ".gemini", "antigravity-cli")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return "", "", err
		}
		actual, err := filepath.EvalSymlinks(dir)
		if err != nil || !strings.EqualFold(actual, filepath.Clean(dir)) {
			return "", "", ErrDenied
		}
	}
	return profile, cwd, nil
}

func writeAGYSettings(profile string) error {
	settings := map[string]any{"allowNonWorkspaceAccess": false, "toolPermission": "request-review",
		"permissions": map[string][]string{
			"deny":  {"command(*)", "unsandboxed(*)", "read_file(*)", "write_file(*)", "read_url(*)", "execute_url(*)", "download_url(*)"},
			"allow": {"mcp(tongxu/*)"},
		}}
	path := filepath.Join(profile, ".gemini", "antigravity-cli")
	root, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	const config = "settings.json"
	if info, err := root.Lstat(config); err == nil && !info.Mode().IsRegular() {
		return ErrDenied
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	encoded, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	return root.WriteFile(config, encoded, 0600)
}

func agyProcessEnvironment(clean, scratch string) []string {
	base := codex.BoundedWorkerEnvironment(os.Environ())
	fixed := []string{"USERPROFILE=" + clean, "APPDATA=" + filepath.Join(clean, "AppData", "Roaming"),
		"LOCALAPPDATA=" + filepath.Join(clean, "AppData", "Local"), "TEMP=" + scratch, "TMP=" + scratch}
	for _, entry := range base {
		key, _, _ := strings.Cut(strings.ToUpper(entry), "=")
		switch key {
		case "SYSTEMROOT", "SYSTEMDRIVE", "WINDIR", "PATH", "PATHEXT", "COMSPEC":
			fixed = append(fixed, entry)
		}
	}
	return fixed
}

func (n *AGYRunner) withSession(ctx context.Context, id Identity, resume string, tools []core.DynamicTool, handler core.DynamicToolHandler,
	use func(*agyACP, agySessionState) error) (err error) {
	if err := n.Ready(); err != nil {
		return err
	}
	if !validIdentity(id) {
		return ErrDenied
	}
	if resume != "" {
		if parsed, err := uuid.Parse(resume); err != nil || parsed.String() != resume {
			return ErrDenied
		}
	}
	profile, cwd, err := agyStateDirectories(n.stateDir, digestID(id.Group+"\x00"+id.User))
	if err != nil {
		return err
	}
	if err := writeAGYSettings(profile); err != nil {
		return err
	}
	scratch, err := os.MkdirTemp(profile, "turn-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(scratch)) }()
	servers := make([]any, 0, 1)
	var broker *claudeToolServer
	if len(tools) != 0 && handler != nil {
		var cleanup func() error
		broker, cleanup, err = startWorkspaceTools(ctx, tools, handler)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, cleanup()) }()
		relay, err := os.Executable()
		if err != nil {
			return err
		}
		servers = append(servers, map[string]any{"name": "tongxu", "command": relay,
			"args": []string{"-agy-tool-relay"}, "env": []map[string]string{
				{"name": AGYToolHostEnv, "value": broker.host}, {"name": AGYToolKeyEnv, "value": broker.key},
			}})
	}
	cmd := exec.CommandContext(ctx, n.command, "acp", "--stdio", "--sandbox", "--disable-telemetry",
		"--include-default-customizations=false", "--log-file", filepath.Join(scratch, "acp.log"))
	cmd.Dir, cmd.Env, cmd.Stderr = cwd, agyProcessEnvironment(profile, scratch), io.Discard
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer stdout.Close()
	stop, err := codex.StartBoundedWorker(cmd)
	if err != nil {
		return err
	}
	defer func() {
		if failure := stop(); failure != nil {
			n.unhealthy.Store(true)
			err = errors.Join(err, failure)
		}
		_ = cmd.Wait()
	}()
	client := newAGYACP(stdout, stdin, tools)
	var hello struct {
		ProtocolVersion   int
		AgentInfo         struct{ Name string }
		AgentCapabilities struct {
			SessionCapabilities struct{ Resume json.RawMessage }
		}
	}
	if err := client.call("initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}}, &hello); err != nil {
		return err
	}
	if hello.ProtocolVersion != 1 || hello.AgentInfo.Name != "Antigravity ACP Server" ||
		len(hello.AgentCapabilities.SessionCapabilities.Resume) == 0 || string(hello.AgentCapabilities.SessionCapabilities.Resume) == "null" {
		return ErrUnavailable
	}
	params := map[string]any{"cwd": cwd, "mcpServers": servers}
	var session agySessionState
	if resume != "" {
		params["sessionId"] = resume
		client.session = resume
		if err := client.call("session/resume", params, &session); err != nil {
			return err
		}
		if session.SessionID != "" && session.SessionID != resume {
			return ErrDenied
		}
		session.SessionID = resume
	} else if err := client.call("session/new", params, &session); err != nil {
		return err
	}
	parsed, err := uuid.Parse(session.SessionID)
	if err != nil || parsed.String() != session.SessionID {
		return ErrUnavailable
	}
	client.session = session.SessionID
	if broker != nil && !broker.listed.Load() {
		return fmt.Errorf("AGY did not initialize the workspace tool broker")
	}
	if err = use(client, session); err != nil && errors.Is(err, ErrDenied) {
		n.unhealthy.Store(true)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (n *AGYRunner) Run(ctx context.Context, snap *Snapshot, prompt string) (string, error) {
	if snap.Approve == nil {
		return "", ErrUnavailable
	}
	tools := append([]core.DynamicTool{claudeShellTool}, snap.DynamicTools...)
	handle := func(ctx context.Context, name string, input json.RawMessage) (string, error) {
		if name == claudeShellTool.Name {
			var value struct{ Command string }
			decoder := json.NewDecoder(strings.NewReader(string(input)))
			decoder.DisallowUnknownFields()
			if decoder.Decode(&value) != nil || decoder.Decode(new(any)) != io.EOF ||
				len(value.Command) == 0 || len(value.Command) > 4096 || strings.ContainsRune(value.Command, 0) {
				return "", ErrDenied
			}
			ok, err := snap.Approve(ctx, core.Event{ToolName: "Bash", ToolInputRaw: map[string]any{"command": value.Command, "cwd": snap.Dir}})
			if err != nil || !ok {
				return "", ErrDenied
			}
			output, err := runAGYWindowsShell(ctx, snap.Dir, value.Command)
			var failure *core.AgentFailure
			if errors.As(err, &failure) && failure.Kind == core.AgentBoundary {
				n.unhealthy.Store(true)
				return "", ErrUnavailable
			}
			return output, err
		}
		if snap.DynamicHandler == nil {
			return "", ErrDenied
		}
		return snap.DynamicHandler(ctx, name, input)
	}
	var answer string
	var completed Conversation
	err := n.withSession(ctx, snap.Identity, snap.ResumeID, tools, handle, func(c *agyACP, session agySessionState) error {
		selected, err := applyAGYSelection(c, session, snap.Settings, n.defaults)
		if err != nil {
			return err
		}
		if snap.Compact {
			if !c.compact {
				return ErrUnavailable
			}
			prompt = "/compact"
		} else {
			prompt = "You are working in Tongxu. Run all file and terminal tasks through the Tongxu workspace_run tool. " +
				"Use its relative workspace paths. Use the other Tongxu tools where they are provided.\n\n" + prompt
		}
		content := []map[string]string{{"type": "text", "text": prompt}}
		if !snap.Compact {
			for _, image := range snap.Images {
				switch image.MimeType {
				case "image/png", "image/jpeg", "image/webp", "image/gif":
					content = append(content, map[string]string{"type": "image", "mimeType": image.MimeType, "data": base64.StdEncoding.EncodeToString(image.Data)})
				}
			}
		}
		c.turn = true
		var reply struct{ StopReason string }
		if err := c.call("session/prompt", map[string]any{"sessionId": c.session, "prompt": content}, &reply); err != nil {
			return err
		}
		if reply.StopReason != "end_turn" {
			return ErrUnavailable
		}
		if n.unhealthy.Load() {
			return ErrUnavailable
		}
		answer = c.answer.String()
		if snap.Compact && !strings.Contains(strings.ToLower(answer), "conversation compacted") {
			return ErrUnavailable
		}
		completed = Conversation{Identity: snap.Identity, ThreadID: c.session, Model: selected.Model, Effort: selected.Effort,
			Context: c.context, ObservedAt: time.Now().UTC()}
		return nil
	})
	if err != nil {
		return "", err
	}
	if snap.Report != nil {
		if err := snap.Report(completed); err != nil {
			return "", err
		}
	}
	return answer, nil
}

func (n *AGYRunner) Inspect(ctx context.Context, snap *Snapshot, kind string) (result NativeInspection, err error) {
	if kind == "quota" {
		return result, n.Ready()
	}
	if kind != "models" {
		return result, ErrInvalid
	}
	err = n.withSession(ctx, snap.Identity, "", nil, nil, func(_ *agyACP, session agySessionState) error {
		var efforts []core.NativeReasoningEffort
		for _, option := range session.ConfigOptions {
			if option.Category == "thought_level" {
				result.Current.Effort = option.CurrentValue
				for _, effort := range option.Options {
					efforts = append(efforts, core.NativeReasoningEffort{ReasoningEffort: effort.Value, Description: effort.Name})
				}
			}
		}
		for _, option := range session.ConfigOptions {
			if option.Category == "model" {
				result.Current.Model = option.CurrentValue
				for _, model := range option.Options {
					result.Models = append(result.Models, core.NativeModel{ID: model.Value, Model: model.Value, DisplayName: model.Name,
						IsDefault: model.Value == option.CurrentValue, DefaultReasoningEffort: result.Current.Effort, SupportedReasoningEfforts: efforts})
				}
			}
		}
		return nil
	})
	return result, err
}

func applyAGYSelection(c *agyACP, session agySessionState, requested, defaults GroupSettings) (GroupSettings, error) {
	if requested.Model == "" {
		requested.Model = defaults.Model
	}
	if requested.Effort == "" {
		requested.Effort = defaults.Effort
	}
	var selected GroupSettings
	for _, field := range []struct {
		category string
		value    string
		target   *string
	}{{"model", requested.Model, &selected.Model}, {"thought_level", requested.Effort, &selected.Effort}} {
		for _, option := range session.ConfigOptions {
			if option.Category != field.category {
				continue
			}
			*field.target = option.CurrentValue
			if field.value == "" || field.value == option.CurrentValue {
				break
			}
			for _, entry := range option.Options {
				if field.value == entry.Value {
					var refreshed agySessionState
					if err := c.call("session/set_config_option", map[string]string{"sessionId": c.session, "configId": option.ID, "value": entry.Value}, &refreshed); err != nil {
						return selected, err
					}
					for _, actual := range refreshed.ConfigOptions {
						if actual.ID == option.ID && actual.CurrentValue == entry.Value {
							*field.target = actual.CurrentValue
						}
					}
				}
			}
			break
		}
		if field.value != "" && field.value != *field.target {
			return selected, fmt.Errorf("AGY %s option is unavailable", field.category)
		}
	}
	return selected, nil
}
