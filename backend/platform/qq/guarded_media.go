package qq

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

type qqMedia struct{ kind, name, url, fileID string }
type pendingQQFile struct {
	media qqMedia
	at    time.Time
}

func (p *Platform) SetInboundMediaGuard(guard core.InboundMediaGuard, handler func(context.Context, core.Platform, *core.Message)) {
	p.mediaGuard, p.mediaHandler = guard, handler
}

func (p *Platform) handleGuardedMessage(event map[string]any) {
	uid, gid := jsonInt64(event, "user_id"), jsonInt64(event, "group_id")
	if uid <= 0 || gid <= 0 || strconv.FormatInt(jsonInt64(event, "self_id"), 10) != p.accountID || strconv.FormatInt(uid, 10) == p.accountID {
		return
	}
	if ts := jsonInt64(event, "time"); ts > 0 && core.IsOldMessage(time.Unix(ts, 0)) {
		return
	}
	key := fmt.Sprintf("%d:%d", gid, uid)
	if event["post_type"] == "notice" && event["notice_type"] == "group_upload" {
		file, _ := event["file"].(map[string]any)
		id, _ := file["id"].(string)
		name, _ := file["name"].(string)
		if id == "" || len(id) > 1024 || !safeFileName(name) {
			return
		}
		p.lifecycleMu.Lock()
		defer p.lifecycleMu.Unlock()
		if p.stopped {
			return
		}
		if p.pendingFiles == nil {
			p.pendingFiles = map[string]pendingQQFile{}
		}
		for k, v := range p.pendingFiles {
			if time.Since(v.at) > 10*time.Minute {
				delete(p.pendingFiles, k)
			}
		}
		if len(p.pendingFiles) >= 256 {
			return
		}
		p.pendingFiles[key] = pendingQQFile{qqMedia{kind: "file", name: name, fileID: id}, time.Now()}
		return // Remember references only. No automatic download or model turn.
	}
	if event["post_type"] != "message" || event["message_type"] != "group" {
		return
	}
	segments, ok := event["message"].([]any)
	if !ok || len(segments) > 100 {
		return
	} // String/CQ fallback cannot prove a true mention.
	var text strings.Builder
	var media []qqMedia
	mentioned := false
	for _, item := range segments {
		segment, _ := item.(map[string]any)
		data, _ := segment["data"].(map[string]any)
		switch segment["type"] {
		case "at":
			mentioned = mentioned || fmt.Sprint(data["qq"]) == p.accountID
		case "text":
			value, _ := data["text"].(string)
			text.WriteString(value)
		case "image", "file":
			kind, _ := segment["type"].(string)
			raw, _ := data["url"].(string)
			name, _ := data["name"].(string)
			id, _ := data["file_id"].(string)
			if name == "" && kind == "file" {
				name, _ = data["file"].(string)
			}
			media = append(media, qqMedia{kind: kind, name: name, url: raw, fileID: id})
		}
	}
	content := strings.TrimSpace(text.String())
	if !mentioned && content != "/whoami" {
		return
	}
	mid := jsonInt64(event, "message_id")
	if mid == 0 {
		return
	}
	if p.dedup.IsDuplicate(fmt.Sprintf("%d:%d", gid, mid)) {
		return
	}
	if strings.HasPrefix(content, "/file ") && mentioned {
		p.lifecycleMu.Lock()
		pending, found := p.pendingFiles[key]
		p.lifecycleMu.Unlock()
		if !found || time.Since(pending.at) > 10*time.Minute {
			return
		}
		media = append(media, pending.media)
		content = strings.TrimSpace(strings.TrimPrefix(content, "/file "))
	}
	if content == "" && len(media) == 0 {
		return
	}
	rctx := &replyContext{messageType: "group", userID: uid, groupID: gid, messageID: int32(mid)}
	msg := &core.Message{Platform: "qq", MessageID: strconv.FormatInt(mid, 10),
		ChannelID: fmt.Sprintf("qq:%s:%d", p.accountID, gid), UserID: fmt.Sprintf("qq:%s:%d", p.accountID, uid),
		ChatName: strconv.FormatInt(gid, 10), Content: content, ReplyCtx: rctx}
	msg.SessionKey = msg.ChannelID + ":" + msg.UserID
	p.dispatchGuarded(msg, media)
}

func (p *Platform) dispatchGuarded(msg *core.Message, media []qqMedia) {
	p.lifecycleMu.Lock()
	if p.stopped || p.ctx == nil || p.mediaHandler == nil || p.mediaGuard == nil {
		p.lifecycleMu.Unlock()
		return
	}
	select {
	case p.inboundSlots <- struct{}{}:
	default:
		p.lifecycleMu.Unlock()
		return
	}
	ctx := p.ctx
	var admission *core.InboundMediaAdmission
	var err error
	if len(media) > 0 {
		admission, err = p.mediaGuard.AdmitMedia(ctx, msg, len(media))
	}
	p.workers.Add(1)
	p.lifecycleMu.Unlock()
	go func() {
		defer p.workers.Done()
		defer func() { <-p.inboundSlots }()
		if err != nil {
			_ = p.Reply(ctx, msg.ReplyCtx, p.mediaGuard.MediaFailure(err))
			return
		}
		if admission != nil {
			defer admission.Close()
			ctx = admission.Context
			remaining := admission.MaxBytes
			for _, ref := range media {
				data, mime, e := p.fetchGuarded(ctx, msg, ref, remaining)
				if e != nil {
					_ = p.Reply(ctx, msg.ReplyCtx, p.mediaGuard.MediaFailure(e))
					return
				}
				remaining -= int64(len(data))
				if ref.kind == "image" {
					msg.Images = append(msg.Images, core.ImageAttachment{Data: data, MimeType: mime})
				} else {
					msg.Files = append(msg.Files, core.FileAttachment{FileName: ref.name, Data: data, MimeType: mime})
				}
			}
			admission.Downloaded()
		}
		if ctx.Err() == nil {
			p.mediaHandler(ctx, p, msg)
		}
	}()
}

func safeFileName(name string) bool {
	return name != "" && len(name) <= 200 && path.Base(name) == name && name != "." && name != ".." && !strings.ContainsAny(name, "\\:\x00\r\n")
}

func (p *Platform) fetchGuarded(ctx context.Context, msg *core.Message, ref qqMedia, budget int64) ([]byte, string, error) {
	if budget <= 0 || ref.kind == "file" && !safeFileName(ref.name) {
		return nil, "", fmt.Errorf("qq: invalid attachment")
	}
	raw := ref.url
	if raw == "" && ref.fileID != "" {
		rctx := msg.ReplyCtx.(*replyContext)
		result, err := p.callAPIContext(ctx, "get_group_file_url", map[string]any{"group_id": strconv.FormatInt(rctx.groupID, 10), "file_id": ref.fileID})
		if err != nil {
			return nil, "", err
		}
		raw, _ = result["url"].(string)
	}
	if !qqDownloadURL(raw) {
		return nil, "", fmt.Errorf("qq: unsupported attachment URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, "", err
	}
	client := p.mediaClient
	if client == nil {
		client = qqMediaClient()
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("qq: attachment transport failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > budget {
		return nil, "", fmt.Errorf("qq: attachment unavailable or too large")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, budget+1))
	if err != nil || int64(len(data)) > budget {
		return nil, "", fmt.Errorf("qq: attachment exceeds budget")
	}
	return data, http.DetectContentType(data), nil
}

func qqDownloadURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 8192 || u.User != nil || u.Fragment != "" || u.Scheme != "https" && u.Scheme != "http" || u.Port() != "" && u.Port() != "443" && u.Port() != "80" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, root := range []string{"qq.com", "qq.com.cn", "qpic.cn", "gtimg.cn", "qqmail.com", "weiyun.com"} {
		if host == root || strings.HasSuffix(host, "."+root) {
			return true
		}
	}
	return false
}

func qqMediaClient() *http.Client {
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 20 * time.Second}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil || len(ips) == 0 {
			return nil, fmt.Errorf("qq: attachment DNS failed")
		}
		for _, ip := range ips {
			ip = ip.Unmap()
			if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				return nil, fmt.Errorf("qq: non-public attachment address")
			}
			for _, block := range []string{"100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001::/32", "2001:db8::/32", "2002::/16", "64:ff9b::/96", "64:ff9b:1::/48", "::/96", "fec0::/10"} {
				if netip.MustParsePrefix(block).Contains(ip) {
					return nil, fmt.Errorf("qq: special attachment address")
				}
			}
		}
		dialer := net.Dialer{Timeout: 15 * time.Second}
		for _, ip := range ips {
			if conn, e := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port)); e == nil {
				return conn, nil
			}
		}
		return nil, fmt.Errorf("qq: attachment connection failed")
	}
	return &http.Client{Transport: transport, Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
