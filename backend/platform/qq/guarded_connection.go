package qq

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/gorilla/websocket"
)

func positiveID(id string) bool {
	n, err := strconv.ParseInt(id, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == id
}

func localGateway(raw string, ws bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if ws && u.Scheme != "ws" && u.Scheme != "wss" {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return ip != nil && ip.IsLoopback() && u.Port() != ""
}

func (p *Platform) ConnectionStatus() (string, time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.status, p.connectedAt
}

func (p *Platform) setStatus(status string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.status = status
	if status == "connected" {
		p.connectedAt = time.Now().UTC()
	}
}

func (p *Platform) startGuarded(handler core.MessageHandler) error {
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()
	if p.ctx != nil || p.stopped || p.mediaGuard == nil || p.mediaHandler == nil {
		return fmt.Errorf("qq: invalid guarded lifecycle or missing admission")
	}
	p.handler = handler
	p.inboundSlots = make(chan struct{}, 6)
	p.pendingFiles = map[string]pendingQQFile{}
	p.ctx, p.cancel = context.WithCancel(context.Background())
	p.setStatus("connecting")
	p.readers.Add(1)
	go p.guardedLoop()
	return nil // Connecting/retrying is observable independently of other platforms.
}

func (p *Platform) guardedLoop() {
	defer p.readers.Done()
	defer p.setStatus("stopped")
	backoff := time.Second
	for p.ctx.Err() == nil {
		p.setStatus("connecting")
		header := http.Header{"Authorization": {"Bearer " + p.token}}
		dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second, Proxy: nil}
		conn, response, err := dialer.DialContext(p.ctx, p.wsURL, header)
		if response != nil && response.Body != nil {
			response.Body.Close()
		}
		if err == nil {
			conn.SetReadLimit(256 << 10)
			p.mu.Lock()
			if p.ctx.Err() != nil {
				p.mu.Unlock()
				conn.Close()
				return
			}
			p.conn = conn
			p.mu.Unlock()
			// Authenticate the actual logged-in account before accepting events.
			if p.verifyAccount(conn) == nil {
				p.setStatus("connected")
				backoff = time.Second
				p.readGuarded(conn)
			}
			p.mu.Lock()
			if p.conn == conn {
				p.conn = nil
			}
			p.mu.Unlock()
			conn.Close()
		}
		p.setStatus("connecting")
		select {
		case <-p.ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 15*time.Second {
			backoff *= 2
		}
	}
}

func (p *Platform) verifyAccount(conn *websocket.Conn) error {
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	p.mu.Lock()
	err := conn.WriteJSON(map[string]any{"action": "get_login_info", "echo": "identity"})
	p.mu.Unlock()
	if err != nil {
		return err
	}
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	defer conn.SetReadDeadline(time.Time{})
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		var result struct {
			Echo    string
			Retcode int
			Status  string
			Data    struct {
				UserID int64 `json:"user_id"`
			}
		}
		if json.Unmarshal(raw, &result) != nil || result.Echo != "identity" {
			continue
		}
		if result.Status != "ok" || result.Retcode != 0 || strconv.FormatInt(result.Data.UserID, 10) != p.accountID {
			return fmt.Errorf("qq: logged-in account mismatch")
		}
		return nil
	}
}

func (p *Platform) readGuarded(conn *websocket.Conn) {
	for p.ctx.Err() == nil {
		_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var event map[string]any
		decoder := json.NewDecoder(strings.NewReader(string(raw)))
		decoder.UseNumber()
		if decoder.Decode(&event) != nil {
			continue
		}
		if echo, ok := event["echo"].(string); ok {
			if ch, found := p.echoCh.LoadAndDelete(echo); found {
				ch.(chan json.RawMessage) <- raw
			}
			continue
		}
		p.handleGuardedMessage(event)
	}
}

func (p *Platform) stopGuarded() error {
	p.lifecycleMu.Lock()
	p.stopped = true
	if p.cancel != nil {
		p.cancel()
	}
	p.mu.Lock()
	if p.conn != nil {
		p.conn.Close()
		p.conn = nil
	}
	p.mu.Unlock()
	p.lifecycleMu.Unlock()
	p.readers.Wait()
	p.workers.Wait()
	p.setStatus("stopped")
	return nil
}

var _ core.InboundMediaConfigurer = (*Platform)(nil)
