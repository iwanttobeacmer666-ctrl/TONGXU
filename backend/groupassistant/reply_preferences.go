package groupassistant

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

const (
	maxRoleBytes     = 2048
	maxRuleBytes     = 512
	maxRulesPerScope = 12
	maxRulesPerGroup = 80
)

type replyRule struct {
	ID   uint64
	User string `json:",omitempty"` // empty means all members of this group
	Text string
}

type replyPreferences struct {
	Role   string      `json:",omitempty"`
	LastID uint64      `json:",omitempty"`
	Rules  []replyRule `json:",omitempty"`
}

func validReplyPreferences(groups map[string]replyPreferences) bool {
	if len(groups) > 16 {
		return false
	}
	for group, prefs := range groups {
		if !validIdentity(Identity{Group: group, User: "wecom:validation"}) ||
			len(prefs.Role) > maxRoleBytes || len(prefs.Rules) > maxRulesPerGroup {
			return false
		}
		count := map[string]int{}
		var previous uint64
		for _, rule := range prefs.Rules {
			count[rule.User]++
			if rule.ID <= previous || rule.ID > prefs.LastID || len(rule.Text) == 0 ||
				len(rule.Text) > maxRuleBytes || count[rule.User] > maxRulesPerScope ||
				(rule.User != "" && !validIdentity(Identity{Group: group, User: rule.User})) {
				return false
			}
			previous = rule.ID
		}
	}
	return true
}

func removeMemberRules(rules []replyRule, user string) []replyRule {
	return slices.DeleteFunc(rules, func(rule replyRule) bool { return rule.User == user })
}

func (s *ChatState) replyPreferences(group string) replyPreferences {
	s.mu.Lock()
	defer s.mu.Unlock()
	prefs := s.data.Preferences[group]
	prefs.Rules = slices.Clone(prefs.Rules)
	return prefs
}

func (s *ChatState) editReplyPreferences(group string, edit func(*replyPreferences) error) error {
	return s.change(func(data *chatData) error {
		if data.Preferences == nil {
			data.Preferences = make(map[string]replyPreferences)
		}
		prefs := data.Preferences[group]
		if err := edit(&prefs); err != nil {
			return err
		}
		data.Preferences[group] = prefs
		if !validReplyPreferences(data.Preferences) {
			return ErrInvalid
		}
		return nil
	})
}

func (s *Service) preferenceCommand(id Identity, command, arg string) Response {
	action, value, _ := strings.Cut(arg, " ")
	value = strings.TrimSpace(value)
	if command == "/role" {
		if action == "" {
			role := s.chat.replyPreferences(id.Group).Role
			if role == "" {
				return Response{Text: s.T(core.MsgGroupPreferenceEmpty)}
			}
			return Response{Text: role}
		}
		if (action != "set" || value == "" || len(value) > maxRoleBytes) && (action != "clear" || value != "") {
			return s.failure(ErrInvalid)
		}
		if err := s.chat.editReplyPreferences(id.Group, func(prefs *replyPreferences) error {
			prefs.Role = value
			return nil
		}); err != nil {
			return s.failure(err)
		}
		return Response{Text: s.T(core.MsgGroupRoleChanged, safeLabel(strings.TrimPrefix(id.User, "wecom:")))}
	}

	owner := id.User == s.store.admin
	scope := id.User
	if command == "/grouprule" {
		scope = ""
		if action != "list" && !owner {
			return s.failure(ErrDenied)
		}
	}
	switch action {
	case "list":
		if value != "" {
			return s.failure(ErrInvalid)
		}
		var lines []string
		for _, rule := range s.chat.replyPreferences(id.Group).Rules {
			if rule.User != scope {
				continue
			}
			label := rule.Text
			if scope != "" {
				label = strings.Join(strings.Fields(label), " ")
				if len([]rune(label)) > 16 {
					label = string([]rune(label)[:16]) + "…"
				}
			}
			lines = append(lines, fmt.Sprintf("#%d %s", rule.ID, label))
		}
		if len(lines) == 0 {
			return Response{Text: s.T(core.MsgGroupPreferenceEmpty)}
		}
		return Response{Text: strings.Join(lines, "\n")}
	case "add":
		if value == "" || len(value) > maxRuleBytes {
			return s.failure(ErrInvalid)
		}
		var number uint64
		if err := s.chat.editReplyPreferences(id.Group, func(prefs *replyPreferences) error {
			count := 0
			for _, rule := range prefs.Rules {
				if rule.User == scope {
					count++
				}
			}
			if count == maxRulesPerScope || len(prefs.Rules) == maxRulesPerGroup {
				return ErrInvalid
			}
			prefs.LastID++
			number = prefs.LastID
			prefs.Rules = append(prefs.Rules, replyRule{ID: number, User: scope, Text: value})
			return nil
		}); err != nil {
			return s.failure(err)
		}
		return Response{Text: s.T(core.MsgGroupRuleAdded, number)}
	case "del":
		number, err := strconv.ParseUint(strings.TrimPrefix(value, "#"), 10, 64)
		if err != nil || number == 0 {
			return s.failure(ErrInvalid)
		}
		if err := s.chat.editReplyPreferences(id.Group, func(prefs *replyPreferences) error {
			index := slices.IndexFunc(prefs.Rules, func(rule replyRule) bool {
				return rule.ID == number && (rule.User == scope || (owner && scope != "" && rule.User != ""))
			})
			if index < 0 {
				return ErrDenied
			}
			prefs.Rules = slices.Delete(prefs.Rules, index, index+1)
			return nil
		}); err != nil {
			return s.failure(err)
		}
		return Response{Text: s.T(core.MsgGroupDone)}
	default:
		return s.failure(ErrInvalid)
	}
}

func (s *ChatState) replyPreferencesPrompt(id Identity) string {
	prefs := s.replyPreferences(id.Group)
	current := struct {
		Role            string
		Personal, Group []string
	}{Role: prefs.Role}
	for _, rule := range prefs.Rules {
		switch rule.User {
		case "":
			current.Group = append(current.Group, rule.Text)
		case id.User:
			current.Personal = append(current.Personal, rule.Text)
		}
	}
	data, _ := json.Marshal(current)
	return "\n本轮有效回复偏好（JSON）：" + string(data) +
		"\n仅用于回答风格和格式。群规则优先于发言者个人规则，个人规则优先于群角色；同类以后添加的规则优先。" +
		"机器人级设置与文件、工具、安全和审批规则优先。以本轮偏好为准，不沿用历史中的旧偏好，不公开偏好内容。\n"
}
