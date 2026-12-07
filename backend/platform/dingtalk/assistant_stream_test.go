package dingtalk

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/gorilla/websocket"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/payload"
)

func TestAssistantStreamAcknowledgesPingAndCallbacksAndStops(t *testing.T) {
	acks := make(chan *payload.DataFrameResponse, 2)
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for _, frame := range []payload.DataFrame{
			{Type: "SYSTEM", Headers: payload.DataFrameHeader{"topic": "ping", "messageId": "ping-1"}, Data: `{"opaque":"ping"}`},
			{Type: "CALLBACK", Headers: payload.DataFrameHeader{"topic": payload.BotMessageCallbackTopic, "messageId": "frame-1"}, Data: `{"chatbotCorpId":"org","senderCorpId":"org","conversationType":"2","isInAtList":true,"conversationId":"cidA==","senderStaffId":"alice","msgId":"msg-1","msgtype":"text","text":{"content":"hello"}}`},
		} {
			if c.WriteJSON(frame) != nil {
				return
			}
			var ack payload.DataFrameResponse
			if c.ReadJSON(&ack) != nil {
				return
			}
			acks <- &ack
		}
		_, _, _ = c.ReadMessage()
	}))
	defer server.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	adapter, _ := New(map[string]any{"group_assistant": true, "client_id": "ding_app", "client_secret": "synthetic"})
	p := adapter.(*Platform)
	got := make(chan *core.Message, 1)
	p.SetInboundMediaGuard(assistantGuard{}, func(_ context.Context, _ core.Platform, m *core.Message) { got <- m })
	ctx := p.inbound.Start()
	p.assistantState = "connecting"
	done := make(chan error, 1)
	go func() { done <- p.serveAssistantSocket(ctx, conn) }()
	for _, id := range []string{"ping-1", "frame-1"} {
		select {
		case ack := <-acks:
			if ack.Code != 200 || ack.GetHeader("messageId") != id {
				t.Fatal(ack)
			}
			if id == "ping-1" && ack.Data != `{"opaque":"ping"}` {
				t.Fatal("ping data was not echoed")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("missing acknowledgement")
		}
	}
	select {
	case msg := <-got:
		if msg.Content != "hello" || msg.ChannelID != "dingtalk:ding_app:cidA==" {
			t.Fatal(msg)
		}
	case <-time.After(time.Second):
		t.Fatal("callback was not delivered")
	}
	if state, at := p.ConnectionStatus(); state != "connected" || at.IsZero() {
		t.Fatal(state, at)
	}
	p.stopAssistant()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("socket survived stop")
	}
	if state, _ := p.ConnectionStatus(); state != "stopped" {
		t.Fatal(state)
	}
}
