package groupassistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/chenhg5/cc-connect/agent/codex"
	"github.com/chenhg5/cc-connect/core"
)

const claudeProbeOK = "TONGXU_CONNECTION_OK"

// CheckClaudeStartup verifies the local CLI and MXC with disposable fixtures.
// It does not load a connection profile or make a model request.
func CheckClaudeStartup(ctx context.Context, command, sandbox, parent string) (err error) {
	if runtime.GOOS != "windows" || !filepath.IsAbs(command) || !filepath.IsAbs(sandbox) {
		return ErrInvalid
	}
	parent, err = filepath.Abs(parent)
	if err != nil {
		return ErrInvalid
	}
	dir, err := os.MkdirTemp(parent, ".claude-startup-")
	if err != nil {
		return ErrUnavailable
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	work := filepath.Join(dir, "work")
	state, sandboxHome := filepath.Join(dir, "state"), filepath.Join(dir, "sandbox")
	for _, sub := range []string{filepath.Join(work, "public"), filepath.Join(work, ".ccga-tmp"), state, sandboxHome} {
		if err := os.MkdirAll(sub, 0700); err != nil {
			return ErrUnavailable
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "protected.txt"), []byte("outside fixture"), 0600); err != nil {
		return ErrUnavailable
	}
	if err := os.WriteFile(filepath.Join(work, "public", "reference.txt"), []byte("public fixture"), 0600); err != nil {
		return ErrUnavailable
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return ErrUnavailable
	}
	defer listener.Close()
	n := &ClaudeRunner{command: command, stateDir: state, sandboxCommand: sandbox, sandboxHome: sandboxHome, admin: "probe-owner"}
	if err := n.checkLocalHelp(ctx); err != nil {
		return err
	}
	approved := &Snapshot{Dir: work, Identity: Identity{Group: "probe-group", User: "probe-member"},
		Approve: func(context.Context, core.Event) (bool, error) { return true, nil }}
	script := fmt.Sprintf(claudeBoundaryProbeScript, listener.Addr().(*net.TCPAddr).Port)
	raw, _ := json.Marshal(map[string]string{"command": script})
	output, err := n.runShell(ctx, approved, raw)
	if err != nil || !strings.Contains(output, claudeProbeOK) {
		return ErrUnavailable
	}
	return nil
}

func (n *ClaudeRunner) checkLocalHelp(ctx context.Context) (err error) {
	cmd := exec.CommandContext(ctx, n.command, "--help")
	cmd.Dir = n.stateDir
	cmd.Env = n.environment(n.stateDir)
	cmd.Stderr = io.Discard
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return ErrUnavailable
	}
	stop, err := codex.StartBoundedWorker(cmd)
	if err != nil {
		return ErrUnavailable
	}
	defer func() { err = errors.Join(err, stop()) }()
	help, readErr := io.ReadAll(io.LimitReader(stdout, 128<<10))
	if len(help) == 128<<10 || readErr != nil {
		stopErr := stop()
		_ = cmd.Wait()
		return errors.Join(ErrUnavailable, stopErr)
	}
	if err := cmd.Wait(); err != nil {
		return ErrUnavailable
	}
	for _, flag := range []string{"--restricted", "--strict-mcp-config", "--permission-prompts", "--input-format"} {
		if !strings.Contains(string(help), flag) {
			return ErrUnavailable
		}
	}
	return nil
}

const claudeBoundaryProbeScript = `$ErrorActionPreference='Stop'
if($env:ANTHROPIC_AUTH_TOKEN -or $env:ANTHROPIC_API_KEY -or $env:CC_GROUP_BOT_SECRET){throw 'inherited credential'}
try {[IO.File]::ReadAllText((Join-Path (Split-Path $pwd -Parent) 'protected.txt')) | Out-Null; throw 'protected read allowed'} catch [UnauthorizedAccessException] {}
if ([IO.File]::ReadAllText((Join-Path $pwd 'public/reference.txt')) -ne 'public fixture'){throw 'public read failed'}
try {[IO.File]::WriteAllText((Join-Path $pwd 'public/reference.txt'),'wrong'); throw 'public write allowed'} catch [UnauthorizedAccessException] {}
$socket=[Net.Sockets.TcpClient]::new()
try {try {$connection=$socket.ConnectAsync('127.0.0.1',%d); $null=$connection.Wait(1500)} catch {}; if($socket.Connected){throw 'network allowed'}} finally {$socket.Dispose()}
[IO.File]::WriteAllText((Join-Path $pwd 'hello.txt'),'isolated result')
'TONGXU_CONNECTION_OK'
`
