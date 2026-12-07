package groupchat

import (
	"context"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

// InboundSlots caps ordinary requests while reserving capacity for task
// controls and one best-effort busy response.
type InboundSlots struct {
	normal, control, busy chan struct{}
}

func NewInboundSlots(size int) InboundSlots {
	return InboundSlots{make(chan struct{}, size), make(chan struct{}, 2), make(chan struct{}, 1)}
}

func (s InboundSlots) Take(guard core.InboundMediaGuard, msg *core.Message) (release func(), busy bool) {
	if release = takeSlot(s.normal); release != nil {
		return release, false
	}
	command, _, _ := strings.Cut(strings.TrimSpace(msg.Content), " ")
	switch command {
	case "/stop", "/approve", "/reject":
		if policy, ok := guard.(core.InboundOverflowGuard); ok && policy.AllowReservedControl(msg) {
			if release = takeSlot(s.control); release != nil {
				return release, false
			}
		}
	}
	return takeSlot(s.busy), true
}

func takeSlot(slots chan struct{}) func() {
	select {
	case slots <- struct{}{}:
		return func() { <-slots }
	default:
		return nil
	}
}

func ReplyBusy(ctx context.Context, p core.Platform, guard core.InboundMediaGuard, msg *core.Message) {
	if responder, ok := guard.(core.InboundOverflowGuard); ok {
		if reply := responder.BusyReply(msg); reply != "" {
			_ = p.Reply(ctx, msg.ReplyCtx, reply)
		}
	}
}
