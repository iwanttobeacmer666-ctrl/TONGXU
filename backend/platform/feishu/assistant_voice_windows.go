package feishu

import (
	"os/exec"
	"syscall"
)

func hideVoiceProcess(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }
