//go:build !windows

package groupassistant

import "context"

func runAGYWindowsShell(context.Context, string, string) (string, error) {
	return "", ErrUnavailable
}
