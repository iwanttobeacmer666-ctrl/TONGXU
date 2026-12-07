package groupassistant

import (
	"bytes"
	"strings"
	"testing"
)

func TestCheckAGYInitialize(t *testing.T) {
	valid := `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentInfo":{"name":"Antigravity ACP Server"},"agentCapabilities":{"loadSession":true}}}` + "\n"
	tests := []struct {
		name     string
		response string
		wantErr  string
	}{
		{name: "ready", response: valid},
		{name: "wrong version", response: strings.Replace(valid, `"protocolVersion":1`, `"protocolVersion":2`, 1), wantErr: "expected ACP v1"},
		{name: "no resume", response: strings.Replace(valid, "true", "false", 1), wantErr: "session loading"},
		{name: "callback denied", response: `{"jsonrpc":"2.0","id":1,"method":"terminal/create"}` + "\n", wantErr: "expected ACP v1"},
		{name: "oversized frame", response: strings.Repeat(" ", 64<<10) + "\n", wantErr: "bounded"},
		{name: "error detail stays private", response: `{"jsonrpc":"2.0","id":1,"error":{"message":"sensitive detail"}}` + "\n", wantErr: "expected ACP v1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var sent bytes.Buffer
			err := checkAGYInitialize(&sent, strings.NewReader(tt.response))
			if sent.String() != `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientCapabilities":{}}}`+"\n" {
				t.Fatalf("unexpected request sequence: %s", &sent)
			}
			if tt.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tt.wantErr) || strings.Contains(err.Error(), "sensitive detail") {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
