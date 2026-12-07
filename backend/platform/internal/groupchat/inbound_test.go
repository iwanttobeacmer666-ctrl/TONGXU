package groupchat

import (
	"context"
	"errors"
	"github.com/chenhg5/cc-connect/core"
	"testing"
	"time"
)

type testGuard struct {
	deny   bool
	closed chan struct{}
}

func (g testGuard) AdmitMedia(ctx context.Context, _ *core.Message, _ int) (*core.InboundMediaAdmission, error) {
	if g.deny {
		return nil, errors.New("denied")
	}
	return &core.InboundMediaAdmission{Context: ctx, MaxBytes: 8, Downloaded: func() {}, Close: func() {
		if g.closed != nil {
			close(g.closed)
		}
	}}, nil
}
func (testGuard) MediaFailure(error) string                   { return "blocked" }
func (testGuard) BusyReply(*core.Message) string              { return "busy" }
func (testGuard) AllowReservedControl(msg *core.Message) bool { return msg.UserID == "owner" }

type testPlatform struct{ replies chan string }

func (*testPlatform) Name() string                                     { return "test" }
func (*testPlatform) Start(core.MessageHandler) error                  { return nil }
func (*testPlatform) Stop() error                                      { return nil }
func (p *testPlatform) Reply(_ context.Context, _ any, s string) error { p.replies <- s; return nil }
func (p *testPlatform) Send(c context.Context, r any, s string) error  { return p.Reply(c, r, s) }

func TestAdmissionRejectsDownloadAndPartialDelivery(t *testing.T) {
	for _, denied := range []bool{true, false} {
		p := &testPlatform{replies: make(chan string, 2)}
		loaded, delivered := false, false
		i := &Inbound{Guard: testGuard{deny: denied}, Handler: func(context.Context, core.Platform, *core.Message) { delivered = true }}
		i.Start()
		i.Dispatch(p, &core.Message{}, 1, func(context.Context, int64, int) error { loaded = true; return errors.New("partial download") })
		i.Stop()
		if denied && loaded || delivered {
			t.Fatal("admission or all-or-nothing boundary bypassed", denied, loaded, delivered)
		}
	}
}

func TestStopCancelsDownloadsAndWaitsForReservationRelease(t *testing.T) {
	started, closed := make(chan struct{}), make(chan struct{})
	p := &testPlatform{replies: make(chan string, 2)}
	i := &Inbound{Guard: testGuard{closed: closed}, Handler: func(context.Context, core.Platform, *core.Message) { t.Error("cancelled download delivered") }}
	i.Start()
	i.Dispatch(p, &core.Message{}, 1, func(ctx context.Context, _ int64, _ int) error { close(started); <-ctx.Done(); return ctx.Err() })
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("download did not start")
	}
	i.Stop()
	select {
	case <-closed:
	default:
		t.Fatal("Stop returned with reservation held")
	}
}

func TestFullInboundPreservesControlsAndRepliesBusy(t *testing.T) {
	p := &testPlatform{replies: make(chan string, 1)}
	block, controls := make(chan struct{}), make(chan string, 3)
	i := &Inbound{Guard: testGuard{}, Handler: func(ctx context.Context, _ core.Platform, msg *core.Message) {
		if msg.Content == "normal" {
			select {
			case <-block:
			case <-ctx.Done():
			}
			return
		}
		controls <- msg.Content
	}}
	i.Start()
	defer i.Stop()
	defer close(block)
	for j := 0; j < 32; j++ {
		i.Dispatch(p, &core.Message{Content: "normal"}, 0, nil)
	}
	i.Dispatch(p, &core.Message{Content: "overflow"}, 0, nil)
	i.Dispatch(p, &core.Message{Content: "/stop task", UserID: "owner"}, 0, nil)
	i.Dispatch(p, &core.Message{Content: "/approve code", UserID: "owner"}, 0, nil)
	select {
	case reply := <-p.replies:
		if reply != "busy" {
			t.Fatal(reply)
		}
	case <-time.After(time.Second):
		t.Fatal("missing overload reply")
	}
	wants := map[string]bool{"/stop task": true, "/approve code": true}
	for len(wants) > 0 {
		select {
		case got := <-controls:
			if !wants[got] {
				t.Fatalf("unexpected message admitted: %q", got)
			}
			delete(wants, got)
		case <-time.After(time.Second):
			t.Fatalf("missing control callbacks: %v", wants)
		}
	}
}

func TestMediaOriginsAndNames(t *testing.T) {
	for _, url := range []string{"http://a.alicdn.com/a", "https://alicdn.com.evil/a", "https://user:pass@a.alicdn.com/a", "https://a.alicdn.com:444/a", "https://127.0.0.1/a"} {
		if AllowedURL(url, "alicdn.com") {
			t.Fatal(url)
		}
	}
	if !AllowedURL("https://a.alicdn.com/signed?token=x", "alicdn.com") {
		t.Fatal("official origin rejected")
	}
	for _, name := range []string{"../a", "a/b", "a\\b", "x:stream", "..", ""} {
		if FileName(name) {
			t.Fatal(name)
		}
	}
}
