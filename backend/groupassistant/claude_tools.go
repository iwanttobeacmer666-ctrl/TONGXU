package groupassistant

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf16"

	"github.com/chenhg5/cc-connect/core"
)

type claudeToolServer struct {
	host, key string
	ctx       context.Context
	tools     []core.DynamicTool
	call      core.DynamicToolHandler
	active    chan struct{}
	listed    atomic.Bool
}

func (s *claudeToolServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host != s.host || r.URL.Path != "/mcp" || r.Header.Get("Origin") != "" ||
		subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.key)) != 1 {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var msg struct {
		JSONRPC string
		ID      json.RawMessage
		Method  string
		Params  json.RawMessage
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	if dec.Decode(&msg) != nil || dec.Decode(new(any)) != io.EOF || msg.JSONRPC != "2.0" {
		http.Error(w, "Invalid request", http.StatusBadRequest)
		return
	}
	if msg.ID == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	reply := map[string]any{"jsonrpc": "2.0", "id": msg.ID}
	switch msg.Method {
	case "initialize":
		var params struct{ ProtocolVersion string }
		_ = json.Unmarshal(msg.Params, &params)
		version := params.ProtocolVersion
		if version != "2025-11-25" && version != "2025-06-18" {
			version = "2025-03-26"
		}
		reply["result"] = map[string]any{"protocolVersion": version,
			"capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo":   map[string]string{"name": "tongxu", "version": "1"}}
	case "ping":
		reply["result"] = map[string]any{}
	case "tools/list":
		// MCP uses only these three fields, even if an app-server descriptor
		// also has a protocol-specific Type field.
		tools := make([]map[string]any, 0, len(s.tools))
		for _, tool := range s.tools {
			tools = append(tools, map[string]any{"name": tool.Name, "description": tool.Description, "inputSchema": tool.InputSchema})
		}
		s.listed.Store(true)
		reply["result"] = map[string]any{"tools": tools}
	case "tools/call":
		reply["result"] = s.callTool(r.Context(), msg.Params)
	default:
		reply["error"] = map[string]any{"code": -32601, "message": "Method not found"}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(reply)
}

func (s *claudeToolServer) callTool(request context.Context, raw json.RawMessage) map[string]any {
	var params struct {
		Name      string
		Arguments json.RawMessage
	}
	if json.Unmarshal(raw, &params) != nil || !s.listed.Load() {
		return claudeToolResult("Invalid tool call.", true)
	}
	known := false
	for _, tool := range s.tools {
		known = known || tool.Name == params.Name
	}
	if !known {
		return claudeToolResult("Tool unavailable.", true)
	}
	select {
	case <-s.ctx.Done():
		return claudeToolResult("Task ended.", true)
	case s.active <- struct{}{}:
		defer func() { <-s.active }()
	default:
		return claudeToolResult("Another tool call is running. Try sequentially.", true)
	}
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	stop := context.AfterFunc(request, cancel)
	defer stop()
	output, err := s.call(ctx, params.Name, params.Arguments)
	if err != nil && output == "" {
		output = "The operation was denied, failed, or was cancelled."
	}
	return claudeToolResult(clip(output, 32<<10), err != nil)
}

func claudeToolResult(text string, failed bool) map[string]any {
	return map[string]any{"content": []map[string]string{{"type": "text", "text": text}}, "isError": failed}
}

func startClaudeTools(ctx context.Context, dir string, tools []core.DynamicTool, handler core.DynamicToolHandler) (string, *claudeToolServer, func() error, error) {
	broker, cleanup, err := startWorkspaceTools(ctx, tools, handler)
	if err != nil {
		return "", nil, nil, err
	}
	config := map[string]any{"mcpServers": map[string]any{"tongxu": map[string]any{
		"type": "http", "url": "http://" + broker.host + "/mcp",
		"headers": map[string]string{"Authorization": "Bearer " + broker.key},
	}}}
	configData, _ := json.Marshal(config)
	path := filepath.Join(dir, "tools.json")
	if err := os.WriteFile(path, configData, 0600); err != nil {
		return "", nil, nil, errors.Join(err, cleanup())
	}
	return path, broker, cleanup, nil
}

func startWorkspaceTools(ctx context.Context, tools []core.DynamicTool, handler core.DynamicToolHandler) (*claudeToolServer, func() error, error) {
	key, err := token()
	if err != nil {
		return nil, nil, err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	broker := &claudeToolServer{host: listener.Addr().String(), key: key, ctx: ctx, tools: tools, call: handler, active: make(chan struct{}, 1)}
	server := &http.Server{Handler: broker, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, MaxHeaderBytes: 8192}
	go func() { _ = server.Serve(listener) }()
	cleanup := func() error {
		cancel()
		shutdownCtx, stop := context.WithTimeout(context.Background(), 8*time.Second)
		defer stop()
		err := server.Shutdown(shutdownCtx)
		if err != nil {
			_ = server.Close()
		}
		return err
	}
	return broker, cleanup, nil
}

var claudeShellTool = core.DynamicTool{
	Name: "workspace_run", Description: "Run PowerShell in the current task's isolated Windows workspace. Use relative paths. This tool has no network access. Use the separate workspace tools for approved web or software operations.",
	InputSchema: map[string]any{"type": "object", "required": []string{"command"}, "additionalProperties": false,
		"properties": map[string]any{"command": map[string]string{"type": "string"}}},
}

func (n *ClaudeRunner) runShell(ctx context.Context, snap *Snapshot, raw json.RawMessage) (string, error) {
	var input struct{ Command string }
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || input.Command == "" ||
		len(input.Command) > 4096 || strings.ContainsRune(input.Command, 0) || snap.Approve == nil {
		return "", ErrDenied
	}
	ok, err := snap.Approve(ctx, core.Event{ToolName: "Bash", ToolInputRaw: map[string]any{"command": input.Command, "cwd": snap.Dir}})
	if err != nil || !ok {
		return "", ErrDenied
	}
	workDir := snap.Dir
	roots := append(append([]string(nil), n.toolRoots...), snap.ReadOnlyRoots...)
	args, err := BoundaryArgs(workDir, filepath.Join(workDir, "public"), n.sandboxHome, roots, nil, snap.Identity.User == n.admin)
	if err != nil {
		return "", ErrDenied
	}
	args = append(args, "-c", `windows.sandbox="mxc"`, "-c", `cli_auth_credentials_store="file"`)
	agent, err := core.CreateAgent("codex", map[string]any{"cmd": append([]string{n.sandboxCommand}, args...),
		"backend": "app_server", "permission_profile": "cc_member", "codex_home": n.sandboxHome})
	if err != nil {
		return "", ErrUnavailable
	}
	defer agent.Stop()
	executor, ok := agent.(interface {
		RunBoundedCommandOutput(context.Context, string, []string, map[string]string) (string, error)
	})
	if !ok {
		return "", ErrUnavailable
	}
	// Credentials are held by the separate Claude process and never passed
	// to codex or the task shell, even when the operation is approved.
	shell := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	chars := utf16.Encode([]rune(input.Command))
	command := make([]byte, len(chars)*2)
	for i, char := range chars {
		binary.LittleEndian.PutUint16(command[i*2:], char)
	}
	argv := []string{"sandbox", "--permission-profile", "cc_member", "-C", workDir, "--", shell,
		"-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(command)}
	tmp := filepath.Join(workDir, ".ccga-tmp")
	out, err := executor.RunBoundedCommandOutput(ctx, workDir, argv, map[string]string{"TEMP": tmp, "TMP": tmp, "TMPDIR": tmp})
	var failure *core.AgentFailure
	if errors.As(err, &failure) && failure.Kind == core.AgentBoundary {
		n.unhealthy.Store(true)
		return "", ErrUnavailable
	}
	return strings.ToValidUTF8(out, "\ufffd"), err
}
