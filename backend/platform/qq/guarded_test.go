package qq

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/gorilla/websocket"
)

type testGuard struct {
	deny                      bool
	calls, closed, downloaded atomic.Int32
}

func (g *testGuard) AdmitMedia(ctx context.Context, _ *core.Message, _ int) (*core.InboundMediaAdmission, error) {
	g.calls.Add(1)
	if g.deny {
		return nil, errors.New("denied")
	}
	return &core.InboundMediaAdmission{Context: ctx, MaxBytes: 8, Close: func() { g.closed.Add(1) }, Downloaded: func() { g.downloaded.Add(1) }}, nil
}
func (*testGuard) MediaFailure(error) string { return "media failed" }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func guardedFixture(t *testing.T, g *testGuard) (*Platform, chan *core.Message) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	p := &Platform{guarded: true, accountID: "999", ctx: ctx, cancel: cancel, inboundSlots: make(chan struct{}, 6), pendingFiles: map[string]pendingQQFile{}}
	delivered := make(chan *core.Message, 10)
	p.SetInboundMediaGuard(g, func(_ context.Context, _ core.Platform, m *core.Message) { delivered <- m })
	t.Cleanup(func() { p.Stop() })
	return p, delivered
}
func groupEvent(mid int64, segments ...any) map[string]any {
	return map[string]any{"post_type": "message", "message_type": "group", "self_id": float64(999), "user_id": float64(456), "group_id": float64(123), "message_id": float64(mid), "message": segments}
}
func seg(kind string, data map[string]any) any { return map[string]any{"type": kind, "data": data} }
func mention() any                             { return seg("at", map[string]any{"qq": "999"}) }
func text(value string) any                    { return seg("text", map[string]any{"text": value}) }
func awaitMessage(t *testing.T, ch chan *core.Message) *core.Message {
	t.Helper()
	select {
	case m := <-ch:
		return m
	case <-time.After(2 * time.Second):
		t.Fatal("no message delivered")
		return nil
	}
}

func TestQQGuardedRequiresRealMentionAndStableAccount(t *testing.T) {
	p, got := guardedFixture(t, &testGuard{})
	for _, event := range []map[string]any{
		groupEvent(1, text("@bot hello")), groupEvent(2, seg("at", map[string]any{"qq": "all"}), text("hello")),
		groupEvent(3, seg("at", map[string]any{"qq": "888"}), text("hello")),
	} {
		p.handleGuardedMessage(event)
	}
	bad := groupEvent(4, mention(), text("hello"))
	bad["self_id"] = float64(888)
	p.handleGuardedMessage(bad)
	self := groupEvent(5, mention(), text("hello"))
	self["user_id"] = float64(999)
	p.handleGuardedMessage(self)
	private := groupEvent(6, mention(), text("hello"))
	private["message_type"] = "private"
	p.handleGuardedMessage(private)
	raw := groupEvent(7)
	raw["message"] = "[CQ:at,qq=999]hello"
	p.handleGuardedMessage(raw)
	p.handleGuardedMessage(groupEvent(8, mention(), text("hello")))
	m := awaitMessage(t, got)
	if m.UserID != "qq:999:456" || m.ChannelID != "qq:999:123" || m.Content != "hello" {
		t.Fatal(m)
	}
	p.handleGuardedMessage(groupEvent(8, mention(), text("duplicate")))
	p.handleGuardedMessage(groupEvent(9, text("/whoami")))
	if m = awaitMessage(t, got); m.Content != "/whoami" {
		t.Fatal(m)
	}
	p.Stop()
	select {
	case extra := <-got:
		t.Fatal("unexpected dispatch", extra)
	default:
	}
}

func TestQQGuardedAdmissionPrecedesDownloadAndEnforcesBudget(t *testing.T) {
	for _, deny := range []bool{true, false} {
		t.Run(map[bool]string{true: "denied", false: "allowed"}[deny], func(t *testing.T) {
			guard := &testGuard{deny: deny}
			p, got := guardedFixture(t, guard)
			var downloads atomic.Int32
			p.mediaClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				downloads.Add(1)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("file"))}, nil
			})}
			p.handleGuardedMessage(groupEvent(10, mention(), text("read"), seg("file", map[string]any{"name": "a.txt", "url": "https://multimedia.nt.qq.com.cn/file"})))
			if !deny {
				m := awaitMessage(t, got)
				if len(m.Files) != 1 || string(m.Files[0].Data) != "file" {
					t.Fatal(m)
				}
			}
			p.Stop()
			if guard.calls.Load() != 1 || deny && downloads.Load() != 0 || !deny && (downloads.Load() != 1 || guard.closed.Load() != 1 || guard.downloaded.Load() != 1) {
				t.Fatal("admission/download lifecycle", guard.calls.Load(), downloads.Load(), guard.closed.Load())
			}
		})
	}
	p, _ := guardedFixture(t, &testGuard{})
	p.mediaClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("123456789"))}, nil
	})}
	if _, _, err := p.fetchGuarded(context.Background(), nil, qqMedia{kind: "file", name: "a.txt", url: "https://multimedia.nt.qq.com.cn/file"}, 8); err == nil {
		t.Fatal("unbounded media read")
	}
	for _, raw := range []string{"file:///C:/secret", "http://127.0.0.1/file", "https://qq.com.attacker.example/file", "https://user:secret@qq.com/file"} {
		if qqDownloadURL(raw) {
			t.Fatal("unsafe URL", raw)
		}
	}
}

func TestQQGuardedUploadedFilesAreReferencesOnly(t *testing.T) {
	g := &testGuard{}
	p, got := guardedFixture(t, g)
	event := groupEvent(1)
	event["post_type"] = "notice"
	event["notice_type"] = "group_upload"
	event["file"] = map[string]any{"id": "ref", "name": "a.txt"}
	p.handleGuardedMessage(event)
	if g.calls.Load() != 0 || len(got) != 0 || len(p.pendingFiles) != 1 {
		t.Fatal("upload started work without @ request")
	}
	p.handleGuardedMessage(groupEvent(2, text("@bot /file summarize")))
	if g.calls.Load() != 0 {
		t.Fatal("fake mention started download")
	}
}

func TestQQGuardedConnectionAuthenticatesAndStopsDuringRetry(t *testing.T) {
	var connections atomic.Int32
	upgrade := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("missing gateway auth")
			return
		}
		conn, err := upgrade.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		connections.Add(1)
		var request map[string]any
		if conn.ReadJSON(&request) != nil {
			return
		}
		if request["action"] != "get_login_info" {
			t.Error(request)
			return
		}
		conn.WriteJSON(map[string]any{"status": "ok", "retcode": 0, "echo": "identity", "data": map[string]any{"user_id": 999}})
		payload := groupEvent(80, mention(), text("hello"))
		conn.WriteJSON(payload)
		for {
			var raw json.RawMessage
			if conn.ReadJSON(&raw) != nil {
				return
			}
		}
	}))
	p0, err := New(map[string]any{"group_assistant": true, "account_id": "999", "token": "test-token", "ws_url": "ws" + strings.TrimPrefix(server.URL, "http")})
	if err != nil {
		t.Fatal(err)
	}
	p := p0.(*Platform)
	got := make(chan *core.Message, 2)
	p.SetInboundMediaGuard(&testGuard{}, func(_ context.Context, _ core.Platform, m *core.Message) { got <- m })
	if err = p.Start(nil); err != nil {
		t.Fatal(err)
	}
	awaitMessage(t, got)
	if state, _ := p.ConnectionStatus(); state != "connected" {
		t.Fatal(state)
	}
	p.mu.Lock()
	p.conn.Close()
	p.mu.Unlock()
	deadline := time.Now().Add(4 * time.Second)
	for connections.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if connections.Load() < 2 {
		t.Error("gateway did not reconnect")
	}
	p.Stop()
	server.Close()
	done := make(chan struct{})
	go func() { p.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Stop blocked")
	}
}

func TestQQGuardedFileReferenceDownloadAndResultRoundTrip(t *testing.T) {
	upgrade := websocket.Upgrader{}
	var fetched, uploaded, sent atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrade.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			var req struct {
				Action, Echo string
				Params       map[string]any
			}
			if conn.ReadJSON(&req) != nil {
				return
			}
			var data any = map[string]any{}
			switch req.Action {
			case "get_login_info":
				data = map[string]any{"user_id": 999}
			case "get_group_file_url":
				if req.Params["group_id"] != "123" || req.Params["file_id"] != "own-file-ref" {
					t.Error("incorrect file URL parameters", req.Params)
				}
				fetched.Add(1)
				data = map[string]any{"url": "https://multimedia.nt.qq.com.cn/file"}
			case "upload_group_file":
				if req.Params["name"] != "result.txt" || req.Params["file"] != "base64://b2s=" {
					t.Error("incorrect result file", req.Params)
				}
				uploaded.Add(1)
			case "send_group_msg":
				segments, ok := req.Params["message"].([]any)
				if !ok || len(segments) != 1 {
					t.Error("reply was not plain text", req.Params)
				} else {
					segment := segments[0].(map[string]any)
					if segment["type"] != "text" {
						t.Error("CQ text interpreted as an action")
					}
				}
				sent.Add(1)
			default:
				t.Error("unexpected API", req.Action)
			}
			if conn.WriteJSON(map[string]any{"status": "ok", "retcode": 0, "echo": req.Echo, "data": data}) != nil {
				return
			}
			if req.Action == "get_login_info" {
				event := groupEvent(100)
				event["post_type"] = "notice"
				event["notice_type"] = "group_upload"
				event["file"] = map[string]any{"id": "own-file-ref", "name": "input.txt"}
				conn.WriteJSON(event)
				conn.WriteJSON(groupEvent(101, mention(), text("/file summarize")))
			}
		}
	}))
	defer server.Close()
	p0, err := New(map[string]any{"group_assistant": true, "account_id": "999", "token": "test-token", "ws_url": "ws" + strings.TrimPrefix(server.URL, "http")})
	if err != nil {
		t.Fatal(err)
	}
	p := p0.(*Platform)
	defer p.Stop()
	p.mediaClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("input"))}, nil
	})}
	done := make(chan error, 1)
	p.SetInboundMediaGuard(&testGuard{}, func(ctx context.Context, _ core.Platform, m *core.Message) {
		if m.Content != "summarize" || len(m.Files) != 1 || m.Files[0].FileName != "input.txt" || string(m.Files[0].Data) != "input" {
			done <- errors.New("file request not delivered intact")
			return
		}
		if err := p.SendFile(ctx, m.ReplyCtx, core.FileAttachment{FileName: "result.txt", Data: []byte("ok")}); err != nil {
			done <- err
			return
		}
		done <- p.Send(ctx, m.ReplyCtx, "[CQ:at,qq=all]")
	})
	if err = p.Start(nil); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("file round trip did not finish")
	}
	if fetched.Load() != 1 || uploaded.Load() != 1 || sent.Load() != 1 {
		t.Fatal(fetched.Load(), uploaded.Load(), sent.Load())
	}
}

func TestQQGuardedStopCancelsAttachmentAndReleasesAdmission(t *testing.T) {
	g := &testGuard{}
	p, got := guardedFixture(t, g)
	started := make(chan struct{})
	p.mediaClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		close(started)
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	p.handleGuardedMessage(groupEvent(11, mention(), text("read"), seg("file", map[string]any{"name": "a.txt", "url": "https://multimedia.nt.qq.com.cn/file"})))
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("download did not start")
	}
	done := make(chan struct{})
	go func() { p.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Stop did not cancel download")
	}
	if g.closed.Load() != 1 || len(got) != 0 {
		t.Fatal("cancelled media delivered or reservation leaked")
	}
}

func TestQQMediaGuardCannotStartLegacyUnguardedDownloads(t *testing.T) {
	p := &Platform{wsURL: "ws://127.0.0.1:1"}
	p.SetInboundMediaGuard(&testGuard{}, func(context.Context, core.Platform, *core.Message) {})
	if err := p.Start(nil); err == nil || !strings.Contains(err.Error(), "guarded group mode") {
		t.Fatal("legacy download path accepted admission contract", err)
	}
}
