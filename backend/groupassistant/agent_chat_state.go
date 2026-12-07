package groupassistant

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

func (s *ChatState) resetAgentHistory(data *chatData) error {
	if s.root != nil && len(data.History) != 0 {
		id, err := token()
		if err != nil {
			return err
		}
		archive, err := json.Marshal(data.History)
		if err != nil {
			return err
		}
		if err = s.root.WriteFile("public-history-"+id+".json", archive, 0600); err != nil {
			return err
		}
	}
	clear(data.History)
	return nil
}

func validStateID(id string, length int) bool {
	return len(id) == length && strings.IndexFunc(id, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f')
	}) == -1
}

func validAgentState(data chatData) bool {
	if data.ClaudeAccount != "" && (!filepath.IsAbs(data.ClaudeAccount) || strings.HasPrefix(data.ClaudeAccount, `\\`) || filepath.Clean(data.ClaudeAccount) != data.ClaudeAccount) {
		return false
	}
	if data.ClaudeProfile == "" && data.ClaudeState == "" {
		return data.HistoryEngine == "" || data.HistoryEngine == "codex" || data.HistoryEngine == "agy"
	}
	return strings.HasPrefix(data.ClaudeProfile, "claude-") && validStateID(strings.TrimPrefix(data.ClaudeProfile, "claude-"), 64) &&
		validStateID(data.ClaudeState, 32) && (data.HistoryEngine == "codex" || data.HistoryEngine == "agy" || data.HistoryEngine == "claude-"+data.ClaudeState)
}

// Main chat-state.json still owns rosters' public history, preferences and the
// original Codex session mapping. Claude receives its own state and transcript
// directory per distinct activation of a gateway.
func prepareAgentState(dir string, main *ChatState, runner Runner) (*ChatState, error) {
	if _, ok := runner.(*AGYRunner); ok {
		if !filepath.IsAbs(dir) {
			return nil, ErrInvalid
		}
		path := filepath.Join(dir, "agy-history")
		if err := os.MkdirAll(path, 0700); err != nil {
			return nil, err
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || !strings.EqualFold(resolved, path) {
			return nil, ErrDenied
		}
		state, err := newChatState(path)
		if err != nil {
			return nil, err
		}
		if main.data.HistoryEngine != "agy" {
			if err := main.change(func(data *chatData) error {
				data.HistoryEngine = "agy"
				return main.resetAgentHistory(data)
			}); err != nil {
				state.Close()
				return nil, err
			}
		}
		return state, nil
	}
	if claude, ok := runner.(*ClaudeRunner); ok {
		if !filepath.IsAbs(dir) || claude.profile.scope == "" {
			return nil, ErrInvalid
		}
		id := main.data.ClaudeState
		if main.data.ClaudeProfile != claude.profile.scope {
			var err error
			id, err = token()
			if err != nil {
				return nil, err
			}
		}
		next := "claude-" + id
		claudeDir := filepath.Join(dir, "claude", id)
		if err := os.MkdirAll(claudeDir, 0700); err != nil {
			return nil, err
		}
		resolved, err := filepath.EvalSymlinks(claudeDir)
		if err != nil || !strings.EqualFold(resolved, claudeDir) {
			return nil, ErrDenied
		}
		state, err := newChatState(claudeDir)
		if err != nil {
			return nil, err
		}
		if state.data.ClaudeAccount != claude.profile.accountDir {
			if state.data.ClaudeAccount != "" {
				state.Close()
				return nil, ErrDenied
			}
			if err := state.change(func(data *chatData) error {
				data.ClaudeAccount = claude.profile.accountDir
				return nil
			}); err != nil {
				state.Close()
				return nil, err
			}
		}
		if main.data.HistoryEngine != next {
			err = main.change(func(data *chatData) error {
				data.HistoryEngine, data.ClaudeProfile, data.ClaudeState = next, claude.profile.scope, id
				return main.resetAgentHistory(data)
			})
		}
		if err != nil {
			state.Close()
			return nil, err
		}
		claude.stateDir = claudeDir
		return state, nil
	}
	if main.data.HistoryEngine != "" && main.data.HistoryEngine != "codex" {
		if err := main.change(func(data *chatData) error {
			data.HistoryEngine = "codex"
			return main.resetAgentHistory(data)
		}); err != nil {
			return nil, err
		}
	}
	return main, nil
}

func claudeAccountProjectName(stateDir string) string {
	return "tongxu-" + digestID(strings.ToLower(filepath.Clean(stateDir)))[:32]
}

func claudeAccountProject(accountDir, stateDir string) (string, error) {
	project := filepath.Join(accountDir, "projects", claudeAccountProjectName(stateDir))
	resolved, err := filepath.EvalSymlinks(project)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(resolved, project) {
		return "", ErrDenied
	}
	return resolved, nil
}
