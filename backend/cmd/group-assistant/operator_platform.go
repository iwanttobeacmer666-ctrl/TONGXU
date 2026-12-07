package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/chenhg5/cc-connect/groupassistant"
)

// Friendly numeric input is qualified before authorization. On-disk identities
// remain account-scoped, so the same group/member number cannot cross accounts.
func normalizePlatformRequest(raw map[string]json.RawMessage, req manageRequest) (manageRequest, error) {
	var platform string
	_ = json.Unmarshal(raw["Platform"], &platform)
	if platform == "feishu" || platform == "dingtalk" {
		var app string
		if json.Unmarshal(raw["BotID"], &app) != nil {
			return req, fmt.Errorf("application account missing")
		}
		qualify := func(value string) (string, error) {
			if value == "" {
				return value, nil
			}
			id := value
			if !strings.Contains(value, ":") {
				id = groupassistant.AppIdentity(platform, app, value)
			}
			if !groupassistant.ValidAppIdentity(id, platform, app) {
				return "", fmt.Errorf("application identity scope mismatch")
			}
			return id, nil
		}
		var err error
		if req.Group, err = qualify(req.Group); err != nil {
			return req, err
		}
		if req.User != "public" {
			if req.User, err = qualify(req.User); err != nil {
				return req, err
			}
		}
		return req, nil
	}
	if platform != "qq" {
		return req, nil
	}
	var qq qqSettings
	if err := json.Unmarshal(raw["QQ"], &qq); err != nil {
		return req, fmt.Errorf("invalid QQ settings")
	}
	qualify := func(value string) (string, error) {
		if value == "" {
			return value, nil
		}
		remote := value
		if strings.HasPrefix(value, "qq:") {
			parts := strings.Split(value, ":")
			if len(parts) != 3 || parts[1] != qq.AppID {
				return "", fmt.Errorf("QQ account mismatch")
			}
			remote = parts[2]
		}
		id := groupassistant.QQIdentity(qq.AppID, remote)
		if !groupassistant.ValidQQIdentity(id, qq.AppID) {
			return "", fmt.Errorf("invalid QQ identity")
		}
		return id, nil
	}
	var err error
	if req.Group, err = qualify(req.Group); err != nil {
		return req, err
	}
	if req.User != "public" {
		if req.User, err = qualify(req.User); err != nil {
			return req, err
		}
	}
	return req, nil
}
