package codex

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/chenhg5/cc-connect/core"
)

// Keep diagnostics bounded and private to the trusted caller. The group-facing
// software broker deliberately replaces these with a generic public error.
type commandDiagnostic struct{ bytes.Buffer }

func (b *commandDiagnostic) Write(p []byte) (int, error) {
	n := len(p)
	if remaining := 8192 - b.Len(); remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		_, _ = b.Buffer.Write(p)
	}
	return n, nil
}

func (a *Agent) RunBoundedCommand(ctx context.Context, workDir string, args []string, env map[string]string) error {
	_, err := a.runBoundedCommand(ctx, workDir, args, env, false)
	return err
}

// RunBoundedCommandOutput returns bounded output to an in-process caller.
// The existing installer keeps its private diagnostics and unchanged API.
func (a *Agent) RunBoundedCommandOutput(ctx context.Context, workDir string, args []string, env map[string]string) (string, error) {
	return a.runBoundedCommand(ctx, workDir, args, env, true)
}

func (a *Agent) runBoundedCommand(ctx context.Context, workDir string, args []string, env map[string]string, capture bool) (string, error) {
	if runtime.GOOS != "windows" || a.permissionProfile == "" || !filepath.IsAbs(workDir) {
		return "", fmt.Errorf("bounded command unavailable")
	}
	bin, err := resolveCodexExecutable(a.cmd)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, bin, append(append([]string(nil), a.cliExtraArgs...), args...)...)
	cmd.Dir = workDir
	var diagnostic commandDiagnostic
	cmd.Stderr = &diagnostic
	if capture {
		cmd.Stdout = &diagnostic
	}
	cmd.Env = ownerReviewedBaseEnvironment(os.Environ())
	cmd.Env = append(cmd.Env, "CODEX_HOME="+a.codexHome)
	for key, value := range env {
		cmd.Env = core.MergeEnv(cmd.Env, []string{key + "=" + value})
	}
	closeJob, err := startBoundedProcess(cmd)
	if err != nil {
		return "", err
	}
	err = cmd.Wait()
	cleanupErr := closeJob()
	if cleanupErr != nil {
		return "", &core.AgentFailure{Kind: core.AgentBoundary, Cause: cleanupErr}
	}
	if capture {
		return diagnostic.String(), err
	}
	if err != nil {
		err = fmt.Errorf("bounded command: %w: %s", err, diagnostic.String())
	}
	return "", err
}

// StartBoundedWorker supplies lifetime containment to other local CLI workers.
// Its Job Object does not grant or enforce filesystem or network permissions.
func StartBoundedWorker(cmd *exec.Cmd) (func() error, error) { return startBoundedProcess(cmd) }

func BoundedWorkerEnvironment(entries []string) []string {
	return ownerReviewedBaseEnvironment(entries)
}
