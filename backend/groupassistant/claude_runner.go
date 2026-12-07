package groupassistant

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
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

type ClaudeRunner struct {
	profile                           ClaudeProfile
	command, stateDir, sandboxCommand string
	sandboxHome, admin                string
	toolRoots                         []string
	verified                          bool
	unhealthy                         atomic.Bool
	worker, sandbox                   os.FileInfo
}

func NewClaudeRunner(cfg Config, profile ClaudeProfile, stateDir string, boundaryVerified bool) *ClaudeRunner {
	n := &ClaudeRunner{profile: profile, command: cfg.ClaudeCommand, stateDir: stateDir, sandboxCommand: cfg.CodexCommand,
		sandboxHome: filepath.Join(cfg.StateDir, "claude-sandbox"), admin: MemberPrincipal(cfg.Owner),
		toolRoots: cfg.ToolRoots, verified: boundaryVerified}
	n.worker, _ = os.Stat(n.command)
	n.sandbox, _ = os.Stat(n.sandboxCommand)
	return n
}

func (n *ClaudeRunner) Ready() error {
	if runtime.GOOS != "windows" || !n.verified || n.unhealthy.Load() || n.profile.scope == "" ||
		!filepath.IsAbs(n.command) || !filepath.IsAbs(n.stateDir) || !filepath.IsAbs(n.sandboxCommand) ||
		!unchangedCLI(n.command, n.worker) || !unchangedCLI(n.sandboxCommand, n.sandbox) {
		return ErrUnavailable
	}
	return nil
}

func unchangedCLI(path string, original os.FileInfo) bool {
	current, err := os.Stat(path)
	return err == nil && original != nil && os.SameFile(original, current) &&
		current.Size() == original.Size() && current.ModTime().Equal(original.ModTime())
}

func (n *ClaudeRunner) settings(selected GroupSettings) GroupSettings {
	if selected.Model == "" {
		selected.Model = n.profile.Model
		if selected.Effort == "" {
			selected.Effort = n.profile.EffortLevel
		}
	}
	return selected
}

func (n *ClaudeRunner) Inspect(_ context.Context, snap *Snapshot, kind string) (NativeInspection, error) {
	if err := n.Ready(); err != nil {
		return NativeInspection{}, err
	}
	if kind == "quota" {
		return NativeInspection{}, nil
	}
	return NativeInspection{Models: n.profile.models(), Current: n.settings(snap.Settings)}, nil
}

func (n *ClaudeRunner) executionFailed(err error) error {
	if err != nil {
		n.unhealthy.Store(true)
		return &core.AgentFailure{Kind: core.AgentBoundary, Cause: ErrUnavailable}
	}
	return nil
}

func (n *ClaudeRunner) Run(ctx context.Context, snap *Snapshot, prompt string) (string, error) {
	if err := n.Ready(); err != nil {
		return "", err
	}
	if snap.Compact {
		return "", ErrUnavailable
	}
	thread := snap.ResumeID
	if thread == "" {
		thread = uuid.NewString()
	} else if parsed, err := uuid.Parse(thread); err != nil || parsed.String() != thread {
		return "", ErrDenied
	}
	result, settings, err := n.run(ctx, snap, prompt, thread, false)
	if err != nil {
		return "", err
	}
	if snap.Report != nil {
		value := Conversation{Identity: snap.Identity, ThreadID: thread, Model: settings.Model, Effort: settings.Effort}
		if result.Model != "" {
			value.Model = result.Model
		}
		window := result.ModelUsage[value.Model].ContextWindow
		if window > 0 && result.contextTokens > 0 {
			value.Context = &core.ContextUsage{ContextWindow: window, UsedTokens: result.contextTokens}
			value.ObservedAt = time.Now().UTC()
		}
		if err = snap.Report(value); err != nil {
			return "", err
		}
	}
	return result.Result, nil
}

func (n *ClaudeRunner) run(ctx context.Context, snap *Snapshot, prompt, thread string, textOnly bool) (result claudeReply, selected GroupSettings, err error) {
	selected = n.settings(snap.Settings)
	work := filepath.Join(n.stateDir, "cwd")
	for _, dir := range []string{work, n.sandboxHome} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return result, selected, ErrUnavailable
		}
	}
	runtimeRoot := n.stateDir
	if textOnly {
		work, runtimeRoot = snap.Dir, snap.Dir
	}
	runtimeDir, err := os.MkdirTemp(runtimeRoot, "turn-")
	if err != nil {
		return result, selected, ErrUnavailable
	}
	defer func() { err = errors.Join(err, n.executionFailed(os.RemoveAll(runtimeDir))) }()
	tools := snap.DynamicTools
	if snap.Approve != nil {
		tools = append([]core.DynamicTool{claudeShellTool}, tools...)
	}
	mcp := `{"mcpServers":{}}`
	var broker *claudeToolServer
	if !textOnly {
		var cleanup func() error
		mcp, broker, cleanup, err = startClaudeTools(ctx, runtimeDir, tools, func(ctx context.Context, name string, raw json.RawMessage) (string, error) {
			if name == claudeShellTool.Name {
				return n.runShell(ctx, snap, raw)
			}
			if snap.DynamicHandler == nil {
				return "", ErrDenied
			}
			return snap.DynamicHandler(ctx, name, raw)
		})
		if err != nil {
			return result, selected, ErrUnavailable
		}
		defer func() { err = errors.Join(err, n.executionFailed(cleanup())) }()
	}
	allowed := make([]string, 0, len(tools))
	for _, tool := range tools {
		allowed = append(allowed, "mcp__tongxu__"+tool.Name)
	}
	args := []string{"--print", "--restricted", "--strict-mcp-config", "--mcp-config", mcp,
		"--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--tools", "",
		"--no-chrome", "--permission-mode", "dontAsk", "--permission-prompts", "none", "--allowedTools", strings.Join(allowed, ",")}
	if textOnly {
		args = append(args, "--no-session-persistence")
	}
	if snap.ResumeID == "" {
		args = append(args, "--session-id", thread)
	} else if n.profile.accountDir != "" {
		project, err := claudeAccountProject(n.profile.accountDir, n.stateDir)
		if err != nil {
			return result, selected, ErrUnavailable
		}
		transcript := filepath.Join(project, thread+".jsonl")
		info, err := os.Lstat(transcript)
		if err != nil || !info.Mode().IsRegular() {
			return result, selected, ErrUnavailable
		}
		args = append(args, "--resume", transcript)
	} else {
		args = append(args, "--resume", thread)
	}
	args = append(args, "--settings", `{"claudeMdExcludes":["**/CLAUDE.md","**/CLAUDE.local.md","**/.claude/rules/**"],"pluginConfigs":{"cc-plugin-agents-md@builtin":{"options":{"instructionFiles":"managed-only"}}}}`)
	if selected.Model != "" {
		args = append(args, "--model", selected.Model)
	}
	if selected.Effort != "" {
		args = append(args, "--effort", selected.Effort)
	}
	if snap.Approve != nil {
		prompt = "You are running Claude Code for Tongxu. Use mcp__tongxu__workspace_run for filesystem and PowerShell work. " +
			"Use only the current task workspace through that tool. Use the provided workspace tools for separately authorized downloads and software.\n\n" + prompt
	}
	input, err := claudeInput(prompt, snap.Images)
	if err != nil {
		return result, selected, ErrInvalid
	}
	cmd := exec.CommandContext(ctx, n.command, args...)
	cmd.Dir = work
	cmd.Env = n.environment(runtimeDir)
	cmd.Stdin = bytes.NewReader(input)
	cmd.Stderr = io.Discard
	out, err := cmd.StdoutPipe()
	if err != nil {
		return result, selected, ErrUnavailable
	}
	stop, err := codex.StartBoundedWorker(cmd)
	if err != nil {
		return result, selected, n.executionFailed(err)
	}
	defer func() { err = errors.Join(err, n.executionFailed(stop())) }()
	result, readErr := readClaudeReply(out, thread, snap.Progress)
	if readErr != nil {
		readErr = errors.Join(readErr, n.executionFailed(stop()))
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return result, selected, ctx.Err()
	}
	if readErr != nil {
		return result, selected, readErr
	}
	if waitErr != nil || (broker != nil && !broker.listed.Load()) || n.unhealthy.Load() {
		return result, selected, ErrUnavailable
	}
	return result, selected, nil
}

func (n *ClaudeRunner) environment(runtimeDir string) []string {
	base := codex.BoundedWorkerEnvironment(os.Environ())
	fixed := map[string]string{"CLAUDE_CONFIG_DIR": n.stateDir, "TEMP": runtimeDir, "TMP": runtimeDir, "TMPDIR": runtimeDir,
		"CLAUDE_CODE_DISABLE_AUTO_MEMORY": "1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
		"DISABLE_UPDATES": "1", "ENABLE_TOOL_SEARCH": "false", "NO_PROXY": "127.0.0.1,localhost"}
	if n.profile.accountDir != "" {
		fixed["CLAUDE_CONFIG_DIR"] = n.profile.accountDir
		fixed["CLAUDE_CODE_PROJECT_DIR_NAME"] = claudeAccountProjectName(n.stateDir)
	}
	for key, value := range n.profile.Env {
		fixed[key] = value
	}
	for _, entry := range base {
		key, value, ok := strings.Cut(entry, "=")
		key = strings.ToUpper(key)
		if _, exists := fixed[key]; ok && !exists {
			fixed[key] = value
		}
	}
	env := make([]string, 0, len(fixed))
	for key, value := range fixed {
		env = append(env, key+"="+value)
	}
	return env
}

func claudeInput(prompt string, images []core.ImageAttachment) ([]byte, error) {
	content := []any{map[string]string{"type": "text", "text": prompt}}
	for _, image := range images {
		switch image.MimeType {
		case "image/png", "image/jpeg", "image/webp", "image/gif":
			content = append(content, map[string]any{"type": "image", "source": map[string]string{
				"type": "base64", "media_type": image.MimeType, "data": base64.StdEncoding.EncodeToString(image.Data),
			}})
		}
	}
	var b bytes.Buffer
	err := json.NewEncoder(&b).Encode(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": content}})
	return b.Bytes(), err
}

type claudeReply struct {
	Type, Subtype, Result, Model string
	SessionID                    string `json:"session_id"`
	IsError                      bool   `json:"is_error"`
	ModelUsage                   map[string]struct{ ContextWindow int }
	Message                      struct {
		Model   string
		Content []struct{ Type, Name string }
		Usage   struct {
			Input         int `json:"input_tokens"`
			Output        int `json:"output_tokens"`
			CacheCreation int `json:"cache_creation_input_tokens"`
			CacheRead     int `json:"cache_read_input_tokens"`
		}
	}
	contextTokens int
}

func readClaudeReply(out io.Reader, thread string, progress func(core.Event)) (claudeReply, error) {
	scan := bufio.NewScanner(out)
	scan.Buffer(make([]byte, 64<<10), 8<<20)
	var result claudeReply
	var model string
	var used int
	for scan.Scan() {
		var event claudeReply
		if json.Unmarshal(scan.Bytes(), &event) != nil || event.SessionID != "" && event.SessionID != thread {
			return claudeReply{}, ErrUnavailable
		}
		switch event.Type {
		case "system":
			if event.Subtype == "model_refusal_fallback" {
				return claudeReply{}, ErrUnavailable
			}
			if event.Subtype == "init" && event.Model != "" {
				model = event.Model
			}
		case "assistant":
			if event.Message.Model != "" && !strings.HasPrefix(event.Message.Model, "<") {
				model = event.Message.Model
				u := event.Message.Usage
				used = u.Input + u.Output + u.CacheCreation + u.CacheRead
			}
			if progress != nil {
				for _, block := range event.Message.Content {
					if block.Type == "tool_use" {
						progress(core.Event{Type: core.EventToolUse, ToolName: safeLabel(block.Name)})
					}
				}
			}
		case "result":
			if event.Subtype == "compact" || event.Subtype == "compaction" {
				continue
			}
			if result.Type != "" || event.Subtype != "success" || event.IsError || event.SessionID != thread {
				return claudeReply{}, ErrUnavailable
			}
			result = event
		}
	}
	if scan.Err() != nil || result.Type == "" {
		return claudeReply{}, ErrUnavailable
	}
	result.Result = clip(result.Result, 128<<10)
	result.Model, result.contextTokens = model, used
	return result, nil
}
