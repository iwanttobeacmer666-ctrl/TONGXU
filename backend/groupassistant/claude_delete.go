package groupassistant

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

type claudeOwnedThreads struct {
	Scope, AccountDir string
	IDs               []string
}

func (s *Service) claudeMemberThreads(id Identity) ([]claudeOwnedThreads, error) {
	if s.cfg.StateDir == "" {
		return nil, nil
	}
	base := filepath.Join(s.cfg.StateDir, "claude")
	resolved, err := filepath.EvalSymlinks(base)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !strings.EqualFold(resolved, base) {
		return nil, ErrDenied
	}
	dirs, err := os.ReadDir(base)
	if err != nil {
		return nil, err
	}
	var owned []claudeOwnedThreads
	for _, dir := range dirs {
		if !validStateID(dir.Name(), 32) {
			continue
		}
		path := filepath.Join(base, dir.Name())
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || !dir.IsDir() || !strings.EqualFold(resolved, path) {
			return nil, ErrDenied
		}
		state, err := newChatState(path)
		if err != nil {
			return nil, err
		}
		ids := state.threadIDs(id)
		if err := state.Close(); err != nil {
			return nil, err
		}
		if len(ids) != 0 {
			owned = append(owned, claudeOwnedThreads{Scope: dir.Name(), AccountDir: state.data.ClaudeAccount, IDs: ids})
		}
	}
	return owned, nil
}

func (s *Service) deleteClaudeMemberThreads(ctx context.Context, id Identity) error {
	owned, err := s.claudeMemberThreads(id)
	if err != nil {
		return err
	}
	for _, item := range owned {
		if err := ctx.Err(); err != nil {
			return err
		}
		dir := filepath.Join(s.cfg.StateDir, "claude", item.Scope)
		if err := deleteClaudeTranscripts(dir, item.AccountDir, item.IDs); err != nil {
			return err
		}
		if current, ok := s.runner.(*ClaudeRunner); ok && strings.EqualFold(current.stateDir, dir) {
			if err := s.agentChat.forgetMember(id); err != nil {
				return err
			}
			continue
		}
		state, err := newChatState(dir)
		if err != nil {
			return err
		}
		if err := errors.Join(state.forgetMember(id), state.Close()); err != nil {
			return err
		}
	}
	return nil
}

func deleteClaudeTranscripts(dir, accountDir string, ids []string) error {
	for _, id := range ids {
		if parsed, err := uuid.Parse(id); err != nil || parsed.String() != id {
			return ErrDenied
		}
	}
	if accountDir != "" {
		project, err := claudeAccountProject(accountDir, dir)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		root, err := os.OpenRoot(project)
		if err != nil {
			return err
		}
		defer root.Close()
		return removeClaudeTranscripts(root, ".", ids)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := root.Open("projects")
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return err
	}
	for _, project := range entries {
		if !project.IsDir() {
			continue
		}
		if err := removeClaudeTranscripts(root, filepath.Join("projects", project.Name()), ids); err != nil {
			return err
		}
	}
	return nil
}

func removeClaudeTranscripts(root *os.Root, projectDir string, ids []string) error {
	for _, id := range ids {
		if err := root.Remove(filepath.Join(projectDir, id+".jsonl")); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := root.RemoveAll(filepath.Join(projectDir, id)); err != nil {
			return err
		}
	}
	return nil
}
