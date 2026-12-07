package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

type wecomReaderGroup struct {
	ID   string `json:"chat_id"`
	Name string `json:"chat_name"`
	Last string `json:"last_msg_time"`
}

func parseWeComReaderGroups(data []byte) ([]wecomReaderGroup, error) {
	var payload struct {
		Chats   []wecomReaderGroup
		Error   json.RawMessage
		ErrCode int `json:"errcode"`
	}
	if err := json.Unmarshal(data, &payload); err != nil || payload.ErrCode != 0 ||
		(len(payload.Error) != 0 && string(payload.Error) != "null") {
		return nil, errWeComChatRead
	}
	groups := make([]wecomReaderGroup, 0, min(len(payload.Chats), 100))
	for _, group := range payload.Chats {
		if group.ID == "" || len(group.ID) > 1024 || strings.IndexFunc(group.ID, unicode.IsControl) != -1 {
			continue
		}
		group.Name = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, group.Name)
		name := []rune(group.Name)
		group.Name = string(name[:min(len(name), 120)])
		if len(group.Last) > 32 || strings.IndexFunc(group.Last, unicode.IsControl) != -1 {
			group.Last = ""
		}
		groups = append(groups, group)
		if len(groups) == 100 {
			break
		}
	}
	return groups, nil
}

func wecomChatGroups(ctx context.Context, input io.Reader, output io.Writer) error {
	enc := json.NewEncoder(output)
	var opts struct{ CLIPath, CLIConfigDir, ReadTimeZone, ReadChatID string }
	dec := json.NewDecoder(io.LimitReader(input, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&opts); err != nil || dec.Decode(&struct{}{}) != io.EOF ||
		!filepath.IsAbs(opts.CLIPath) || !strings.EqualFold(filepath.Base(opts.CLIPath), "wecom-cli.exe") ||
		!filepath.IsAbs(opts.CLIConfigDir) || opts.ReadTimeZone == "" ||
		len(opts.ReadChatID) > 1024 || strings.IndexFunc(opts.ReadChatID, unicode.IsControl) != -1 {
		return enc.Encode(map[string]any{"Success": false, "Code": "invalid"})
	}
	zone, err := time.LoadLocation(opts.ReadTimeZone)
	if err != nil {
		return enc.Encode(map[string]any{"Success": false, "Code": "invalid"})
	}
	now := time.Now().In(zone)
	c := wecomChatSettings{CLIPath: opts.CLIPath, CLIConfigDir: opts.CLIConfigDir, ReadTimeZone: opts.ReadTimeZone, ReadChatID: opts.ReadChatID}
	if opts.ReadChatID != "" {
		// Verify this exact group without retaining or returning message content.
		_, err := c.read(ctx, now.Add(-2*time.Minute), now)
		switch {
		case errors.Is(err, errWeComChatPermission):
			return enc.Encode(map[string]any{"Success": false, "Code": "permission"})
		case err != nil:
			return enc.Encode(map[string]any{"Success": false, "Code": "unavailable"})
		default:
			return enc.Encode(map[string]any{"Success": true})
		}
	}
	data, err := c.runCLI(ctx, "groups", map[string]string{
		"begin_time": now.Add(-24 * time.Hour).Format(wecomChatTime), "end_time": now.Format(wecomChatTime),
	})
	if errors.Is(err, errWeComChatPermission) {
		return enc.Encode(map[string]any{"Success": false, "Code": "permission"})
	}
	if err != nil {
		return enc.Encode(map[string]any{"Success": false, "Code": "unavailable"})
	}
	list, err := parseWeComReaderGroups(data)
	if err != nil {
		return enc.Encode(map[string]any{"Success": false, "Code": "unavailable"})
	}
	return enc.Encode(map[string]any{"Success": true, "Chats": list})
}
