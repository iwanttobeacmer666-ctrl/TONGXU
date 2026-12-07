package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const wecomChatTime = "2006-01-02 15:04:05"

type wecomChatSettings struct {
	Mode         string
	BotID        string
	Group        string // The enrolled group in the WebSocket connection.
	ReadChatID   string // The same group in the authorized CLI account.
	CLIPath      string
	CLIConfigDir string
	ReadTimeZone string
	TextEndpoint string
	TextModel    string
	Groups       []wecomChatGroup
	Model        string
	Effort       string
	Agent        string
}

type wecomChatGroup struct {
	Mode, Group, ReadChatID string
	Preview                 bool
}

func (c wecomChatSettings) groups() []wecomChatGroup {
	if c.Groups != nil {
		return c.Groups
	}
	if c.Mode == "observe" || c.Mode == "reply" {
		return []wecomChatGroup{{Mode: c.Mode, Group: c.Group, ReadChatID: c.ReadChatID, Preview: c.TextModel != ""}}
	}
	return nil
}

func (c *wecomChatSettings) validate() error {
	if c == nil {
		return nil
	}
	if c.BotID == "" || len(c.BotID) > 256 || strings.ContainsAny(c.BotID, " \t\r\n\x00") {
		return errors.New("invalid WeComChat mode or group")
	}
	if c.Groups == nil && len(c.groups()) == 0 {
		return errors.New("invalid WeComChat mode or group")
	}
	if c.Groups != nil && (c.Mode != "" || c.Group != "" || c.ReadChatID != "" || c.TextEndpoint != "" || c.TextModel != "") {
		return errors.New("conflicting WeComChat settings")
	}
	if len(c.groups()) > 16 || len(c.Model) > 200 || strings.ContainsAny(c.Model, " \t\r\n\x00") ||
		len(c.Effort) > 32 || strings.ContainsAny(c.Effort, " \t\r\n\x00") || c.Model == "" && c.Effort != "" ||
		(c.Agent != "" && c.Agent != "codex" && c.Agent != "claude" && c.Agent != "agy") || c.Model != "" && c.Agent == "" {
		return errors.New("invalid WeComChat model or group settings")
	}
	targets, readers := map[string]bool{}, map[string]bool{}
	for _, group := range c.groups() {
		if (group.Mode != "observe" && group.Mode != "reply") || group.Group == "" || len(group.Group) > 256 ||
			strings.ContainsAny(group.Group, " \t\r\n\x00:") || targets[group.Group] ||
			len(group.ReadChatID) > 1024 || strings.ContainsAny(group.ReadChatID, "\r\n\x00") ||
			group.ReadChatID != "" && readers[group.ReadChatID] {
			return errors.New("invalid WeComChat mode or group")
		}
		targets[group.Group], readers[group.ReadChatID] = true, true
	}
	if len(readers) == 1 && readers[""] && c.CLIPath == "" {
		return nil
	}
	if !filepath.IsAbs(c.CLIPath) || !strings.EqualFold(filepath.Ext(c.CLIPath), ".exe") || !filepath.IsAbs(c.CLIConfigDir) {
		return errors.New("WeComChat needs an absolute native CLI path and dedicated configuration directory")
	}
	if _, err := time.LoadLocation(c.ReadTimeZone); c.ReadTimeZone == "" || err != nil {
		return errors.New("WeComChat needs the authorized reader's IANA time zone")
	}
	return nil
}

var errWeComChatRead = errors.New("WeCom chat read failed")
var errWeComChatPermission = errors.New("authorized account cannot read WeCom group messages")

func (c wecomChatSettings) read(ctx context.Context, from, to time.Time) ([]wecomChatLine, error) {
	zone, err := time.LoadLocation(c.ReadTimeZone)
	if err != nil {
		return nil, errWeComChatRead
	}
	result, err := c.runCLI(ctx, "messages", map[string]string{
		"chat_id": c.ReadChatID, "begin_time": from.In(zone).Format(wecomChatTime), "end_time": to.In(zone).Format(wecomChatTime),
	})
	if err != nil {
		return nil, err
	}
	return parseWeComChat(result, zone)
}

func (c wecomChatSettings) runCLI(ctx context.Context, resource string, fields map[string]string) ([]byte, error) {
	query, err := json.Marshal(fields)
	if err != nil {
		return nil, errWeComChatRead
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.CLIPath, "chat", resource, "list", "--json", string(query))
	cmd.Dir = c.CLIConfigDir
	cmd.Env = []string{"WECOM_CLI_CONFIG_DIR=" + c.CLIConfigDir}
	for _, key := range []string{"SystemRoot", "WINDIR", "TEMP", "TMP", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "ProgramData"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	out := limitedChatOutput{remaining: 1 << 20}
	cmd.Stdout = &out
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		if wecomChatPermissionDenied(out.buffer.Bytes()) {
			return nil, errWeComChatPermission
		}
		return nil, errWeComChatRead
	}
	if wecomChatPermissionDenied(out.buffer.Bytes()) {
		return nil, errWeComChatPermission
	}
	return out.buffer.Bytes(), nil
}

func wecomChatPermissionDenied(data []byte) bool {
	var response struct {
		ErrCode int `json:"errcode"`
		Error   struct{ Code int }
	}
	return json.Unmarshal(data, &response) == nil && (response.ErrCode == 853006 || response.Error.Code == 853006)
}

type limitedChatOutput struct {
	buffer    bytes.Buffer
	remaining int
}

func (b *limitedChatOutput) Write(p []byte) (int, error) {
	if len(p) > b.remaining {
		return 0, errWeComChatRead
	}
	b.remaining -= len(p)
	return b.buffer.Write(p)
}

func parseWeComChat(data []byte, zone *time.Location) ([]wecomChatLine, error) {
	var response struct {
		ErrCode  int `json:"errcode"`
		Error    json.RawMessage
		Messages []struct {
			User string `json:"userid"`
			Time string `json:"send_time"`
			Kind string `json:"msg_type"`
			Text struct{ Content string }
		}
	}
	if json.Unmarshal(data, &response) != nil || response.ErrCode != 0 || len(response.Error) != 0 ||
		response.Messages == nil {
		return nil, errWeComChatRead
	}
	var lines []wecomChatLine
	for _, msg := range response.Messages {
		at, err := time.ParseInLocation(wecomChatTime, msg.Time, zone)
		if err != nil || msg.User == "" || len(msg.User) > 1024 {
			return nil, errWeComChatRead
		}
		var text string
		if msg.Kind == "text" && utf8.RuneCountInString(msg.Text.Content) <= 2048 {
			text = strings.TrimSpace(msg.Text.Content)
		}
		lines = append(lines, wecomChatLine{at.UTC(), msg.User, text})
	}
	// The official CLI starts from the newest page, with messages in time order.
	if len(lines) > 40 {
		lines = slices.Clone(lines[len(lines)-40:])
	}
	return lines, nil
}
