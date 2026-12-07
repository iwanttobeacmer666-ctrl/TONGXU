package groupassistant

import (
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/chenhg5/cc-connect/core"
)

// Only connection settings are consumed. User/project hooks, MCP servers,
// plugins and permission settings never become part of the read operation.
type ClaudeProfile struct {
	Env         map[string]string
	Model       string
	EffortLevel string
	Models      []ClaudeModel
	scope       string
	accountDir  string
}

type ClaudeModel struct {
	ID      string
	Efforts []string
}

var errClaudeProfile = errors.New("Claude connection settings are invalid or unavailable")

func claudeConnectionKey(key string) bool {
	switch key {
	case "ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_MODEL", "CLAUDE_CODE_OAUTH_TOKEN",
		"ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL":
		return true
	default:
		return false
	}
}

// ExistingClaudeProfile takes just the provider settings, leaving the CLI
// responsible for refreshing a saved login in its original config directory.
func ExistingClaudeProfile(home string, environment []string) (ClaudeProfile, error) {
	if !filepath.IsAbs(home) || strings.HasPrefix(home, `\\`) {
		return ClaudeProfile{}, errClaudeProfile
	}
	home = filepath.Clean(home)
	profile := ClaudeProfile{Env: map[string]string{}}
	path := filepath.Join(home, "settings.json")
	if f, err := os.Open(path); err == nil {
		var user struct {
			Env         map[string]json.RawMessage
			Model       string
			EffortLevel string
		}
		d := json.NewDecoder(io.LimitReader(f, 2<<20))
		err = d.Decode(&user)
		trailing := d.Decode(new(any))
		f.Close()
		if err != nil || trailing != io.EOF {
			return ClaudeProfile{}, errClaudeProfile
		}
		profile.Model, profile.EffortLevel = user.Model, user.EffortLevel
		for key, raw := range user.Env {
			if claudeConnectionKey(key) {
				var value string
				if json.Unmarshal(raw, &value) != nil {
					return ClaudeProfile{}, errClaudeProfile
				}
				if value != "" {
					profile.Env[key] = value
				}
			}
		}
	} else if !os.IsNotExist(err) {
		return ClaudeProfile{}, errClaudeProfile
	}
	for _, entry := range environment {
		key, value, ok := strings.Cut(entry, "=")
		key = strings.ToUpper(key)
		if ok && claudeConnectionKey(key) && value != "" {
			if _, set := profile.Env[key]; !set {
				profile.Env[key] = value
			}
		}
	}
	if profile.Env["ANTHROPIC_MODEL"] != "" {
		profile.Model = profile.Env["ANTHROPIC_MODEL"]
	}
	// Match the CLI's effective winner and send only that credential source.
	for _, key := range []string{"ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN"} {
		if profile.Env[key] == "" {
			continue
		}
		value := profile.Env[key]
		delete(profile.Env, "ANTHROPIC_AUTH_TOKEN")
		delete(profile.Env, "ANTHROPIC_API_KEY")
		delete(profile.Env, "CLAUDE_CODE_OAUTH_TOKEN")
		profile.Env[key] = value
		return validateClaudeProfile(profile, home+"\x00"+key, false)
	}
	if profile.Env["ANTHROPIC_BASE_URL"] != "" {
		return ClaudeProfile{}, errors.New("Claude gateway requires its configured credential")
	}
	resolved, err := filepath.EvalSymlinks(home)
	if err != nil || !strings.EqualFold(home, resolved) {
		return ClaudeProfile{}, errors.New("sign in to Claude Code first")
	}
	credential, err := os.Lstat(filepath.Join(home, ".credentials.json"))
	if err != nil || !credential.Mode().IsRegular() || credential.Size() == 0 {
		return ClaudeProfile{}, errors.New("sign in to Claude Code first")
	}
	profile.accountDir = home
	return validateClaudeProfile(profile, home+"\x00login", false)
}

func (p ClaudeProfile) AccountDirectory() string { return p.accountDir }

func ReadClaudeProfile(path string) (ClaudeProfile, error) {
	var profile ClaudeProfile
	if !filepath.IsAbs(path) || strings.HasPrefix(path, `\\`) {
		return profile, errClaudeProfile
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || !strings.EqualFold(filepath.Clean(path), filepath.Clean(resolved)) {
		return profile, errClaudeProfile
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return profile, errClaudeProfile
	}
	file, err := os.Open(resolved)
	if err != nil {
		return profile, errClaudeProfile
	}
	defer file.Close()
	decoder := json.NewDecoder(io.LimitReader(file, 64<<10+1))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&profile) != nil || decoder.Decode(new(any)) != io.EOF {
		return ClaudeProfile{}, errClaudeProfile
	}
	return validateClaudeProfile(profile, resolved, true)
}

func validateClaudeProfile(profile ClaudeProfile, source string, explicit bool) (ClaudeProfile, error) {
	for key, value := range profile.Env {
		if !claudeConnectionKey(key) || explicit && key == "CLAUDE_CODE_OAUTH_TOKEN" {
			return ClaudeProfile{}, errClaudeProfile
		}
		if value == "" || len(value) > 8192 || strings.ContainsAny(value, "\x00\r\n") {
			return ClaudeProfile{}, errClaudeProfile
		}
	}
	token := profile.Env["ANTHROPIC_AUTH_TOKEN"]
	key := profile.Env["ANTHROPIC_API_KEY"]
	if explicit && (token == "") == (key == "") {
		return ClaudeProfile{}, errClaudeProfile
	}
	endpoint := profile.Env["ANTHROPIC_BASE_URL"]
	if endpoint != "" {
		u, parseErr := url.Parse(endpoint)
		if parseErr != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
			u.Scheme != "https" && (u.Scheme != "http" || u.Hostname() != "127.0.0.1" && u.Hostname() != "::1" && u.Hostname() != "localhost") {
			return ClaudeProfile{}, errClaudeProfile
		}
		u.Host = strings.ToLower(u.Host)
		endpoint = strings.TrimRight(u.String(), "/")
		profile.Env["ANTHROPIC_BASE_URL"] = endpoint
	} else {
		endpoint = "https://api.anthropic.com"
	}
	if profile.Model == "" {
		profile.Model = profile.Env["ANTHROPIC_MODEL"]
	}
	if profile.Model != "" && !validClaudeModel(profile.Model) || !validClaudeEffort(profile.EffortLevel) || len(profile.Models) > 30 {
		return ClaudeProfile{}, errClaudeProfile
	}
	seen := map[string]bool{}
	for _, model := range profile.Models {
		if !validClaudeModel(model.ID) || seen[model.ID] || len(model.Efforts) > 6 {
			return ClaudeProfile{}, errClaudeProfile
		}
		seen[model.ID] = true
		efforts := map[string]bool{}
		for _, effort := range model.Efforts {
			if effort == "" || !validClaudeEffort(effort) || efforts[effort] {
				return ClaudeProfile{}, errClaudeProfile
			}
			efforts[effort] = true
		}
	}
	profile.scope = "claude-" + digestID(strings.ToLower(source)+"\x00"+endpoint)
	return profile, nil
}

func validClaudeModel(model string) bool {
	return model != "" && len(model) <= 200 && !strings.HasPrefix(model, "-") &&
		strings.IndexFunc(model, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

func validClaudeEffort(effort string) bool {
	switch effort {
	case "", "low", "medium", "high", "xhigh", "max", "ultracode":
		return true
	default:
		return false
	}
}

func (p ClaudeProfile) models() []core.NativeModel {
	models := make([]core.NativeModel, 0, len(p.Models)+1)
	for _, listed := range p.Models {
		model := core.NativeModel{ID: listed.ID, Model: listed.ID, IsDefault: listed.ID == p.Model}
		if model.IsDefault {
			model.DefaultReasoningEffort = p.EffortLevel
		}
		for _, effort := range listed.Efforts {
			model.SupportedReasoningEfforts = append(model.SupportedReasoningEfforts, core.NativeReasoningEffort{ReasoningEffort: effort})
		}
		models = append(models, model)
	}
	if p.Model != "" {
		for _, model := range models {
			if model.IsDefault {
				return models
			}
		}
		models = append([]core.NativeModel{{ID: p.Model, Model: p.Model, IsDefault: true, DefaultReasoningEffort: p.EffortLevel}}, models...)
	}
	return models
}
