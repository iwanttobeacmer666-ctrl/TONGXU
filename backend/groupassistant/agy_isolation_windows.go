//go:build windows

package groupassistant

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/chenhg5/cc-connect/core"
	"github.com/google/uuid"
	"golang.org/x/sys/windows"
)

const (
	agySecurityCapabilitiesAttribute = 0x00020009
	agyHandleListAttribute           = 0x00020002
	agyTokenIsAppContainer           = 29
	agyShellOutputLimit              = 32 << 10
)

type agySecurityCapabilities struct {
	sid    *windows.SID
	groups uintptr
	count  uint32
	unused uint32
}

func runAGYWindowsShell(ctx context.Context, work, script string) (output string, err error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(work)
	if err != nil || !filepath.IsAbs(work) || !strings.EqualFold(real, filepath.Clean(work)) ||
		len(script) == 0 || len(script) > 4096 || strings.ContainsRune(script, 0) {
		return "", ErrInvalid
	}
	public := filepath.Join(work, "public")
	if err := os.MkdirAll(public, 0700); err != nil {
		return "", ErrUnavailable
	}
	publicReal, err := filepath.EvalSymlinks(public)
	if err != nil || !strings.EqualFold(publicReal, public) {
		return "", ErrDenied
	}
	win := os.Getenv("SystemRoot")
	if !filepath.IsAbs(win) {
		return "", ErrUnavailable
	}
	name, err := windows.UTF16PtrFromString("Tongxu.AGY." + uuid.NewString())
	if err != nil {
		return "", err
	}
	userenv := windows.NewLazySystemDLL("userenv.dll")
	var sid *windows.SID
	status, _, _ := userenv.NewProc("CreateAppContainerProfile").Call(
		uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(name)), 0, 0, uintptr(unsafe.Pointer(&sid)))
	runtime.KeepAlive(name)
	if int32(status) < 0 || sid == nil {
		return "", fmt.Errorf("create AGY AppContainer: 0x%08x", uint32(status))
	}
	defer func() {
		value, _, _ := userenv.NewProc("DeleteAppContainerProfile").Call(uintptr(unsafe.Pointer(name)))
		runtime.KeepAlive(name)
		if int32(value) < 0 {
			err = errors.Join(err, &core.AgentFailure{Kind: core.AgentBoundary, Cause: fmt.Errorf("clean AGY AppContainer: 0x%08x", uint32(value))})
		}
	}()
	defer windows.FreeSid(sid)
	sidText, err := windows.UTF16PtrFromString(sid.String())
	if err != nil {
		return "", err
	}
	var directory *uint16
	status, _, _ = userenv.NewProc("GetAppContainerFolderPath").Call(uintptr(unsafe.Pointer(sidText)), uintptr(unsafe.Pointer(&directory)))
	runtime.KeepAlive(sidText)
	if int32(status) < 0 || directory == nil {
		return "", fmt.Errorf("resolve AGY AppContainer: 0x%08x", uint32(status))
	}
	appData := windows.UTF16PtrToString(directory)
	windows.NewLazySystemDLL("ole32.dll").NewProc("CoTaskMemFree").Call(uintptr(unsafe.Pointer(directory)))

	acl := filepath.Join(win, "System32", "icacls.exe")
	principal := "*" + sid.String()
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, dir := range []string{public, work} {
			if e := exec.CommandContext(cleanup, acl, dir, "/remove:g", principal, "/L").Run(); e != nil {
				err = errors.Join(err, &core.AgentFailure{Kind: core.AgentBoundary, Cause: fmt.Errorf("remove AGY task ACL: %w", e)})
			}
		}
	}()
	for _, args := range [][]string{
		{work, "/grant", principal + ":(OI)(CI)M", "/L"},
		{public, "/inheritance:d", "/L"},
		{public, "/remove:g", principal, "/L"},
		{public, "/grant", principal + ":(OI)(CI)RX", "/L"},
	} {
		if err := exec.CommandContext(ctx, acl, args...).Run(); err != nil {
			return "", fmt.Errorf("apply AGY task ACL: %w", err)
		}
	}

	return launchAGYContainedShell(ctx, sid, work, appData, win, script)
}

func launchAGYContainedShell(ctx context.Context, sid *windows.SID, work, appData, win, script string) (output string, err error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(job)
	jobLimits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	jobLimits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&jobLimits)), uint32(unsafe.Sizeof(jobLimits))); err != nil {
		return "", err
	}

	inheritable := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), InheritHandle: 1}
	var read, write windows.Handle
	if err := windows.CreatePipe(&read, &write, &inheritable, 0); err != nil {
		return "", err
	}
	reader := os.NewFile(uintptr(read), "agy-shell-output")
	defer reader.Close()
	defer func() {
		if write != 0 {
			_ = windows.CloseHandle(write)
		}
	}()
	if err := windows.SetHandleInformation(read, windows.HANDLE_FLAG_INHERIT, 0); err != nil {
		return "", err
	}
	null, err := windows.CreateFile(windows.StringToUTF16Ptr("NUL"), windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, &inheritable, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(null)

	attributes, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return "", err
	}
	defer attributes.Delete()
	capabilities := agySecurityCapabilities{sid: sid}
	if err := attributes.Update(agySecurityCapabilitiesAttribute, unsafe.Pointer(&capabilities), unsafe.Sizeof(capabilities)); err != nil {
		return "", err
	}
	handles := [2]windows.Handle{null, write}
	if err := attributes.Update(agyHandleListAttribute, unsafe.Pointer(&handles[0]), unsafe.Sizeof(handles)); err != nil {
		return "", err
	}
	shell := filepath.Join(win, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	bootstrap := "$ProgressPreference='SilentlyContinue'; try { " +
		"$null=New-PSDrive -Name TongxuWork -PSProvider FileSystem -Root $env:TONGXU_AGY_WORKSPACE -ErrorAction Stop; " +
		"Set-Location -LiteralPath 'TongxuWork:\\' -ErrorAction Stop " +
		"} catch { [Console]::Error.WriteLine($_.Exception.Message); exit 1 }\r\n"
	chars := utf16.Encode([]rune(bootstrap + script))
	encoded := make([]byte, len(chars)*2)
	for i, char := range chars {
		binary.LittleEndian.PutUint16(encoded[i*2:], char)
	}
	cmd := windows.ComposeCommandLine([]string{shell, "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(encoded)})
	argv, err := windows.UTF16PtrFromString(cmd)
	if err != nil {
		return "", err
	}
	temp := filepath.Join(work, ".ccga-tmp")
	if err := os.MkdirAll(temp, 0700); err != nil {
		return "", err
	}
	drive := filepath.VolumeName(work)
	env := utf16.Encode([]rune("APPDATA=" + appData + "\x00HOMEDRIVE=" + drive + "\x00HOMEPATH=" + strings.TrimPrefix(work, drive) +
		"\x00LOCALAPPDATA=" + appData + "\x00PATH=" + filepath.Join(win, "System32") + "\x00SystemDrive=" + filepath.VolumeName(win) +
		"\x00SystemRoot=" + win + "\x00TEMP=" + temp + "\x00TMP=" + temp + "\x00TONGXU_AGY_WORKSPACE=" + work +
		"\x00USERPROFILE=" + work + "\x00WINDIR=" + win + "\x00\x00"))
	startup := windows.StartupInfoEx{ProcThreadAttributeList: attributes.List()}
	startup.Cb = uint32(unsafe.Sizeof(startup))
	startup.Flags = windows.STARTF_USESTDHANDLES
	startup.StdInput, startup.StdOutput, startup.StdErr = null, write, write
	var proc windows.ProcessInformation
	if err := windows.CreateProcess(windows.StringToUTF16Ptr(shell), argv, nil, nil, true,
		windows.CREATE_SUSPENDED|windows.CREATE_NO_WINDOW|windows.CREATE_UNICODE_ENVIRONMENT|windows.EXTENDED_STARTUPINFO_PRESENT,
		&env[0], windows.StringToUTF16Ptr(work), &startup.StartupInfo, &proc); err != nil {
		return "", err
	}
	defer windows.CloseHandle(proc.Thread)
	defer windows.CloseHandle(proc.Process)
	defer windows.TerminateProcess(proc.Process, 1)
	if err := windows.AssignProcessToJobObject(job, proc.Process); err != nil {
		return "", err
	}
	jobClosed := false
	defer func() {
		if !jobClosed {
			if failure := stopAGYJob(job); failure != nil {
				err = errors.Join(err, &core.AgentFailure{Kind: core.AgentBoundary, Cause: failure})
			}
		}
	}()
	if err := verifyAGYContainerToken(proc.Process); err != nil {
		return "", err
	}
	_ = windows.CloseHandle(write)
	write = 0
	type outputResult struct {
		data []byte
		err  error
	}
	readDone := make(chan outputResult, 1)
	go func() {
		data, readErr := io.ReadAll(io.LimitReader(reader, agyShellOutputLimit+1))
		if readErr == nil && len(data) > agyShellOutputLimit {
			data = data[:agyShellOutputLimit]
			_, readErr = io.Copy(io.Discard, reader)
		}
		readDone <- outputResult{data, readErr}
	}()
	if count, err := windows.ResumeThread(proc.Thread); err != nil || count != 1 {
		return "", ErrUnavailable
	}
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		status, err := windows.WaitForSingleObject(proc.Process, 50)
		if err != nil {
			return "", err
		}
		if status == windows.WAIT_OBJECT_0 {
			break
		}
		if status != uint32(windows.WAIT_TIMEOUT) {
			return "", ErrUnavailable
		}
	}
	var code uint32
	if err := windows.GetExitCodeProcess(proc.Process, &code); err != nil {
		return "", err
	}
	// Reap descendants before waiting for their inherited output pipe.
	if err := stopAGYJob(job); err != nil {
		return "", &core.AgentFailure{Kind: core.AgentBoundary, Cause: err}
	}
	jobClosed = true
	select {
	case result := <-readDone:
		output = strings.ToValidUTF8(string(result.data), "\ufffd")
		if result.err != nil {
			return "", result.err
		}
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(3 * time.Second):
		return "", ErrUnavailable
	}
	if code != 0 {
		return output, fmt.Errorf("AGY shell exited with code %d", code)
	}
	return output, nil
}

func stopAGYJob(job windows.Handle) error {
	if err := windows.TerminateJobObject(job, 1); err != nil {
		return err
	}
	var accounting struct {
		UserTime, KernelTime, PeriodUserTime, PeriodKernelTime int64
		PageFaults, Started, Active, Terminated                uint32
	}
	until := time.Now().Add(5 * time.Second)
	for time.Now().Before(until) {
		if err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&accounting)), uint32(unsafe.Sizeof(accounting)), nil); err != nil {
			return err
		}
		if accounting.Active == 0 {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fmt.Errorf("AGY terminal descendants have not exited")
}

func verifyAGYContainerToken(process windows.Handle) error {
	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return err
	}
	defer token.Close()
	var active, size uint32
	if err := windows.GetTokenInformation(token, agyTokenIsAppContainer, (*byte)(unsafe.Pointer(&active)), 4, &size); err != nil {
		return err
	}
	if active != 1 || size != 4 {
		return ErrDenied
	}
	return nil
}
