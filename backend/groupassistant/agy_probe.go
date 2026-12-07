package groupassistant

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/chenhg5/cc-connect/agent/codex"
)

// CheckAGYProtocol checks the installed program with disposable state. It sends
// only initialize and does not check authentication or tool isolation.
func CheckAGYProtocol(ctx context.Context, command string) (err error) {
	if runtime.GOOS != "windows" || !filepath.IsAbs(command) || !strings.EqualFold(filepath.Ext(command), ".exe") {
		return fmt.Errorf("use the absolute path to the installed AGY executable on Windows")
	}
	if info, err := os.Stat(command); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("AGY executable is unavailable")
	}
	dir, err := os.MkdirTemp("", "tongxu-agy-probe-")
	if err != nil {
		return fmt.Errorf("create disposable AGY directory: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()

	cmd := exec.CommandContext(ctx, command, "acp", "--stdio", "--disable-telemetry",
		"--include-default-customizations=false", "--app-data-dir", "data",
		"--gemini-dir", "gemini", "--log-file", filepath.Join(dir, "acp.log"))
	cmd.Dir = dir
	cmd.Env = []string{"USERPROFILE=" + dir, "TEMP=" + dir, "TMP=" + dir}
	if systemRoot := os.Getenv("SystemRoot"); systemRoot != "" {
		cmd.Env = append(cmd.Env, "SystemRoot="+systemRoot)
	}
	cmd.Stderr = io.Discard
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("open AGY input: %w", err)
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("open AGY output: %w", err)
	}
	defer stdout.Close()
	stop, err := codex.StartBoundedWorker(cmd)
	if err != nil {
		return fmt.Errorf("start AGY probe: %w", err)
	}
	defer func() {
		err = errors.Join(err, stop())
		_ = cmd.Wait()
	}()

	err = checkAGYInitialize(stdin, stdout)
	if ctx.Err() != nil {
		return fmt.Errorf("AGY initialization: %w", ctx.Err())
	}
	return err
}

func checkAGYInitialize(stdin io.Writer, stdout io.Reader) error {
	const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientCapabilities":{}}}` + "\n"
	if _, err := io.WriteString(stdin, initialize); err != nil {
		return fmt.Errorf("send AGY initialize: %w", err)
	}

	const maxResponse = 64 << 10
	line, err := bufio.NewReaderSize(stdout, maxResponse).ReadSlice('\n')
	if err != nil {
		return fmt.Errorf("read bounded AGY initialize response: %w", err)
	}
	var response struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      int             `json:"id"`
		Method  json.RawMessage `json:"method"`
		Error   json.RawMessage `json:"error"`
		Result  struct {
			ProtocolVersion int `json:"protocolVersion"`
			AgentInfo       struct {
				Name string `json:"name"`
			} `json:"agentInfo"`
			AgentCapabilities struct {
				LoadSession bool `json:"loadSession"`
			} `json:"agentCapabilities"`
		} `json:"result"`
	}
	if json.Unmarshal(line, &response) != nil || response.JSONRPC != "2.0" || response.ID != 1 ||
		len(response.Method) != 0 || len(response.Error) != 0 ||
		response.Result.ProtocolVersion != 1 || response.Result.AgentInfo.Name != "Antigravity ACP Server" {
		return fmt.Errorf("AGY did not return the expected ACP v1 initialization response")
	}
	if !response.Result.AgentCapabilities.LoadSession {
		return fmt.Errorf("AGY ACP did not advertise session loading")
	}
	return nil
}
