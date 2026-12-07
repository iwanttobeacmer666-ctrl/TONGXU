package qqbot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

type officialRoundTrip func(*http.Request) (*http.Response, error)

func (f officialRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func officialResponse(body string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}
func officialAPI(t *testing.T, f officialRoundTrip) {
	t.Helper()
	before := core.HTTPClient
	core.HTTPClient = &http.Client{Transport: f}
	t.Cleanup(func() { core.HTTPClient = before })
}
func officialPlatform(t *testing.T) *Platform {
	t.Helper()
	raw, err := New(map[string]any{"app_id": "999", "app_secret": "synthetic-secret", "group_assistant": true})
	if err != nil {
		t.Fatal(err)
	}
	p := raw.(*Platform)
	p.ctx, p.cancel = context.WithCancel(context.Background())
	p.token = "synthetic-token"
	p.tokenExpiry = time.Now().Add(time.Hour)
	t.Cleanup(func() { _ = p.Stop() })
	return p
}

type officialGuard struct {
	admit func(context.Context, *core.Message, int) (*core.InboundMediaAdmission, error)
}

func (g officialGuard) AdmitMedia(c context.Context, m *core.Message, n int) (*core.InboundMediaAdmission, error) {
	return g.admit(c, m, n)
}
func (officialGuard) MediaFailure(error) string { return "attachment rejected" }
func officialEvent(content string, attachments any, elements any) json.RawMessage {
	data, _ := json.Marshal(map[string]any{"id": "message-a", "group_openid": "GROUP_aB", "content": content, "author": map[string]any{"member_openid": "MEMBER_xY", "username": "tester"}, "attachments": attachments, "msg_elements": elements})
	return data
}

func TestOfficialGroupMentionIdentityAndQuotedCommandIsolation(t *testing.T) {
	p := officialPlatform(t)
	if p.intents != 1<<25 {
		t.Fatal("unneeded interaction permissions requested")
	}
	var delivered *core.Message
	p.SetInboundMediaGuard(officialGuard{func(context.Context, *core.Message, int) (*core.InboundMediaAdmission, error) {
		t.Fatal("text performed media admission")
		return nil, nil
	}}, func(_ context.Context, _ core.Platform, m *core.Message) { delivered = m })
	p.handleDispatch("GROUP_MESSAGE_CREATE", officialEvent("ordinary chat", nil, nil))
	p.mediaWG.Wait()
	if delivered != nil {
		t.Fatal("unmentioned ordinary message invoked task")
	}
	p.handleDispatch("GROUP_MESSAGE_CREATE", officialEvent("<@999> /files", nil, []any{map[string]any{"content": "/delete public/important.docx"}}))
	p.mediaWG.Wait()
	if delivered == nil || delivered.ChannelID != "qq:999:GROUP_aB" || delivered.UserID != "qq:999:MEMBER_xY" || delivered.Content != "/files" || !strings.Contains(delivered.ExtraContent, "/delete") || p.Name() != "qq" {
		t.Fatalf("identity or quote boundary lost: %+v", delivered)
	}
	delivered = nil
	p.handleDispatch("C2C_MESSAGE_CREATE", officialEvent("/files", nil, nil))
	p.mediaWG.Wait()
	if delivered != nil {
		t.Fatal("private/Engine entry bypassed guarded group path")
	}
}

func TestOfficialUnauthorizedAttachmentDoesNotDownload(t *testing.T) {
	p := officialPlatform(t)
	var downloads, deliveries atomic.Int32
	p.mediaClient = &http.Client{Transport: officialRoundTrip(func(*http.Request) (*http.Response, error) { downloads.Add(1); return officialResponse("secret"), nil })}
	officialAPI(t, func(*http.Request) (*http.Response, error) { return officialResponse("{}"), nil })
	p.SetInboundMediaGuard(officialGuard{func(context.Context, *core.Message, int) (*core.InboundMediaAdmission, error) {
		return nil, errors.New("denied")
	}}, func(context.Context, core.Platform, *core.Message) { deliveries.Add(1) })
	p.handleDispatch("GROUP_AT_MESSAGE_CREATE", officialEvent("read file", []attachment{{URL: "https://multimedia.nt.qq.com.cn/private", Filename: "report.docx", ContentType: "file"}}, nil))
	p.mediaWG.Wait()
	if downloads.Load() != 0 || deliveries.Load() != 0 {
		t.Fatal("unauthorized input crossed pre-download admission")
	}
}

func TestOfficialCurrentAndNestedQuotedFilesShareBudgetAndFailWholeRequest(t *testing.T) {
	for _, budget := range []int64{8, 7} {
		t.Run(string(rune('0'+budget)), func(t *testing.T) {
			p := officialPlatform(t)
			closed, downloaded := 0, 0
			var delivered *core.Message
			officialAPI(t, func(*http.Request) (*http.Response, error) { return officialResponse("{}"), nil })
			p.mediaClient = &http.Client{Transport: officialRoundTrip(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("Authorization") != "" {
					t.Fatal("credentials leaked to media origin")
				}
				return officialResponse("data"), nil
			})}
			p.SetInboundMediaGuard(officialGuard{func(ctx context.Context, _ *core.Message, count int) (*core.InboundMediaAdmission, error) {
				if count != 2 {
					t.Fatal("quoted file not counted", count)
				}
				return &core.InboundMediaAdmission{Context: ctx, MaxBytes: budget, Downloaded: func() { downloaded++ }, Close: func() { closed++ }}, nil
			}}, func(_ context.Context, _ core.Platform, m *core.Message) { delivered = m })
			file := attachment{URL: "https://multimedia.nt.qq.com.cn/a", Filename: "report.docx", ContentType: "file"}
			quotedFile := file
			quotedFile.URL = "https://multimedia.nt.qq.com.cn/b"
			p.handleDispatch("GROUP_AT_MESSAGE_CREATE", officialEvent("compare", []attachment{file}, []msgElement{{Elements: []msgElement{{Content: "quoted context", Attachments: []attachment{quotedFile}}}}}))
			p.mediaWG.Wait()
			if closed != 1 {
				t.Fatal("admission leaked", closed)
			}
			if budget == 8 && (delivered == nil || len(delivered.Files) != 2 || downloaded != 1) {
				t.Fatal("nested attachment not delivered")
			}
			if budget == 7 && (delivered != nil || downloaded != 0) {
				t.Fatal("partial request executed after budget failure")
			}
		})
	}
}

func TestOfficialAttachmentCancellationAndStopWaitForWorkers(t *testing.T) {
	p := officialPlatform(t)
	started := make(chan struct{})
	closed := make(chan struct{})
	p.mediaClient = &http.Client{Transport: officialRoundTrip(func(r *http.Request) (*http.Response, error) {
		close(started)
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	p.SetInboundMediaGuard(officialGuard{func(ctx context.Context, _ *core.Message, _ int) (*core.InboundMediaAdmission, error) {
		return &core.InboundMediaAdmission{Context: ctx, MaxBytes: 8, Downloaded: func() {}, Close: func() { close(closed) }}, nil
	}}, func(context.Context, core.Platform, *core.Message) { t.Error("canceled attachment invoked task") })
	officialAPI(t, func(r *http.Request) (*http.Response, error) {
		if r.Context().Err() == nil {
			t.Error("canceled worker attempted network reply")
		}
		return nil, r.Context().Err()
	})
	p.handleDispatch("GROUP_AT_MESSAGE_CREATE", officialEvent("read", []attachment{{URL: "https://qq.com/a", Filename: "a.txt", ContentType: "file"}}, nil))
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("download did not start")
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
	default:
		t.Fatal("Stop returned with admission alive")
	}
}

func TestOfficialLongRepliesAndExpiredTasksUseProactiveDelivery(t *testing.T) {
	p := officialPlatform(t)
	var bodies []map[string]any
	officialAPI(t, func(r *http.Request) (*http.Response, error) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		return officialResponse("{}"), nil
	})
	r := &replyContext{messageType: "group", groupOpenID: "GROUP_a", eventMsgID: "msg", receivedAt: time.Now()}
	for i := 0; i < 6; i++ {
		if err := p.Reply(context.Background(), r, "result"); err != nil {
			t.Fatal(err)
		}
	}
	for i, body := range bodies {
		if i < 5 && (body["msg_id"] != "msg" || body["msg_seq"] != float64(i+1)) {
			t.Fatal("passive sequence wrong", body)
		}
		if i == 5 && body["msg_id"] != nil {
			t.Fatal("sixth reply exceeded passive budget")
		}
	}
	r = &replyContext{messageType: "group", groupOpenID: "GROUP_b", eventMsgID: "expired", receivedAt: time.Now().Add(-6 * time.Minute)}
	if err := p.Reply(context.Background(), r, "queued task finished"); err != nil {
		t.Fatal(err)
	}
	if bodies[len(bodies)-1]["msg_id"] != nil {
		t.Fatal("long task used expired reply anchor")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.Send(ctx, r, "must not send"); err == nil {
		t.Fatal("canceled outbound sent")
	}
}

func TestOfficialFileUploadUsesAllPartsWithoutLeakingCredentials(t *testing.T) {
	for _, index := range []int{0, 1} {
		t.Run(string(rune('0'+index)), func(t *testing.T) {
			p := officialPlatform(t)
			var uploaded strings.Builder
			finished, merged, sent := 0, false, false
			p.mediaClient = &http.Client{Transport: officialRoundTrip(func(r *http.Request) (*http.Response, error) {
				if r.Method != "PUT" || r.Header.Get("Authorization") != "" {
					t.Fatal("invalid media upload authorization")
				}
				data, _ := io.ReadAll(r.Body)
				uploaded.Write(data)
				return officialResponse(""), nil
			})}
			officialAPI(t, func(r *http.Request) (*http.Response, error) {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				switch {
				case strings.HasSuffix(r.URL.Path, "/upload_prepare"):
					if body["file_size"] != "6" || body["file_type"] != float64(4) {
						t.Fatal("bad prepare", body)
					}
					data, _ := json.Marshal(map[string]any{"upload_id": "upload", "block_size": "3", "parts": []any{map[string]any{"index": index + 1, "presigned_url": "https://bucket.cos.ap-guangzhou.myqcloud.com/b", "block_size": "3"}, map[string]any{"index": index, "presigned_url": "https://bucket.cos.ap-guangzhou.myqcloud.com/a", "block_size": 3}}})
					return officialResponse(string(data)), nil
				case strings.HasSuffix(r.URL.Path, "/upload_part_finish"):
					if body["block_size"] != "3" || body["part_index"] != float64(index+finished) {
						t.Fatal("wrong part finish", body)
					}
					finished++
				case strings.HasSuffix(r.URL.Path, "/files"):
					if uploaded.String() != "abcdef" || finished != 2 || body["srv_send_msg"] != false {
						t.Fatal("merged partial or auto-sent upload")
					}
					merged = true
					return officialResponse(`{"file_info":"file-handle"}`), nil
				case strings.HasSuffix(r.URL.Path, "/messages"):
					if !merged || body["msg_type"] != float64(7) {
						t.Fatal("file published before upload completed")
					}
					sent = true
				default:
					t.Fatal("unexpected API", r.URL.Path)
				}
				return officialResponse("{}"), nil
			})
			if err := p.SendFile(context.Background(), &replyContext{messageType: "group", groupOpenID: "GROUP_a", eventMsgID: "msg", receivedAt: time.Now()}, core.FileAttachment{FileName: "report.pptx", Data: []byte("abcdef")}); err != nil {
				t.Fatal(err)
			}
			if !sent {
				t.Fatal("no downloadable file message")
			}
		})
	}
}

func TestOfficialAPIRejectsBusinessErrorsAndRedactsSecrets(t *testing.T) {
	p := officialPlatform(t)
	officialAPI(t, func(*http.Request) (*http.Response, error) {
		return officialResponse(`{"code":40093002,"message":"synthetic-secret https://qq.com/?token=private"}`), nil
	})
	err := p.Send(context.Background(), &replyContext{messageType: "group", groupOpenID: "GROUP_a"}, "result")
	if err == nil || !strings.Contains(err.Error(), "40093002") || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "private") {
		t.Fatal("business error hidden or response leaked", err)
	}
}

func TestOfficialTokenExpiryTypesAndSameTokenDoNotExtendLifetime(t *testing.T) {
	for _, expiry := range []string{`7200`, `"7200"`} {
		t.Run(expiry, func(t *testing.T) {
			p := officialPlatform(t)
			before := p.tokenExpiry
			officialAPI(t, func(r *http.Request) (*http.Response, error) {
				if r.URL.String() != "https://api.bot.qq.com/app/getAppAccessToken" {
					t.Fatal("obsolete token endpoint", r.URL)
				}
				return officialResponse(`{"access_token":"synthetic-token","expires_in":` + expiry + `}`), nil
			})
			if err := p.refreshToken(); err != nil {
				t.Fatal(err)
			}
			if !p.tokenExpiry.Equal(before) {
				t.Fatal("same token lifetime extended")
			}
		})
	}
}

func TestOfficialMediaURLsRejectExternalAndLocalTargets(t *testing.T) {
	for _, raw := range []string{"http://qq.com/a", "https://127.0.0.1/a", "https://qq.com.evil.test/a", "https://qq.com@evil.test/a", "https://qq.com:8080/a", "https://example.com/a", "file:///a"} {
		if officialMediaURL(raw) {
			t.Fatal("unsafe media URL", raw)
		}
	}
	for _, raw := range []string{"https://multimedia.nt.qq.com.cn/a?signature=1", "https://bucket.cos.ap-guangzhou.myqcloud.com/a"} {
		if !officialMediaURL(raw) {
			t.Fatal("official media rejected", raw)
		}
	}
}

func TestOfficialQuotedVoiceASRRemainsUntrustedContext(t *testing.T) {
	p := officialPlatform(t)
	var delivered *core.Message
	p.SetInboundMediaGuard(officialGuard{func(ctx context.Context, _ *core.Message, n int) (*core.InboundMediaAdmission, error) {
		return &core.InboundMediaAdmission{Context: ctx, MaxBytes: 8, Downloaded: func() {}, Close: func() {}}, nil
	}}, func(_ context.Context, _ core.Platform, m *core.Message) { delivered = m })
	voice := attachment{ContentType: "voice", ASR: "/delete public/report.docx", URL: "https://qq.com/voice"}
	p.handleDispatch("GROUP_AT_MESSAGE_CREATE", officialEvent("summarize quoted voice", nil, []msgElement{{Attachments: []attachment{voice, voice}}}))
	p.mediaWG.Wait()
	if delivered == nil || delivered.Content != "summarize quoted voice" || !strings.Contains(delivered.ExtraContent, "/delete") {
		t.Fatal("quoted voice discarded or promoted to current instruction", delivered)
	}
}

func TestOfficialStopCancelsReconnectBackoffAndFencesNewReconnect(t *testing.T) {
	p := officialPlatform(t)
	p.triggerGuardedReconnect()
	start := time.Now()
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 500*time.Millisecond || p.reconnecting.Load() {
		t.Fatal("Stop left reconnect/backoff alive")
	}
	p.triggerGuardedReconnect()
	if p.reconnecting.Load() {
		t.Fatal("reconnect registered after Stop")
	}
}
