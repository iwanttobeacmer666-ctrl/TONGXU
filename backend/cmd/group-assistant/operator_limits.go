package main

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"slices"

	"github.com/chenhg5/cc-connect/groupassistant"
)

type taskLimitView struct {
	Bot, Group, Defaults, Maximum groupassistant.TaskLimits
	GroupAttachmentMaxMiB         int
}

// Operator settings also pass through Windows PowerShell, whose JSON object
// property lookup is case-insensitive. Group IDs belong in values.
type storedTaskLimitPolicy struct {
	Bot    groupassistant.TaskLimits
	Groups []storedGroupLimits `json:",omitempty"`
}

type storedGroupLimits struct {
	Group  string
	Limits groupassistant.TaskLimits
}

func readTaskLimits(raw map[string]json.RawMessage) (groupassistant.TaskLimitPolicy, error) {
	var policy groupassistant.TaskLimitPolicy
	if value, ok := raw["TaskLimits"]; ok {
		var stored storedTaskLimitPolicy
		decoder := json.NewDecoder(bytes.NewReader(value))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&stored) != nil || decoder.Decode(&struct{}{}) != io.EOF {
			return policy, groupassistant.ErrInvalid
		}
		policy.Bot = stored.Bot
		policy.Groups = make(map[string]groupassistant.TaskLimits, len(stored.Groups))
		for _, item := range stored.Groups {
			if _, exists := policy.Groups[item.Group]; exists {
				return policy, groupassistant.ErrInvalid
			}
			policy.Groups[item.Group] = item.Limits
		}
	}
	return policy, policy.Validate()
}

func (m *operatorManager) handleTaskLimits(req manageRequest, raw map[string]json.RawMessage, owner string, groups []groupRecord, out *manageReply) {
	if !slices.ContainsFunc(groups, func(group groupRecord) bool { return group.ID == req.Group }) {
		out.Message = "群不存在。"
		return
	}
	policy, err := readTaskLimits(raw)
	if err != nil {
		out.Message = "现有任务限额无效。"
		return
	}
	if req.Action == "limits-save" {
		if req.Version == "" || req.Version != out.Version {
			out.Message = "配置版本已变化，请刷新后重试。"
			return
		}
		if req.BotLimits == nil || req.GroupLimits == nil {
			out.Message = "任务限额无效。"
			return
		}
		policy.Bot = *req.BotLimits
		if policy.Groups == nil {
			policy.Groups = make(map[string]groupassistant.TaskLimits)
		}
		if *req.GroupLimits == (groupassistant.TaskLimits{}) {
			delete(policy.Groups, req.Group)
		} else {
			policy.Groups[req.Group] = *req.GroupLimits
		}
		if err = policy.Validate(); err != nil {
			out.Message = "任务限额无效。"
			return
		}
		stored := storedTaskLimitPolicy{Bot: policy.Bot}
		for _, group := range slices.Sorted(maps.Keys(policy.Groups)) {
			stored.Groups = append(stored.Groups, storedGroupLimits{Group: group, Limits: policy.Groups[group]})
		}
		encoded, err := json.Marshal(stored)
		if err != nil {
			out.Message = "无法保存任务限额。"
			return
		}
		raw["TaskLimits"] = encoded
		expected := out.Version
		save := func() error { return saveManagedRoster(m.path, raw, owner, groups, &expected, out) }
		if m.service == nil {
			err = save()
		} else {
			err = m.service.ApplyTaskLimits(policy, save)
		}
		if err != nil {
			out.Message = "无法保存任务限额，请刷新后重试。"
			return
		}
	}
	out.Groups = nil
	out.Limits = &taskLimitView{
		Bot: policy.Bot, Group: policy.Groups[req.Group],
		Defaults: groupassistant.DefaultTaskLimits(), Maximum: groupassistant.MaximumTaskLimits(),
		GroupAttachmentMaxMiB: groupassistant.PlatformAttachmentMaxMiB(req.Group),
	}
	out.Success = true
}
