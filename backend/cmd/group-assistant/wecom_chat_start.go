package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/groupassistant"
)

const wecomChatQuota = "wecom-chat-quota.log"

type wecomChatStatus struct {
	Group, Mode, State, Event, Preview string
	Recent                             int
	ModelPending                       bool
}

type wecomChatProgress struct {
	mu     sync.Mutex
	groups []wecomChatStatus
}

func (p *wecomChatProgress) snapshot() []wecomChatStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.groups)
}

func (p *wecomChatProgress) publish(status wecomChatStatus) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, group := range p.groups {
		if group.Group == status.Group {
			p.groups[i] = status
			return
		}
	}
	p.groups = append(p.groups, status)
}

func startWeComChat(ctx context.Context, cfg settings, service *groupassistant.Service, connections *connectionSet, logger *slog.Logger, runner groupassistant.TextDraftRunner, progress *wecomChatProgress) func() {
	opts := cfg.WeComChat
	if opts == nil || opts.BotID != os.Getenv("CC_GROUP_BOT_ID") || !cfg.BoundaryVerified || cfg.OwnerOnly {
		return func() {}
	}
	agent := cfg.Agent
	if agent == "" {
		agent = "codex"
	}
	var draft func(context.Context, []wecomChatLine) (string, error)
	if runner != nil && opts.Model != "" && opts.Agent == agent {
		draft = wecomConfiguredDraft(runner, cfg.WorkDir, groupassistant.GroupSettings{Model: opts.Model, Effort: opts.Effort})
	}
	waits := make([]func(), 0, len(opts.groups()))
	for _, group := range opts.groups() {
		waits = append(waits, startWeComChatGroup(ctx, cfg, group, service, connections, logger, draft, progress))
	}
	return func() {
		for _, wait := range waits {
			wait()
		}
	}
}

func startWeComChatGroup(ctx context.Context, cfg settings, group wecomChatGroup, service *groupassistant.Service, connections *connectionSet, logger *slog.Logger, draft func(context.Context, []wecomChatLine) (string, error), progress *wecomChatProgress) func() {
	done := func() {}
	opts := *cfg.WeComChat
	opts.ReadChatID = group.ReadChatID
	status := wecomChatStatus{Group: group.Group, Mode: group.Mode, State: "waiting", ModelPending: (group.Mode == "reply" || group.Preview) && draft == nil}
	publish := func() { progress.publish(status) }
	if group.ReadChatID == "" {
		status.State = "authorization"
		publish()
		return done
	}
	publish()
	var previewAt time.Time
	loc, err := time.LoadLocation(cfg.Timezone)
	if err != nil {
		return done
	}
	worker := &wecomChat{locale: loc}
	worker.read = func(ctx context.Context, from, to time.Time) ([]wecomChatLine, error) {
		if !service.GroupEnabled(group.Group) {
			status.State, status.Recent, status.Event = "group_disabled", 0, ""
			status.Preview = ""
			publish()
			return nil, nil
		}
		lines, err := opts.read(ctx, from, to)
		if time.Since(previewAt) >= wecomChatHistory {
			status.Preview = ""
		}
		status.State, status.Recent = "ready", len(lines)
		if err != nil {
			status.State, status.Recent = "unavailable", 0
			status.Preview = ""
			if errors.Is(err, errWeComChatPermission) {
				status.State = "permission"
			}
		}
		publish()
		return lines, err
	}
	var state *os.Root
	if draft != nil && (group.Mode == "reply" || group.Preview) {
		worker.draft = func(ctx context.Context, lines []wecomChatLine) (string, error) {
			if !service.GroupEnabled(group.Group) {
				return "", nil
			}
			return draft(ctx, lines)
		}
	}
	if group.Mode == "reply" && worker.draft != nil {
		worker.send, err = wecomChatSender(connections.platforms, group.Group, service.GroupEnabled)
		if err != nil {
			logger.Warn("WeCom small talk unavailable: send connection missing")
			status.State = "unavailable"
			publish()
			return done
		}
		worker.quotaFile = fmt.Sprintf("wecom-chat-quota-%x.log", sha256.Sum256([]byte(group.Group)))
		state, err = os.OpenRoot(cfg.StateDir)
		if err != nil || worker.restoreQuota(state, time.Now()) != nil {
			if state != nil {
				_ = state.Close()
			}
			logger.Warn("WeCom small talk unavailable: quota state could not be read")
			status.State = "quota"
			publish()
			return done
		}
		worker.reserve = func(at time.Time) error { return appendWeComChatQuota(state, worker.quotaFile, at) }
	} else if group.Mode == "observe" && worker.draft != nil {
		worker.preview = func(text string) {
			status.Preview, previewAt = text, time.Now()
		}
	}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		if state != nil {
			defer state.Close()
		}
		var lastErr string
		worker.run(ctx, func(event string, err error) {
			if err != nil {
				// Do not log identifiers, response bodies, or conversation text.
				if lastErr != err.Error() && ctx.Err() == nil {
					logger.Warn("WeCom small talk step failed", "stage", event,
						"account_read_unavailable", errors.Is(err, errWeComChatPermission))
				}
				lastErr = err.Error()
				status.Event = event + "_failed"
				publish()
				return
			}
			lastErr = ""
			status.Event = event
			publish()
			logger.Info("WeCom small talk", "result", event)
		})
	}()
	return func() { <-finished }
}

func wecomChatSender(platforms []core.Platform, group string, enabled func(string) bool) (func(context.Context, string) error, error) {
	for _, platform := range platforms {
		reconstruct, ok := platform.(core.ReplyContextReconstructor)
		if platform.Name() != "wecom" || !ok {
			continue
		}
		reply, err := reconstruct.ReconstructReplyCtx("wecom:" + group + ":smalltalk")
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, text string) error {
			if !enabled(group) {
				return errors.New("WeCom small talk group disabled")
			}
			return platform.Send(ctx, reply, text)
		}, nil
	}
	return nil, errors.New("WeCom send connection unavailable")
}

func (c *wecomChat) restoreQuota(root *os.Root, now time.Time) error {
	if root == nil {
		return errors.New("WeCom quota root unavailable")
	}
	c.day = now.In(c.locale).Format(time.DateOnly)
	// The beta journal did not store a group ID. Keep its current limits on
	// upgrade while new attempts are recorded and restored per group.
	if err := c.readQuota(root, wecomChatQuota, now); err != nil || c.quotaFile == "" {
		return err
	}
	return c.readQuota(root, c.quotaFile, now)
}

func (c *wecomChat) readQuota(root *os.Root, name string, now time.Time) error {
	file, err := root.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	scanner := bufio.NewScanner(io.LimitReader(file, 256<<10))
	for scanner.Scan() {
		at, err := time.Parse(time.RFC3339Nano, scanner.Text())
		if err != nil || at.After(now) {
			return errors.New("invalid WeCom quota history")
		}
		if at.In(c.locale).Format(time.DateOnly) == c.day {
			c.attempts++
		}
		if at.After(c.lastSend) {
			c.lastSend = at
		}
	}
	info, err := file.Stat()
	if err != nil || info.Size() >= 256<<10 {
		return errors.New("WeCom quota history too large")
	}
	return scanner.Err()
}

func appendWeComChatQuota(root *os.Root, name string, at time.Time) error {
	// shortcut: the timestamp-only journal is capped at 256 KiB, add compaction if it approaches that size.
	file, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return errors.New("WeCom quota history cannot be opened")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() >= (256<<10)-64 {
		return errors.New("WeCom quota history too large")
	}
	if _, err := fmt.Fprintln(file, at.UTC().Format(time.RFC3339Nano)); err != nil || file.Sync() != nil {
		return errors.New("WeCom quota history cannot be saved")
	}
	return nil
}
