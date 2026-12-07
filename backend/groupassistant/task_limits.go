package groupassistant

import (
	"cmp"
	"context"
	"strings"
)

// Zero means use the existing defaults (bot) or inherit the bot value (group).
type TaskLimits struct {
	AttachmentMiB, Attachments, Downloads, Running, Tasks, MemberTasks, TimeoutSeconds int
}

type TaskLimitPolicy struct {
	Bot    TaskLimits
	Groups map[string]TaskLimits
}

func (l TaskLimits) workspaceBytes() int {
	if l.AttachmentMiB > MaxFileBytes>>20 {
		return 32 << 20
	}
	return MaxFileBytes
}

func DefaultTaskLimits() TaskLimits {
	return TaskLimits{AttachmentMiB: MaxFileBytes >> 20, Attachments: 20, Downloads: 1, Running: 1, Tasks: 5, MemberTasks: 1, TimeoutSeconds: 300}
}

func MaximumTaskLimits() TaskLimits {
	return TaskLimits{AttachmentMiB: MaxStoredFileBytes >> 20, Attachments: 20, Downloads: 2, Running: 2, Tasks: 8, MemberTasks: 2, TimeoutSeconds: 600}
}

func PlatformAttachmentMaxMiB(group string) int {
	if strings.HasPrefix(group, "feishu:") {
		return 8
	}
	return MaximumTaskLimits().AttachmentMiB
}

func (l TaskLimits) values() []int {
	return []int{l.AttachmentMiB, l.Attachments, l.Downloads, l.Running, l.Tasks, l.MemberTasks, l.TimeoutSeconds}
}

func (p TaskLimitPolicy) Validate() error {
	maximum := MaximumTaskLimits().values()
	valid := func(l TaskLimits) bool {
		for i, value := range l.values() {
			if value < 0 || value > maximum[i] {
				return false
			}
		}
		return true
	}
	if !valid(p.Bot) || len(p.Groups) > 16 {
		return ErrInvalid
	}
	for group, limits := range p.Groups {
		if !validIdentity(Identity{Group: group, User: "limits"}) || !valid(limits) ||
			limits.AttachmentMiB > PlatformAttachmentMaxMiB(group) {
			return ErrInvalid
		}
	}
	return nil
}

func withinLimit(value, ceiling int) int {
	if value == 0 {
		return ceiling
	}
	return min(value, ceiling)
}

func (p TaskLimitPolicy) limits(group string) (bot, local TaskLimits) {
	defaults := DefaultTaskLimits()
	bot = TaskLimits{
		AttachmentMiB:  cmp.Or(p.Bot.AttachmentMiB, defaults.AttachmentMiB),
		Attachments:    cmp.Or(p.Bot.Attachments, defaults.Attachments),
		Downloads:      cmp.Or(p.Bot.Downloads, defaults.Downloads),
		Running:        cmp.Or(p.Bot.Running, defaults.Running),
		Tasks:          cmp.Or(p.Bot.Tasks, defaults.Tasks),
		MemberTasks:    cmp.Or(p.Bot.MemberTasks, defaults.MemberTasks),
		TimeoutSeconds: cmp.Or(p.Bot.TimeoutSeconds, defaults.TimeoutSeconds),
	}
	requested := p.Groups[group]
	local = TaskLimits{
		AttachmentMiB:  withinLimit(requested.AttachmentMiB, min(bot.AttachmentMiB, PlatformAttachmentMaxMiB(group))),
		Attachments:    withinLimit(requested.Attachments, bot.Attachments),
		Downloads:      withinLimit(requested.Downloads, bot.Downloads),
		Running:        withinLimit(requested.Running, bot.Running),
		Tasks:          withinLimit(requested.Tasks, bot.Tasks),
		MemberTasks:    withinLimit(requested.MemberTasks, bot.MemberTasks),
		TimeoutSeconds: withinLimit(requested.TimeoutSeconds, bot.TimeoutSeconds),
	}
	return
}

// ApplyTaskLimits is reached through the authenticated local operator broker.
// Serialize the durable update and new admissions, then wake queued tasks.
func (s *Service) ApplyTaskLimits(policy TaskLimitPolicy, persist func() error) error {
	if err := policy.Validate(); err != nil {
		return err
	}
	s.accessMu.Lock()
	defer s.accessMu.Unlock()
	if s.updatePaused {
		return ErrBusy
	}
	s.tasksMu.Lock()
	defer s.tasksMu.Unlock()
	if err := persist(); err != nil {
		return err
	}
	s.limits = policy
	s.wakeTasks()
	return nil
}

func (s *Service) groupLimits(group string) TaskLimits {
	s.tasksMu.Lock()
	defer s.tasksMu.Unlock()
	_, limits := s.limits.limits(group)
	return limits
}

// wakeTasks is called with tasksMu held.
func (s *Service) wakeTasks() {
	close(s.taskChanged)
	s.taskChanged = make(chan struct{})
}

func (s *Service) awaitTask(ctx context.Context, task *groupTask) (TaskLimits, error) {
	for {
		if err := ctx.Err(); err != nil {
			return TaskLimits{}, err
		}
		s.tasksMu.Lock()
		for _, previous := range s.revocations[task.actor] {
			select {
			case <-previous.done:
				if previous.cleanupErr == nil {
					continue
				}
			default:
			}
			s.tasksMu.Unlock()
			return TaskLimits{}, ErrUnavailable
		}
		bot, local := s.limits.limits(task.actor.Group)
		if s.canRun(task, bot, local) {
			task.running = true
			s.tasksMu.Unlock()
			return local, nil
		}
		changed := s.taskChanged
		s.tasksMu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return TaskLimits{}, ctx.Err()
		}
	}
}

func (s *Service) releaseExecution(task *groupTask) {
	s.tasksMu.Lock()
	defer s.tasksMu.Unlock()
	task.running = false
	s.wakeTasks()
}

func (s *Service) canRun(task *groupTask, bot, local TaskLimits) bool {
	running, groupRunning := 0, 0
	for _, other := range s.tasks {
		if other == task {
			continue
		}
		if other.actor == task.actor && other.order < task.order {
			return false
		}
		if other.running {
			running++
			if other.actor.Group == task.actor.Group {
				groupRunning++
			}
		}
	}
	return running < bot.Running && groupRunning < local.Running
}
