package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

type assistantRT func(*http.Request) (*http.Response, error)

func (f assistantRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type assistantGuard struct{ deny bool }

func (g assistantGuard) AdmitMedia(ctx context.Context, _ *core.Message, count int) (*core.InboundMediaAdmission, error) {
	if g.deny || count > 20 {
		return nil, fmt.Errorf("denied")
	}
	return &core.InboundMediaAdmission{Context: ctx, MaxBytes: 8 << 20, Downloaded: func() {}, Close: func() {}}, nil
}
func (assistantGuard) MediaFailure(error) string { return "blocked" }
func assistantResponse(s string) *http.Response {
	return &http.Response{StatusCode: 200, ContentLength: int64(len(s)), Header: make(http.Header), Body: io.NopCloser(strings.NewReader(s))}
}

func TestAssistantReplyPreservesProviderCodeWithoutBody(t *testing.T) {
	p := &Platform{groupAssistant: true}
	p.client = lark.NewClient("cli_delivery_fixture", "synthetic", lark.WithHttpClient(&http.Client{Transport: assistantRT(func(req *http.Request) (*http.Response, error) {
		body := `{"code":987654,"msg":"private details"}`
		if strings.Contains(req.URL.Path, "/auth/") {
			body = `{"code":0,"tenant_access_token":"synthetic-token","expire":7200}`
		}
		resp := assistantResponse(body)
		resp.Header.Set("Content-Type", "application/json")
		return resp, nil
	})}))
	err := p.Reply(context.Background(), replyContext{chatID: "oc_group"}, "result")
	var rejection *core.DeliveryRejection
	if !errors.As(err, &rejection) || rejection.Code != "987654" || strings.Contains(err.Error(), "private details") {
		t.Fatalf("expected only provider code, got %v", err)
	}
}

func TestAssistantGroupCallbackChecksAdmissionBeforeAnyResourceDownload(t *testing.T) {
	for _, denied := range []bool{true, false} {
		t.Run(fmt.Sprint(denied), func(t *testing.T) {
			adapter, err := New(map[string]any{"app_id": "cli_test", "app_secret": "synthetic", "group_assistant": true, "enable_feishu_card": false})
			if err != nil {
				t.Fatal(err)
			}
			p := adapter.(*Platform)
			p.botOpenID = "ou_bot"
			var downloads atomic.Int32
			httpClient := &http.Client{Transport: assistantRT(func(r *http.Request) (*http.Response, error) {
				if strings.Contains(r.URL.Path, "/resources/") {
					downloads.Add(1)
					if r.Header.Get("Authorization") != "Bearer synthetic-token" {
						t.Error("wrong resource auth")
					}
					return assistantResponse("contents"), nil
				}
				if strings.Contains(r.URL.Path, "auth/") {
					return assistantResponse(`{"code":0,"tenant_access_token":"synthetic-token","expire":7200}`), nil
				}
				return assistantResponse(`{"code":0,"data":{"message_id":"out"}}`), nil
			})}
			p.client = lark.NewClient("cli_test", "synthetic", lark.WithHttpClient(httpClient))
			p.resourceDownloadHTTP = httpClient
			p.fetchResourceToken = func(context.Context) (string, error) { return "synthetic-token", nil }
			delivered := make(chan *core.Message, 2)
			p.SetInboundMediaGuard(assistantGuard{deny: denied}, func(_ context.Context, _ core.Platform, m *core.Message) { delivered <- m })
			p.inbound.Start()
			var event larkim.P2MessageReceiveV1
			raw := `{"event":{"sender":{"sender_type":"user","sender_id":{"open_id":"ou_alice"}},"message":{"message_id":"om_file","chat_id":"oc_group","chat_type":"group","message_type":"file","content":"{\"file_key\":\"file_key\",\"file_name\":\"a.txt\"}","mentions":[{"key":"@_user_1","id":{"open_id":"ou_bot"}}]}}}`
			if err := json.Unmarshal([]byte(raw), &event); err != nil {
				t.Fatal(err)
			}
			p.onAssistantMessage(&event)
			if !denied {
				select {
				case msg := <-delivered:
					if msg.UserID != "feishu:cli_test:ou_alice" || msg.ChannelID != "feishu:cli_test:oc_group" || len(msg.Files) != 1 || string(msg.Files[0].Data) != "contents" {
						t.Fatal(msg)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("not delivered")
				}
			}
			p.inbound.Stop()
			if denied && downloads.Load() != 0 || !denied && downloads.Load() != 1 {
				t.Fatal("download crossed admission boundary", downloads.Load())
			}
			select {
			case <-delivered:
				t.Fatal("unexpected extra delivery")
			default:
			}
		})
	}
}

func TestAssistantDropsPrivateAndUnmentionedMessages(t *testing.T) {
	p := &Platform{groupAssistant: true, appID: "cli_test", botOpenID: "ou_bot", dedup: &core.MessageDedup{}}
	called := false
	p.SetInboundMediaGuard(assistantGuard{}, func(context.Context, core.Platform, *core.Message) { called = true })
	p.inbound.Start()
	for _, chat := range []string{"p2p", "group"} {
		var e larkim.P2MessageReceiveV1
		json.Unmarshal([]byte(`{"event":{"sender":{"sender_type":"user","sender_id":{"open_id":"ou_a"}},"message":{"chat_type":"`+chat+`","chat_id":"oc_c","message_id":"om_x","message_type":"text","content":"{\"text\":\"hi\"}"}}}`), &e)
		p.onAssistantMessage(&e)
	}
	p.inbound.Stop()
	if called {
		t.Fatal("private or unmentioned message delivered")
	}
}

func TestAssistantResourceRejectsOversizedOrInconsistentRanges(t *testing.T) {
	for _, header := range []string{"bytes 0-0/8388609", "bytes 1-1/2", "bytes 0-2/2", "bytes 0-0/2097152"} {
		p := &Platform{domain: "https://open.feishu.cn", fetchResourceToken: func(context.Context) (string, error) { return "token", nil }, resourceDownloadHTTP: &http.Client{Transport: assistantRT(func(*http.Request) (*http.Response, error) {
			r := assistantResponse("x")
			r.StatusCode = 206
			r.Header.Set("Content-Range", header)
			return r, nil
		})}}
		if _, err := p.assistantResource(context.Background(), assistantResource{messageID: "om_x", key: "file_x", kind: "file"}, 8<<20); err == nil {
			t.Fatal(header)
		}
	}
}

func TestAssistantConnectionStatusUsesActualSDKEvents(t *testing.T) {
	p := &Platform{assistantState: "connecting", botOpenID: "ou_bot"}
	l := &assistantWSLogger{p: p}
	if state, _ := p.ConnectionStatus(); state != "connecting" {
		t.Fatal(state)
	}
	l.Info(context.Background(), "[ws] connected to wss://example?ticket=sensitive")
	if state, at := p.ConnectionStatus(); state != "connected" || at.IsZero() {
		t.Fatal(state)
	}
	l.Error(context.Background(), "[ws] receive message failed")
	if state, _ := p.ConnectionStatus(); state != "connecting" {
		t.Fatal(state)
	}
	p.setAssistantState("stopped")
	l.Info(context.Background(), "connected to late callback")
	if state, _ := p.ConnectionStatus(); state != "stopped" {
		t.Fatal(state)
	}
}

func TestAssistantDeliversBindingCommandFromFeishuGroupMention(t *testing.T) {
	p := &Platform{appID: "cli_test", botOpenID: "ou_bot"}
	got := make(chan *core.Message, 1)
	p.SetInboundMediaGuard(assistantGuard{}, func(_ context.Context, _ core.Platform, msg *core.Message) { got <- msg })
	p.inbound.Start()
	defer p.inbound.Stop()

	var event larkim.P2MessageReceiveV1
	raw := `{"event":{"sender":{"sender_type":"user","sender_id":{"open_id":"ou_alice"}},"message":{"message_id":"om_bind","chat_id":"oc_group","chat_type":"group","message_type":"text","content":"{\"text\":\"@_user_1 /bind A1B2C3D4\"}","mentions":[{"key":"@_user_1","id":{"open_id":"ou_bot"}}]}}}`
	if err := json.Unmarshal([]byte(raw), &event); err != nil {
		t.Fatal(err)
	}
	if err := p.onAssistantMessage(&event); err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-got:
		if msg.Content != "/bind A1B2C3D4" || msg.UserID != "feishu:cli_test:ou_alice" || msg.ChannelID != "feishu:cli_test:oc_group" {
			t.Fatalf("unexpected binding message: %+v", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("binding command did not reach the handler")
	}
}
