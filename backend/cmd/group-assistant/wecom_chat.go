package main

import (
	"context"
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	wecomChatHistory = 30 * time.Minute
	wecomChatPoll    = 8 * time.Second
	wecomChatWait    = 5 * time.Second
	wecomChatPause   = 10 * time.Minute
	wecomChatLimit   = 5
)

type wecomChatLine struct {
	at     time.Time
	author string
	text   string
}

type wecomChatReader func(context.Context, time.Time, time.Time) ([]wecomChatLine, error)

// One worker owns this state. Office message handling does not enter this loop.
type wecomChat struct {
	started   time.Time
	locale    *time.Location
	read      wecomChatReader
	draft     func(context.Context, []wecomChatLine) (string, error)
	send      func(context.Context, string) error // nil in observation mode
	preview   func(string)
	selected  func() bool
	reserve   func(time.Time) error
	quotaFile string
	latest    time.Time
	lastDraft time.Time
	lastSend  time.Time
	day       string
	attempts  int
}

func (c *wecomChat) snapshot(ctx context.Context, now time.Time) ([]wecomChatLine, error) {
	from := c.started
	if cutoff := now.Add(-wecomChatHistory); cutoff.After(from) {
		from = cutoff
	}
	lines, err := c.read(ctx, from, now)
	if err != nil {
		return nil, err
	}
	lines = slices.DeleteFunc(lines, func(line wecomChatLine) bool {
		return !line.at.After(from) || line.at.After(now)
	})
	slices.SortStableFunc(lines, func(a, b wecomChatLine) int { return a.at.Compare(b.at) })
	if len(lines) > 40 {
		lines = lines[len(lines)-40:]
	}
	return lines, nil
}

// tick reports a reason for observation without logging conversation text.
func (c *wecomChat) tick(ctx context.Context, now time.Time, clock func() time.Time) (string, error) {
	day := now.In(c.locale).Format(time.DateOnly)
	if c.day != day {
		c.day, c.attempts = day, 0
	}
	if c.attempts >= wecomChatLimit || !c.lastSend.IsZero() && now.Sub(c.lastSend) < wecomChatPause {
		return "", nil
	}
	lines, err := c.snapshot(ctx, now)
	if err != nil {
		return "read", err
	}
	if len(lines) < 2 {
		return "", nil
	}
	last := lines[len(lines)-1]
	age := now.Sub(last.at)
	if age < wecomChatWait || !last.at.After(c.latest) {
		return "", nil
	}
	// shortcut: evaluate at most once for a timestamp, use message IDs when the reader provides stable IDs.
	c.latest = last.at
	if age > 4*wecomChatPoll || last.text == "" || strings.ContainsAny(last.text, "@＠") ||
		strings.HasPrefix(last.text, "/") || lines[len(lines)-2].author == last.author {
		return "", nil
	}
	if c.draft == nil {
		return "candidate", nil
	}
	if !c.lastDraft.IsZero() && now.Sub(c.lastDraft) < time.Minute {
		return "", nil
	}
	c.lastDraft = now
	reply, err := c.draft(ctx, lines)
	reply = strings.TrimSpace(reply)
	if err != nil {
		return "draft", err
	}
	if !validSmallTalkReply(reply) {
		return "", nil
	}
	if c.send == nil {
		if c.preview != nil {
			c.preview(reply)
		}
		return "would_reply", nil
	}
	if !c.selected() {
		return "", nil
	}
	fresh, err := c.snapshot(ctx, clock())
	if err != nil {
		return "recheck", err
	}
	if !slices.Equal(lines, fresh) || ctx.Err() != nil {
		return "", nil
	}
	// A timed-out platform acknowledgement may still have delivered the message.
	sentAt := clock()
	if c.reserve != nil {
		if err := c.reserve(sentAt); err != nil {
			return "quota", err
		}
	}
	c.lastSend = sentAt
	if sentDay := sentAt.In(c.locale).Format(time.DateOnly); c.day != sentDay {
		c.day, c.attempts = sentDay, 0
	}
	c.attempts++
	return "send_attempt", c.send(ctx, reply)
}

func validSmallTalkReply(text string) bool {
	return text != "" && utf8.RuneCountInString(text) <= 70 &&
		strings.IndexFunc(text, unicode.IsControl) == -1 &&
		!strings.ContainsAny(text, "@＠<>[]") && !strings.ContainsRune(text, 0x60) &&
		!strings.Contains(text, "://") && !strings.HasPrefix(text, "/")
}

func (c *wecomChat) run(ctx context.Context, report func(string, error)) {
	c.started = time.Now().UTC()
	c.selected = func() bool { return rand.IntN(10) == 0 }
	ticker := time.NewTicker(wecomChatPoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			clock := func() time.Time { return time.Now().UTC() }
			status, err := c.tick(ctx, clock(), clock)
			if status != "" || err != nil {
				report(status, err)
			}
			if errors.Is(err, errWeComChatPermission) {
				return
			}
		}
	}
}
