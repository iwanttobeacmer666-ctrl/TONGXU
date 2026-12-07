package dingtalk

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/gorilla/websocket"
	dingtalkClient "github.com/open-dingtalk/dingtalk-stream-sdk-go/client"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/payload"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/utils"
)

func (p *Platform) ConnectionStatus() (string, time.Time) {
	p.assistantMu.Lock()
	defer p.assistantMu.Unlock()
	return p.assistantState, p.assistantConnectedAt
}

func (p *Platform) startAssistant(handler core.MessageHandler) error {
	p.handler = handler
	ctx := p.inbound.Start()
	p.streamClient = dingtalkClient.NewStreamClient(dingtalkClient.WithAppCredential(dingtalkClient.NewAppCredentialConfig(p.clientID, p.clientSecret)))
	p.streamClient.RegisterRouter(utils.SubscriptionTypeKCallback, payload.BotMessageCallbackTopic, func(context.Context, *payload.DataFrame) (*payload.DataFrameResponse, error) {
		return payload.NewSuccessDataFrameResponse(), nil
	})
	p.assistantMu.Lock()
	p.assistantState = "connecting"
	p.assistantMu.Unlock()
	p.assistantWG.Add(1)
	go func() {
		defer p.assistantWG.Done()
		for ctx.Err() == nil {
			err := p.runAssistantConnection(ctx)
			if p.assistantDiagnostics && ctx.Err() == nil && err != nil {
				slog.Warn("钉钉 Stream 正在重试", "stage", err.Error())
			}
			p.assistantMu.Lock()
			if p.assistantState != "stopped" {
				p.assistantState = "connecting"
				p.assistantConnectedAt = time.Time{}
			}
			p.assistantMu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-time.After(3 * time.Second):
			}
		}
	}()
	return nil
}

// Own the Stream socket lifecycle so a started service is never reported as a
// connected robot. Use the installed official SDK for endpoint discovery and
// frame definitions; never emit its signed ticket or raw callback in logs.
func (p *Platform) runAssistantConnection(ctx context.Context) error {
	requestCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	endpoint, err := p.streamClient.GetConnectionEndpoint(requestCtx)
	cancel()
	if err != nil {
		return fmt.Errorf("stream endpoint unavailable")
	}
	u, err := url.Parse(endpoint.Endpoint)
	if err != nil || u.Scheme != "wss" || u.User != nil || u.Fragment != "" || u.Port() != "" && u.Port() != "443" || u.Hostname() != "dingtalk.com" && !strings.HasSuffix(u.Hostname(), ".dingtalk.com") {
		return fmt.Errorf("invalid Stream endpoint")
	}
	q := u.Query()
	q.Set("ticket", endpoint.Ticket)
	u.RawQuery = q.Encode()
	dialer := websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	conn, resp, err := dialer.DialContext(ctx, u.String(), nil)
	if err != nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		return fmt.Errorf("stream connection failed")
	}
	return p.serveAssistantSocket(ctx, conn)
}

func (p *Platform) serveAssistantSocket(ctx context.Context, conn *websocket.Conn) error {
	defer conn.Close()
	conn.SetReadLimit(256 << 10)
	p.assistantMu.Lock()
	if p.assistantState == "stopped" || ctx.Err() != nil {
		p.assistantMu.Unlock()
		return ctx.Err()
	}
	p.assistantConn = conn
	p.assistantState = "connected"
	p.assistantConnectedAt = time.Now().UTC()
	p.assistantMu.Unlock()
	if p.assistantDiagnostics {
		slog.Info("钉钉 Stream 已连接，等待群消息")
	}
	defer func() { p.assistantMu.Lock(); p.assistantConn = nil; p.assistantMu.Unlock() }()
	for ctx.Err() == nil {
		_ = conn.SetReadDeadline(time.Now().Add(120 * time.Second))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return fmt.Errorf("stream read failed")
		}
		frame, err := payload.DecodeDataFrame(raw)
		if err != nil || frame.Headers == nil {
			return fmt.Errorf("invalid stream frame")
		}
		ack := payload.NewDataFrameAckPong(frame.GetMessageId())
		callback := ""
		if frame.Type == utils.SubscriptionTypeKSystem {
			if frame.GetTopic() == "disconnect" {
				return fmt.Errorf("stream disconnected")
			}
			ack.Data = frame.Data
		} else if frame.Type == utils.SubscriptionTypeKCallback && frame.GetTopic() == payload.BotMessageCallbackTopic {
			ack.Data = `{"response":null}`
			callback = frame.Data
		} else {
			ack.Code = 404
		}
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if err := conn.WriteJSON(ack); err != nil {
			return fmt.Errorf("stream acknowledgement failed")
		}
		if callback != "" {
			p.onAssistantRaw(callback)
		}
	}
	return ctx.Err()
}

func (p *Platform) stopAssistant() error {
	p.assistantMu.Lock()
	p.assistantState = "stopped"
	p.assistantConnectedAt = time.Time{}
	if p.assistantConn != nil {
		_ = p.assistantConn.Close()
	}
	p.assistantMu.Unlock()
	p.inbound.Stop()
	p.assistantWG.Wait()
	return nil
}
