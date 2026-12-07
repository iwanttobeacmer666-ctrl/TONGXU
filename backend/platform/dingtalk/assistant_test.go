package dingtalk

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/chenhg5/cc-connect/core"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type assistantRT func(*http.Request) (*http.Response, error)

func (f assistantRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type assistantGuard struct{ deny bool }

func (g assistantGuard) AdmitMedia(ctx context.Context, _ *core.Message, n int) (*core.InboundMediaAdmission, error) {
	if g.deny || n > 20 {
		return nil, fmt.Errorf("denied")
	}
	return &core.InboundMediaAdmission{Context: ctx, MaxBytes: 8 << 20, Downloaded: func() {}, Close: func() {}}, nil
}
func (assistantGuard) MediaFailure(error) string { return "blocked" }
func assistantResponse(s string) *http.Response {
	return &http.Response{StatusCode: 200, ContentLength: int64(len(s)), Header: make(http.Header), Body: io.NopCloser(strings.NewReader(s))}
}

func TestAssistantCommandUsesCallbackWebhookWhileFresh(t *testing.T) {
	for _, tc := range []struct {
		name, url, wantPath string
		expiry              time.Duration
	}{
		{"fresh", "https://oapi.dingtalk.com/robot/sendBySession?session=fixture", "/robot/sendBySession", time.Hour},
		{"expired", "https://oapi.dingtalk.com/robot/sendBySession?session=fixture", "/v1.0/robot/groupMessages/send", -time.Minute},
		{"foreign URL", "https://example.invalid/robot/sendBySession?session=fixture", "/v1.0/robot/groupMessages/send", time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			adapter, err := New(map[string]any{"group_assistant": true, "client_id": "ding_app", "client_secret": "synthetic"})
			if err != nil {
				t.Fatal(err)
			}
			p := adapter.(*Platform)
			p.accessToken, p.tokenExpiry = "synthetic-token", time.Now().Add(time.Hour)
			p.httpClient = &http.Client{Transport: assistantRT(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != tc.wantPath {
					t.Errorf("unexpected delivery path %s", req.URL.Path)
				}
				if req.URL.Path == "/robot/sendBySession" {
					if req.Header.Get("x-acs-dingtalk-access-token") != "" {
						t.Error("access token sent to the session webhook")
					}
					return assistantResponse(`{"errcode":0}`), nil
				}
				var payload struct{ MsgParam string }
				var markdown map[string]string
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal([]byte(payload.MsgParam), &markdown); err != nil || markdown["title"] == "" || markdown["text"] == "" {
					t.Errorf("group reply requires a title and text, got %#v, %v", markdown, err)
				}
				return assistantResponse(`{"processQueryKey":"sent"}`), nil
			})}
			msgs := make(chan *core.Message, 1)
			p.SetInboundMediaGuard(assistantGuard{}, func(_ context.Context, _ core.Platform, m *core.Message) { msgs <- m })
			p.inbound.Start()
			defer p.inbound.Stop()
			expires := strconv.FormatInt(time.Now().Add(tc.expiry).UnixMilli(), 10)
			p.onAssistantRaw(`{"chatbotCorpId":"org","senderCorpId":"org","conversationType":"2","isInAtList":true,"conversationId":"cid","senderStaffId":"alice","msgId":"msg","msgtype":"text","text":{"content":"/help"},"sessionWebhook":"` + tc.url + `","sessionWebhookExpiredTime":` + expires + `}`)
			select {
			case msg := <-msgs:
				if err := p.Reply(context.Background(), msg.ReplyCtx, "help"); err != nil {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("callback did not reach the handler")
			}
		})
	}
}

func TestSendFileRejectsBusinessErrorWithoutExposingBody(t *testing.T) {
	p := &Platform{groupAssistant: true, robotCode: "fixture", accessToken: "token", tokenExpiry: time.Now().Add(time.Hour)}
	p.httpClient = &http.Client{Transport: assistantRT(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/media/upload" {
			return assistantResponse(`{"errcode":0,"media_id":"media-1"}`), nil
		}
		return assistantResponse(`{"code":"Forbidden","message":"private details"}`), nil
	})}
	err := p.SendFile(context.Background(), replyContext{isGroup: true, conversationId: "group"}, core.FileAttachment{FileName: "a.txt", Data: []byte("fixture")})
	rejected, ok := err.(*core.DeliveryRejection)
	if !ok || rejected.Code != "Forbidden" || strings.Contains(err.Error(), "private details") {
		t.Fatalf("expected safe provider rejection, got %v", err)
	}
}

func TestAssistantFileCallbacksAreAdmittedBeforeDownload(t *testing.T) {
	for _, denied := range []bool{true, false} {
		t.Run(fmt.Sprint(denied), func(t *testing.T) {
			adapter, err := New(map[string]any{"group_assistant": true, "client_id": "ding_app", "client_secret": "synthetic"})
			if err != nil {
				t.Fatal(err)
			}
			p := adapter.(*Platform)
			p.accessToken = "synthetic-token"
			p.tokenExpiry = time.Now().Add(time.Hour)
			var downloads atomic.Int32
			p.httpClient = &http.Client{Transport: assistantRT(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/v1.0/robot/messageFiles/download" {
					downloads.Add(1)
					return assistantResponse(`{"downloadUrl":"https://a.alicdn.com/signed"}`), nil
				}
				if r.URL.Host == "a.alicdn.com" {
					if r.Header.Get("x-acs-dingtalk-access-token") != "" {
						t.Error("token leaked to signed origin")
					}
					return assistantResponse("contents"), nil
				}
				return assistantResponse(`{"processQueryKey":"sent"}`), nil
			})}
			got := make(chan *core.Message, 1)
			p.SetInboundMediaGuard(assistantGuard{deny: denied}, func(_ context.Context, _ core.Platform, m *core.Message) { got <- m })
			p.inbound.Start()
			p.onAssistantRaw(`{"chatbotCorpId":"org_fixture","senderCorpId":"org_fixture","conversationType":"2","isInAtList":true,"conversationId":"cidA==","senderStaffId":"alice","robotCode":"ding_app","msgId":"msg_file","msgtype":"file","content":{"downloadCode":"code","fileName":"a.txt"}}`)
			if !denied {
				select {
				case m := <-got:
					if m.ChannelID != "dingtalk:ding_app:cidA==" || m.UserID != "dingtalk:ding_app:alice" || len(m.Files) != 1 || string(m.Files[0].Data) != "contents" {
						t.Fatal(m)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("not delivered")
				}
			}
			p.inbound.Stop()
			if denied && downloads.Load() != 0 || !denied && downloads.Load() != 1 {
				t.Fatal("download crossed admission", downloads.Load())
			}
			select {
			case <-got:
				t.Fatal("unexpected delivery")
			default:
			}
		})
	}
}

func TestAssistantDropsPrivateUnmentionedAndMismatchedRobot(t *testing.T) {
	adapter, _ := New(map[string]any{"group_assistant": true, "client_id": "ding_app", "client_secret": "synthetic"})
	p := adapter.(*Platform)
	called := false
	p.SetInboundMediaGuard(assistantGuard{}, func(context.Context, core.Platform, *core.Message) { called = true })
	p.inbound.Start()
	for _, raw := range []string{
		`{"chatbotCorpId":"org_fixture","senderCorpId":"org_fixture","conversationType":"1","isInAtList":true,"conversationId":"cidA==","senderStaffId":"alice","msgId":"a","msgtype":"text","text":{"content":"hi"}}`,
		`{"chatbotCorpId":"org_fixture","senderCorpId":"org_fixture","conversationType":"2","isInAtList":false,"conversationId":"cidA==","senderStaffId":"alice","msgId":"b","msgtype":"text","text":{"content":"hi"}}`,
		`{"chatbotCorpId":"org_fixture","senderCorpId":"org_fixture","conversationType":"2","isInAtList":true,"conversationId":"cidA==","senderStaffId":"alice","robotCode":"another-app","msgId":"c","msgtype":"text","text":{"content":"hi"}}`,
	} {
		p.onAssistantRaw(raw)
	}
	p.inbound.Stop()
	if called {
		t.Fatal("invalid group trigger delivered")
	}
}

func TestAssistantVoiceUsesCallbackRecognitionWithoutAudioDownload(t *testing.T) {
	adapter, _ := New(map[string]any{"group_assistant": true, "client_id": "ding_app", "client_secret": "synthetic"})
	p := adapter.(*Platform)
	got := make(chan *core.Message, 1)
	p.SetInboundMediaGuard(assistantGuard{deny: true}, func(_ context.Context, _ core.Platform, m *core.Message) { got <- m })
	p.inbound.Start()
	p.onAssistantRaw(`{"chatbotCorpId":"org_fixture","senderCorpId":"org_fixture","conversationType":"2","isInAtList":true,"conversationId":"cidA==","senderStaffId":"alice","msgId":"voice","msgtype":"audio","content":{"recognition":"hello","downloadCode":"unused"}}`)
	select {
	case m := <-got:
		if m.Content != "hello" || !m.FromVoice {
			t.Fatal(m)
		}
	case <-time.After(time.Second):
		t.Fatal("transcript not delivered")
	}
	p.inbound.Stop()
}
