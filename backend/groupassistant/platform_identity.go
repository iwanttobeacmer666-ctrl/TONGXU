package groupassistant

import "strings"

// QQIdentity includes the official application as well as the remote OpenID. Legacy
// WeCom keys deliberately retain their original spelling and storage hashes.
func QQIdentity(account, id string) string { return "qq:" + account + ":" + id }

func qqAccount(id string) string {
	parts := strings.Split(id, ":")
	if len(parts) != 3 || parts[0] != "qq" || !decimalID(parts[1]) || !qqOpenID(parts[2]) {
		return ""
	}
	return parts[1]
}

// OpenIDs are opaque, case-sensitive identifiers, never numeric QQ numbers.
func qqOpenID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func ValidQQIdentity(id, app string) bool { return qqAccount(id) == app && app != "" }

func decimalID(id string) bool {
	if len(id) == 0 || len(id) > 20 || id[0] == '0' {
		return false
	}
	for _, c := range id {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// MemberPrincipal converts the enrollment ID shown by /whoami to a file actor.
func MemberPrincipal(user string) string {
	if qqAccount(user) != "" || appAccount(user) != "" {
		return user
	}
	return "wecom:" + user
}

func validEnrollmentScope(group, user string) bool {
	if qualifiedAppID(group) || qualifiedAppID(user) {
		g, u := strings.Split(group, ":"), strings.Split(user, ":")
		return appAccount(group) != "" && appAccount(group) == appAccount(user) && len(g) == 3 && len(u) == 3 && g[0] == u[0]
	}
	account := qqAccount(group)
	if strings.HasPrefix(group, "qq:") || strings.HasPrefix(user, "qq:") {
		return account != "" && qqAccount(user) == account
	}
	return true
}

func messagePrincipal(platform, group, user string) (string, error) {
	if platform == "feishu" || platform == "dingtalk" {
		if !strings.HasPrefix(group, platform+":") || !validEnrollmentScope(group, user) {
			return "", ErrDenied
		}
		return user, nil
	}
	if platform == "qq" {
		if qqAccount(group) == "" || !validEnrollmentScope(group, user) {
			return "", ErrDenied
		}
		return user, nil
	}
	// Empty platform is retained for existing internal/test callers. Network
	// adapters must never impersonate another platform's qualified namespace.
	if platform != "" && platform != "wecom" || strings.HasPrefix(group, "qq:") || strings.HasPrefix(user, "qq:") || qualifiedAppID(group) || qualifiedAppID(user) {
		return "", ErrDenied
	}
	return "wecom:" + user, nil
}

func qualifiedAppID(id string) bool {
	return strings.HasPrefix(id, "feishu:") || strings.HasPrefix(id, "dingtalk:")
}

func appAccount(id string) string {
	parts := strings.Split(id, ":")
	if len(parts) != 3 || parts[0] != "feishu" && parts[0] != "dingtalk" || !appIDPart(parts[1], 80, false) || !appIDPart(parts[2], 128, true) {
		return ""
	}
	return parts[1]
}

func appIDPart(id string, max int, remote bool) bool {
	if len(id) == 0 || len(id) > max {
		return false
	}
	for _, c := range id {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' {
			continue
		}
		if remote && strings.ContainsRune("./+=@$", c) {
			continue
		}
		return false
	}
	return true
}

func AppIdentity(platform, app, id string) string { return platform + ":" + app + ":" + id }
func ValidAppIdentity(id, platform, app string) bool {
	return (platform == "feishu" || platform == "dingtalk") && strings.HasPrefix(id, platform+":") && appAccount(id) == app && app != ""
}
