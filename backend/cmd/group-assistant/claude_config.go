package main

import (
	"debug/pe"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chenhg5/cc-connect/groupassistant"
)

func validateClaudeConnection(command, path string) (groupassistant.ClaudeProfile, error) {
	if !filepath.IsAbs(command) || !strings.EqualFold(filepath.Base(command), "claude.exe") || strings.HasPrefix(command, `\\`) {
		return groupassistant.ClaudeProfile{}, fmt.Errorf("choose an existing native Claude executable")
	}
	resolved, err := filepath.EvalSymlinks(command)
	if err != nil || !strings.EqualFold(filepath.Clean(resolved), filepath.Clean(command)) {
		return groupassistant.ClaudeProfile{}, fmt.Errorf("Claude executable is unavailable or redirected")
	}
	exe, err := pe.Open(resolved)
	if err != nil {
		return groupassistant.ClaudeProfile{}, fmt.Errorf("Claude executable is not a native Windows program")
	}
	exe.Close()
	if path == "" {
		return groupassistant.ClaudeProfile{}, nil
	}
	home, err := os.UserHomeDir()
	if err == nil && (overlaps(path, filepath.Join(home, ".claude")) || overlaps(path, filepath.Join(home, ".claude.json"))) {
		return groupassistant.ClaudeProfile{}, fmt.Errorf("choose a Claude profile dedicated to Tongxu")
	}
	return groupassistant.ReadClaudeProfile(path)
}

func loadClaudeConnection(cfg groupassistant.Config, dataDir string) (groupassistant.ClaudeProfile, error) {
	if cfg.ClaudeProfile != "" {
		return groupassistant.ReadClaudeProfile(cfg.ClaudeProfile)
	}
	home := os.Getenv("CLAUDE_CONFIG_DIR")
	if home == "" {
		user, err := os.UserHomeDir()
		if err != nil {
			return groupassistant.ClaudeProfile{}, err
		}
		home = filepath.Join(user, ".claude")
	}
	profile, err := groupassistant.ExistingClaudeProfile(home, os.Environ())
	if err != nil {
		return groupassistant.ClaudeProfile{}, err
	}
	if home := profile.AccountDirectory(); home != "" {
		protected := []string{dataDir, cfg.WorkDir, cfg.StateDir, cfg.CodexHome, cfg.SoftwareDir}
		for _, path := range append(protected, cfg.ToolRoots...) {
			if path != "" && overlaps(home, path) {
				return groupassistant.ClaudeProfile{}, fmt.Errorf("Claude account directory must be separate from bot and tool directories")
			}
		}
	}
	return profile, nil
}
