package groupassistant

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	AGYToolHostEnv = "TONGXU_AGY_TOOL_HOST"
	AGYToolKeyEnv  = "TONGXU_AGY_TOOL_KEY"
	agyMCPMax      = 128 << 10
)

// RunAGYToolRelay forwards only MCP requests to the task's private loopback broker.
func RunAGYToolRelay(ctx context.Context, input io.Reader, output io.Writer, address, key string) error {
	host, port, err := net.SplitHostPort(address)
	number, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || host != "127.0.0.1" || portErr != nil || number == 0 || len(key) < 32 || len(key) > 128 ||
		strings.ContainsAny(key, " \t\r\n") {
		return ErrInvalid
	}
	transport := &http.Transport{DialContext: (&net.Dialer{Timeout: 2 * time.Second}).DialContext}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport:     transport,
		Timeout:       6 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	scan := bufio.NewScanner(input)
	scan.Buffer(make([]byte, 4096), agyMCPMax)
	for scan.Scan() {
		message := bytes.TrimSpace(scan.Bytes())
		if !json.Valid(message) {
			return ErrInvalid
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+address+"/mcp", bytes.NewReader(message))
		if err != nil {
			return err
		}
		request.Header.Set("Authorization", "Bearer "+key)
		request.Header.Set("Content-Type", "application/json")
		reply, err := client.Do(request)
		if err != nil {
			return ErrUnavailable
		}
		data, readErr := io.ReadAll(io.LimitReader(reply.Body, agyMCPMax+1))
		_ = reply.Body.Close()
		if readErr != nil || len(data) > agyMCPMax {
			return ErrUnavailable
		}
		if reply.StatusCode == http.StatusAccepted && len(data) == 0 {
			continue
		}
		if reply.StatusCode != http.StatusOK || !json.Valid(data) {
			return fmt.Errorf("AGY tool broker rejected the request")
		}
		if _, err := output.Write(append(bytes.TrimSpace(data), '\n')); err != nil {
			return err
		}
	}
	return scan.Err()
}
