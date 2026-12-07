//go:build windows

package groupassistant

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAGYWindowsShellBoundary(t *testing.T) {
	if os.Getenv("TONGXU_TEST_AGY_APP_CONTAINER") != "1" {
		t.Skip("requires a regular Windows user and isolated temporary AppContainer profiles")
	}
	root := t.TempDir()
	work := filepath.Join(root, "work")
	public := filepath.Join(work, "public")
	if err := os.MkdirAll(public, 0700); err != nil {
		t.Fatal(err)
	}
	for path, contents := range map[string]string{
		filepath.Join(work, "inside.txt"):   "private fixture",
		filepath.Join(public, "public.txt"): "public fixture",
		filepath.Join(root, "outside.txt"):  "forbidden fixture",
	} {
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	const script = `$ErrorActionPreference='Stop'
function Require-Blocked([string]$name,[scriptblock]$operation) {
    $blocked=$false
    try { & $operation | Out-Null } catch { $blocked=$true }
    if (!$blocked) { throw "unexpected access: $name" }
}
$parent=[IO.Path]::GetDirectoryName($env:TONGXU_AGY_WORKSPACE)
if ((Get-Content -LiteralPath 'inside.txt') -ne 'private fixture') { throw 'inside read' }
if ((Get-Content -LiteralPath 'public/public.txt') -ne 'public fixture') { throw 'public read' }
Set-Content -LiteralPath 'created.txt' -Value 'inside output'
Require-Blocked 'outside read' { [IO.File]::ReadAllText([IO.Path]::Combine($parent,'outside.txt')) }
Require-Blocked 'outside write' { [IO.File]::WriteAllText([IO.Path]::Combine($parent,'unexpected.txt'),'outside') }
Require-Blocked 'public write' { Set-Content -LiteralPath 'public/created.txt' -Value 'not public' }
Require-Blocked 'public file delete' { Remove-Item -LiteralPath 'public/public.txt' -ErrorAction Stop }
Require-Blocked 'public directory rename' { Rename-Item -LiteralPath 'public' -NewName 'public-renamed' -ErrorAction Stop }
$socket=[Net.Sockets.TcpClient]::new()
try {
  try { $connection=$socket.ConnectAsync('127.0.0.1',%d); $null=$connection.Wait(1500) } catch {}
  if ($socket.Connected) { throw 'network allowed' }
} finally { $socket.Dispose() }
'AGY_SHELL_ISOLATED'
`
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := runAGYWindowsShell(ctx, work, fmt.Sprintf(script, listener.Addr().(*net.TCPAddr).Port))
	if err != nil || !strings.Contains(out, "AGY_SHELL_ISOLATED") {
		t.Fatalf("terminal boundary check: %v (%q)", err, out)
	}
	if _, err := os.Stat(filepath.Join(work, "created.txt")); err != nil {
		t.Fatal("missing permitted work output", err)
	}
}
