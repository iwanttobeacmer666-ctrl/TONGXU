// Package groupchat supplies the admission/lifetime boundary shared by the
// enterprise application adapters. It never decides membership or permissions.
package groupchat

import (
	"context"
	"log/slog"
	"sync"

	"github.com/chenhg5/cc-connect/core"
)

type Inbound struct {
	Guard   core.InboundMediaGuard
	Handler func(context.Context, core.Platform, *core.Message)
	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	slots   InboundSlots
}

func (i *Inbound) Start() context.Context {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.ctx, i.cancel = context.WithCancel(context.Background())
	i.slots = NewInboundSlots(32)
	return i.ctx
}

func (i *Inbound) Stop() {
	i.mu.Lock()
	if i.cancel != nil {
		i.cancel()
		i.cancel = nil
	}
	i.mu.Unlock()
	i.wg.Wait()
}

// Load is called only after admission, with its cancellable context, total
// byte budget and attachment count limit. Partial download failure stops delivery.
func (i *Inbound) Dispatch(p core.Platform, msg *core.Message, count int, load func(context.Context, int64, int) error) {
	i.mu.Lock()
	if i.cancel == nil || i.Guard == nil || i.Handler == nil {
		i.mu.Unlock()
		return
	}
	release, busy := i.slots.Take(i.Guard, msg)
	if release == nil {
		i.mu.Unlock()
		return
	}
	ctx := i.ctx
	var admission *core.InboundMediaAdmission
	var err error
	if !busy && count > 0 {
		admission, err = i.Guard.AdmitMedia(ctx, msg, count)
	}
	i.wg.Add(1)
	i.mu.Unlock()
	go func() {
		defer i.wg.Done()
		defer release()
		if busy {
			ReplyBusy(ctx, p, i.Guard, msg)
			return
		}
		if err != nil {
			_ = p.Reply(ctx, msg.ReplyCtx, i.Guard.MediaFailure(err))
			return
		}
		if admission != nil {
			defer admission.Close()
			ctx = admission.Context
			if load != nil {
				if err := load(ctx, admission.MaxBytes, admission.MaxCount); err != nil {
					slog.Warn("group attachment processing failed", "cause", err)
					_ = p.Reply(ctx, msg.ReplyCtx, i.Guard.MediaFailure(err))
					return
				}
			}
			admission.Downloaded()
		}
		if ctx.Err() == nil {
			i.Handler(ctx, p, msg)
		}
	}()
}
