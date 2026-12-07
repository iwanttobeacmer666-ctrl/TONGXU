package qqbot

import (
	"log/slog"
	"time"
)

// Re-identify through the same bounded connection path after disconnect. The
// platform lifecycle lock makes worker registration atomic with Stop's fence.
func (p *Platform) triggerGuardedReconnect() {
	p.mediaMu.Lock()
	if p.mediaStopped || p.ctx == nil || p.ctx.Err() != nil || !p.reconnecting.CompareAndSwap(false, true) {
		p.mediaMu.Unlock()
		return
	}
	p.connectedAt = time.Time{}
	p.reconnectWG.Add(1)
	p.mediaMu.Unlock()
	go func() {
		defer p.reconnectWG.Done()
		defer p.reconnecting.Store(false)
		if p.connCancel != nil {
			p.connCancel()
		}
		p.wsMu.Lock()
		old := p.wsConn
		p.wsConn = nil
		p.wsMu.Unlock()
		if old != nil {
			_ = old.Close()
		}
		backoff := time.Second
		for p.ctx.Err() == nil {
			if waitSend(p.ctx, time.Now().Add(backoff)) != nil {
				return
			}
			if err := p.connectGateway(p.ctx); err == nil {
				return
			} else if p.ctx.Err() == nil {
				slog.Warn("QQ reconnect failed", "error", err)
			}
			backoff = min(backoff*2, maxReconnectBackoff)
		}
	}()
}
