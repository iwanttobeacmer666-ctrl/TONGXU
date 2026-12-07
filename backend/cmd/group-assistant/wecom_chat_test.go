package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/groupassistant"
)

func TestWeComChatTick(t *testing.T) {
	now := time.Date(2026, 11, 29, 21, 5, 0, 0, time.UTC)
	started := now.Add(-15 * time.Minute)
	for _, tc := range []struct {
		name     string
		latest   string
		reply    string
		missed   bool
		followup bool
		observe  bool
		limited  bool
		old      bool
		delivery error
		want     string
	}{
		{name: "sends once", want: "send_attempt"},
		{name: "mentions stay out of small talk", latest: "@同序 整理文件"},
		{name: "model can stay silent", reply: " "},
		{name: "rejects commands and mentions", reply: "@all 更新"},
		{name: "random miss", missed: true},
		{name: "rechecks after a new answer", followup: true},
		{name: "observation never sends", observe: true, want: "would_reply"},
		{name: "observation shows eligible previews without a lottery", observe: true, missed: true, want: "would_reply"},
		{name: "daily limit", limited: true},
		{name: "no messages before starting", old: true},
		{name: "ambiguous delivery still counts", delivery: errors.New("timeout"), want: "send_attempt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := tc.latest
			if text == "" {
				text = "下雨还去吗？"
			}
			lines := []wecomChatLine{
				{now.Add(-10 * time.Second), "a", "北街离地铁近"},
				{now.Add(-9 * time.Second), "b", text},
			}
			if tc.old {
				lines[0].at, lines[1].at = started.Add(-2*time.Second), started
			}
			var reads, drafts, sends int
			worker := &wecomChat{started: started, locale: time.UTC, selected: func() bool { return !tc.missed }}
			worker.read = func(_ context.Context, since, _ time.Time) ([]wecomChatLine, error) {
				reads++
				result := slices.Clone(lines)
				if tc.followup && reads == 2 {
					result = append(result, wecomChatLine{now.Add(-time.Second), "a", "那就去北街吧"})
				}
				if !since.Equal(started) {
					t.Fatalf("unexpected history start: %v", since)
				}
				return result, nil
			}
			worker.draft = func(_ context.Context, context []wecomChatLine) (string, error) {
				drafts++
				if len(context) != 2 {
					t.Fatalf("unexpected context: %v", context)
				}
				if tc.reply != "" {
					return tc.reply, nil
				}
				return "那我投北街一票。", nil
			}
			if !tc.observe {
				worker.send = func(_ context.Context, text string) error {
					sends++
					return tc.delivery
				}
			}
			if tc.limited {
				worker.day, worker.attempts = now.Format(time.DateOnly), wecomChatLimit
			}
			clock := func() time.Time { return now }
			status, err := worker.tick(context.Background(), now, clock)
			if status != tc.want || !errors.Is(err, tc.delivery) || (sends == 1) != (tc.want == "send_attempt") {
				t.Fatalf("status=%q err=%v sends=%d", status, err, sends)
			}
			if (tc.old || tc.latest != "" || tc.limited) && drafts != 0 {
				t.Fatalf("ineligible message reached draft")
			}
			if tc.missed && drafts != 1 {
				t.Fatal("random selection must follow the semantic check")
			}
			status, err = worker.tick(context.Background(), now.Add(time.Second), clock)
			if status != "" || err != nil || sends > 1 {
				t.Fatalf("repolled the same message: %q %v", status, err)
			}
		})
	}
}

func TestWeComChatSnapshotStartsFreshAfterRestart(t *testing.T) {
	restart := time.Date(2026, 11, 29, 21, 5, 0, 0, time.UTC)
	previous := wecomChatLine{restart.Add(-time.Second), "a", "上次运行的消息"}
	current := wecomChatLine{restart.Add(time.Second), "b", "本次运行的消息"}
	read := func(context.Context, time.Time, time.Time) ([]wecomChatLine, error) {
		// Simulate an upstream reader returning old and new messages together.
		return []wecomChatLine{previous, current}, nil
	}
	for _, tc := range []struct {
		started time.Time
		want    []wecomChatLine
	}{
		{restart.Add(-time.Minute), []wecomChatLine{previous, current}},
		{restart, []wecomChatLine{current}},
	} {
		worker := &wecomChat{started: tc.started, read: read}
		lines, err := worker.snapshot(context.Background(), restart.Add(2*time.Second))
		if err != nil || !slices.Equal(lines, tc.want) {
			t.Fatalf("started %v: got %v, %v; want %v", tc.started, lines, err, tc.want)
		}
	}
}

func TestWeComChatReaderBoundsAndSamples(t *testing.T) {
	zone := time.FixedZone("reader", 8*3600)
	sample := `{"messages":[
		{"userid":"member-a","send_time":"2026-11-29 19:00:00","msg_type":"text","text":{"content":"北街见"}},
		{"userid":"member-b","send_time":"2026-11-29 19:00:01","msg_type":"file","file":{"media_id":"ignored"}}
	],"has_more":true}`
	lines, err := parseWeComChat([]byte(sample), zone)
	if err != nil || len(lines) != 2 || lines[0].text != "北街见" || lines[0].at.Hour() != 11 || lines[1].text != "" {
		t.Fatalf("parsed lines: %+v, %v", lines, err)
	}
	if _, err := parseWeComChat([]byte(`{"errcode":853006}`), zone); !errors.Is(err, errWeComChatRead) {
		t.Fatalf("provider error accepted: %v", err)
	}
	if !wecomChatPermissionDenied([]byte(`{"error":{"code":853006}}`)) {
		t.Fatal("the CLI permission failure was not recognized")
	}
	out := limitedChatOutput{remaining: 2}
	if _, err := out.Write([]byte("abc")); !errors.Is(err, errWeComChatRead) || out.buffer.Len() != 0 {
		t.Fatalf("oversized provider output accepted: %v", err)
	}
}

func TestWeComChatGroupsExposeOnlyGroupMetadata(t *testing.T) {
	groups, err := parseWeComReaderGroups([]byte(`{"chats":[{"chat_id":"group-id","chat_name":"原名\n第二行","last_msg_time":"2026-12-01 09:45:00","messages":["private text"]},{"chat_id":""}]}`))
	if err != nil || len(groups) != 1 || groups[0].ID != "group-id" || groups[0].Name != "原名 第二行" {
		t.Fatalf("unexpected group metadata: %+v, %v", groups, err)
	}
	serialized, err := json.Marshal(groups)
	if err != nil || strings.Contains(string(serialized), "private text") {
		t.Fatalf("group discovery returned message contents: %s %v", serialized, err)
	}
}

func TestWeComChatTextModelOnlySeesSelectedText(t *testing.T) {
	choice := groupassistant.GroupSettings{Model: "fixture", Effort: "low"}
	var workspace string
	runner := fakeWeComDraft(func(_ context.Context, snapshot *groupassistant.Snapshot, prompt string) (string, error) {
		workspace = snapshot.Dir
		if snapshot.Settings != choice || snapshot.ResumeID != "" || snapshot.Approve != nil || len(snapshot.DynamicTools) != 0 {
			t.Errorf("incorrect draft boundary: %+v", snapshot)
		}
		if !strings.Contains(prompt, "北街") || strings.Contains(prompt, "opaque-user") || strings.Contains(prompt, "PRIVATE") {
			t.Errorf("incorrect transcript: %q", prompt)
		}
		return "下雨就北街见。", nil
	})
	out, err := wecomConfiguredDraft(runner, t.TempDir(), choice)(context.Background(), []wecomChatLine{
		{author: "opaque-user", text: "@同序 PRIVATE"},
		{author: "opaque-user", text: "北街"},
	})
	if err != nil || out != "下雨就北街见。" {
		t.Fatalf("unexpected model response: %q %v", out, err)
	}
	if _, err := os.Stat(workspace); !os.IsNotExist(err) {
		t.Fatalf("draft workspace was not cleaned: %v", err)
	}
}

type fakeWeComDraft func(context.Context, *groupassistant.Snapshot, string) (string, error)

func (f fakeWeComDraft) DraftText(ctx context.Context, snapshot *groupassistant.Snapshot, prompt string) (string, error) {
	return f(ctx, snapshot, prompt)
}

func TestWeComChatCatalogBeforeCodexLogin(t *testing.T) {
	configured := filepath.Join(t.TempDir(), "login")
	workspace := t.TempDir()
	home, temporary, err := codexCatalogHome(configured, workspace)
	if err != nil || !temporary || home != filepath.Join(workspace, "catalog-home") {
		t.Fatalf("temporary catalog home: %q %t %v", home, temporary, err)
	}
	if _, err := os.Stat(configured); !os.IsNotExist(err) {
		t.Fatalf("catalog query created the bot login directory: %v", err)
	}
	if err := os.Mkdir(configured, 0700); err != nil {
		t.Fatal(err)
	}
	home, temporary, err = codexCatalogHome(configured, workspace)
	if err != nil || temporary || home != configured {
		t.Fatalf("existing login directory changed: %q %t %v", home, temporary, err)
	}
}

func TestWeComChatQuotaSurvivesRestart(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	now := time.Date(2026, 11, 29, 21, 0, 0, 0, time.UTC)
	for _, at := range []time.Time{now.Add(-24 * time.Hour), now.Add(-time.Minute)} {
		if err := appendWeComChatQuota(root, wecomChatQuota, at); err != nil {
			t.Fatal(err)
		}
	}
	c := &wecomChat{locale: time.UTC}
	if err := c.restoreQuota(root, now); err != nil || c.attempts != 1 || !c.lastSend.Equal(now.Add(-time.Minute)) {
		t.Fatalf("unexpected restored quota: %d %v %v", c.attempts, c.lastSend, err)
	}
	if err := appendWeComChatQuota(root, "group-a.log", now); err != nil {
		t.Fatal(err)
	}
	a, b := &wecomChat{locale: time.UTC, quotaFile: "group-a.log"}, &wecomChat{locale: time.UTC, quotaFile: "group-b.log"}
	if err := a.restoreQuota(root, now); err != nil {
		t.Fatal(err)
	}
	if err := b.restoreQuota(root, now); err != nil || a.attempts != 2 || b.attempts != 1 {
		t.Fatalf("new group quotas must be independent: %d %d %v", a.attempts, b.attempts, err)
	}
}

func TestWeComChatTracksPendingGroupsSeparately(t *testing.T) {
	t.Setenv("CC_GROUP_BOT_ID", "fixture-bot")
	cfg := settings{Config: groupassistant.Config{BoundaryVerified: true}, WeComChat: &wecomChatSettings{
		BotID: "fixture-bot", Groups: []wecomChatGroup{
			{Group: "first", Mode: "observe"},
			{Group: "second", Mode: "reply"},
		},
	}}
	if err := cfg.WeComChat.validate(); err != nil {
		t.Fatal(err)
	}
	progress := &wecomChatProgress{}
	wait := startWeComChat(t.Context(), cfg, nil, nil, slog.Default(), nil, progress)
	wait()
	status := progress.snapshot()
	if len(status) != 2 || status[0].Group != "first" || status[0].State != "authorization" || status[0].ModelPending ||
		status[1].Group != "second" || status[1].State != "authorization" || !status[1].ModelPending {
		t.Fatalf("authorization and model readiness must be scoped to each group: %+v", status)
	}
}

type wecomChatTestPlatform struct {
	core.Platform
	session, sent string
}

func (*wecomChatTestPlatform) Name() string { return "wecom" }

func (p *wecomChatTestPlatform) ReconstructReplyCtx(session string) (any, error) {
	p.session = session
	return session, nil
}

func (p *wecomChatTestPlatform) Send(_ context.Context, reply any, text string) error {
	if reply != p.session {
		return errors.New("wrong destination context")
	}
	p.sent = text
	return nil
}

func TestWeComChatSenderChecksLiveGroupBeforeDelivery(t *testing.T) {
	p := &wecomChatTestPlatform{}
	active := false
	send, err := wecomChatSender([]core.Platform{p}, "test-group", func(group string) bool {
		return active && group == "test-group"
	})
	if err != nil || p.session != "wecom:test-group:smalltalk" {
		t.Fatalf("incorrect reply route: %q %v", p.session, err)
	}
	if err := send(context.Background(), "不应发送"); err == nil || p.sent != "" {
		t.Fatal("disabled group received a message")
	}
	active = true
	if err := send(context.Background(), "下雨就去北街。"); err != nil || p.sent != "下雨就去北街。" {
		t.Fatalf("enabled group did not receive the reply: %q %v", p.sent, err)
	}
}
