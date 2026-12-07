package groupassistant

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestAGYToolRelayOnlyUsesPrivateBroker(t *testing.T) {
	ctx := context.Background()
	broker, cleanup, err := startWorkspaceTools(ctx, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := cleanup(); err != nil {
			t.Error(err)
		}
	}()
	stream := "{\"jsonrpc\":\"2.0\",\"method\":\"notifications/initialized\"}\n" +
		"{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/list\"}\n"
	var output bytes.Buffer
	if err := RunAGYToolRelay(ctx, strings.NewReader(stream), &output, broker.host, broker.key); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(output.String()); got != `{"id":2,"jsonrpc":"2.0","result":{"tools":[]}}` || !broker.listed.Load() {
		t.Fatalf("unexpected tool listing %q", got)
	}
	if err := RunAGYToolRelay(ctx, strings.NewReader(stream), &output, "example.com:443", broker.key); err == nil {
		t.Fatal("accepted external destination")
	}
	if err := RunAGYToolRelay(ctx, strings.NewReader(stream), &output, broker.host, strings.Repeat("x", 40)); err == nil {
		t.Fatal("accepted wrong task key")
	}
}

func TestAGYToolRelayPublishesNonEmptySoftwareEcosystemEnum(t *testing.T) {
	ctx := context.Background()
	broker, cleanup, err := startWorkspaceTools(ctx, controlToolSpecs(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := cleanup(); err != nil {
			t.Error(err)
		}
	})
	list := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n")
	var output bytes.Buffer
	if err := RunAGYToolRelay(ctx, list, &output, broker.host, broker.key); err != nil {
		t.Fatal(err)
	}
	var response struct {
		Result struct {
			Tools []struct {
				Name        string
				InputSchema struct {
					Properties map[string]struct{ Enum []string }
				}
			}
		}
	}
	if err := json.Unmarshal(output.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	for _, tool := range response.Result.Tools {
		if tool.Name == "workspace_software" {
			if got := tool.InputSchema.Properties["ecosystem"].Enum; !slices.Equal(got, []string{"python", "node", "none"}) {
				t.Fatalf("workspace_software ecosystem enum = %q", got)
			}
			return
		}
	}
	t.Fatal("workspace_software not listed")
}
