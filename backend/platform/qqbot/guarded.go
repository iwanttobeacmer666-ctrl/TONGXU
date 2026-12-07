package qqbot

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/internal/groupchat"
)

// Tongxu owns admission, authorization and tasks. No upstream Engine shortcut
// (including permission buttons) may bypass that boundary.
func (p *Platform) SetInboundMediaGuard(g core.InboundMediaGuard, h func(context.Context, core.Platform, *core.Message)) {
	p.mediaGuard, p.mediaHandler = g, h
}

func (p *Platform) ConnectionStatus() (string, time.Time) {
	p.mediaMu.Lock()
	defer p.mediaMu.Unlock()
	if p.mediaStopped {
		return "stopped", time.Time{}
	}
	if p.connectedAt.IsZero() || p.reconnecting.Load() {
		return "connecting", time.Time{}
	}
	return "connected", p.connectedAt
}

func opaqueID(id string) bool {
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

func attachmentName(name string) bool {
	return name != "" && len(name) <= 200 && path.Base(name) == name && name != "." && name != ".." && !strings.ContainsAny(name, "\\:\x00\r\n")
}

func (p *Platform) handleGuardedGroup(kind string, raw json.RawMessage) {
	var event struct {
		ID          string            `json:"id"`
		Group       string            `json:"group_openid"`
		Content     string            `json:"content"`
		Timestamp   string            `json:"timestamp"`
		Attachments []attachment      `json:"attachments"`
		Elements    []msgElement      `json:"msg_elements"`
		Reference   *messageReference `json:"message_reference"`
		Author      struct {
			ID   string `json:"member_openid"`
			Name string `json:"username"`
			Bot  bool   `json:"bot"`
		} `json:"author"`
		Mentions []struct {
			IsYou bool `json:"is_you"`
		} `json:"mentions"`
	}
	if len(raw) > 256<<10 || json.Unmarshal(raw, &event) != nil || !opaqueID(event.Group) || !opaqueID(event.Author.ID) || event.Author.Bot || event.ID == "" || len(event.ID) > 1024 {
		return
	}
	receivedAt := time.Now()
	if ts, err := time.Parse(time.RFC3339, event.Timestamp); err == nil {
		if core.IsOldMessage(ts) {
			return
		}
		if ts.Before(receivedAt) {
			receivedAt = ts
		}
	}
	p.mediaMu.Lock()
	self := p.selfID
	p.mediaMu.Unlock()
	mentioned := kind == "GROUP_AT_MESSAGE_CREATE"
	for _, m := range event.Mentions {
		mentioned = mentioned || m.IsYou
	}
	for _, id := range []string{p.appID, self} {
		if id != "" {
			mentioned = mentioned || strings.Contains(event.Content, "<@"+id+">") || strings.Contains(event.Content, "<@!"+id+">")
		}
	}
	if !mentioned {
		return
	} // Full-group events are supported; natural interjection is deferred.
	content := event.Content
	for _, id := range []string{p.appID, self} {
		if id != "" {
			content = strings.ReplaceAll(strings.ReplaceAll(content, "<@"+id+">", ""), "<@!"+id+">", "")
		}
	}
	var quoted []string
	media := append([]attachment(nil), event.Attachments...)
	addQuotedMedia := func(attachments []attachment) {
		media = append(media, attachments...)
		for _, a := range attachments {
			if a.ASR != "" {
				quoted = append(quoted, a.ASR)
			}
		}
	}
	var collect func([]msgElement, int) bool
	collect = func(elements []msgElement, depth int) bool {
		if depth > 8 || len(elements) > 100 {
			return false
		}
		for _, el := range elements {
			if el.Content != "" {
				quoted = append(quoted, el.Content)
			}
			addQuotedMedia(el.Attachments)
			if !collect(el.Elements, depth+1) {
				return false
			}
		}
		return true
	}
	if !collect(event.Elements, 0) {
		return
	}
	if event.Reference != nil {
		if text := inlineQuotedText(event.Reference); text != "" {
			quoted = append(quoted, text)
		}
		for _, ref := range []*quotedMessage{event.Reference.Message, event.Reference.ReferencedMessage, event.Reference.SourceMessage} {
			if ref != nil {
				addQuotedMedia(ref.Attachments)
			}
		}
	}
	seenMedia := map[string]bool{}
	unique := media[:0]
	for _, a := range media {
		key := a.ContentType + "\x00" + a.URL + "\x00" + a.Filename
		if !seenMedia[key] {
			unique = append(unique, a)
			seenMedia[key] = true
		}
	}
	media = unique
	// Voice text is supplied by QQ; do not silently drop an untranscribed voice.
	fromVoice := false
	for _, a := range event.Attachments {
		if a.ContentType == "voice" || strings.HasPrefix(a.ContentType, "audio/") {
			fromVoice = true
			if a.ASR != "" {
				content += "\n" + a.ASR
			}
		}
	}
	if p.dedup.IsDuplicate(event.Group + ":" + event.ID) {
		return
	}
	group, user := "qq:"+p.appID+":"+event.Group, "qq:"+p.appID+":"+event.Author.ID
	rctx := &replyContext{messageType: "group", groupOpenID: event.Group, userOpenID: event.Author.ID, eventMsgID: event.ID, receivedAt: receivedAt}
	msg := &core.Message{Platform: "qq", MessageID: event.ID, ChannelID: group, UserID: user, UserName: event.Author.Name, ChatName: event.Group, SessionKey: group + ":" + user, Content: strings.TrimSpace(content), ExtraContent: strings.Join(quoted, "\n"), ReplyCtx: rctx, FromVoice: fromVoice}
	if len(msg.Content)+len(msg.ExtraContent) > 32<<10 {
		return
	}
	p.dispatchGuarded(msg, media)
}

func (p *Platform) dispatchGuarded(msg *core.Message, media []attachment) {
	p.mediaMu.Lock()
	if p.mediaStopped || p.ctx == nil || p.mediaHandler == nil || p.mediaGuard == nil {
		p.mediaMu.Unlock()
		return
	}
	release, busy := p.inboundSlots.Take(p.mediaGuard, msg)
	if release == nil {
		p.mediaMu.Unlock()
		return
	}
	ctx := p.ctx
	var admission *core.InboundMediaAdmission
	var err error
	if !busy && len(media) > 0 {
		admission, err = p.mediaGuard.AdmitMedia(ctx, msg, len(media))
	}
	p.mediaWG.Add(1)
	p.mediaMu.Unlock()
	go func() {
		defer p.mediaWG.Done()
		defer release()
		if busy {
			groupchat.ReplyBusy(ctx, p, p.mediaGuard, msg)
			return
		}
		if err != nil {
			_ = p.Reply(ctx, msg.ReplyCtx, p.mediaGuard.MediaFailure(err))
			return
		}
		if admission != nil {
			defer admission.Close()
			ctx = admission.Context
			budget := admission.MaxBytes
			for _, a := range media {
				if a.ContentType == "voice" || strings.HasPrefix(a.ContentType, "audio/") {
					if a.ASR == "" {
						err = fmt.Errorf("QQ voice transcription unavailable")
						break
					}
					continue
				}
				var data []byte
				data, err = p.fetchGuarded(ctx, a, budget)
				if err != nil {
					break
				}
				budget -= int64(len(data))
				if strings.HasPrefix(a.ContentType, "image/") {
					msg.Images = append(msg.Images, core.ImageAttachment{Data: data, MimeType: http.DetectContentType(data)})
				} else {
					msg.Files = append(msg.Files, core.FileAttachment{FileName: a.Filename, Data: data, MimeType: http.DetectContentType(data)})
				}
			}
			if err != nil {
				_ = p.Reply(ctx, msg.ReplyCtx, p.mediaGuard.MediaFailure(err))
				return
			}
			admission.Downloaded()
		}
		if ctx.Err() == nil {
			p.mediaHandler(ctx, p, msg)
		}
	}()
}

func (p *Platform) fetchGuarded(ctx context.Context, a attachment, budget int64) ([]byte, error) {
	if budget <= 0 || a.Size < 0 || a.Size > budget || !strings.HasPrefix(a.ContentType, "image/") && !attachmentName(a.Filename) || !officialMediaURL(a.URL) {
		return nil, fmt.Errorf("QQ attachment invalid or too large")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
	if err != nil {
		return nil, fmt.Errorf("QQ attachment URL invalid")
	}
	client := p.mediaClient
	if client == nil {
		client = officialMediaClient()
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("QQ attachment transport failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > budget {
		return nil, fmt.Errorf("QQ attachment unavailable or too large")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, budget+1))
	if err != nil || int64(len(data)) > budget {
		return nil, fmt.Errorf("QQ attachment incomplete or too large")
	}
	return data, nil
}

// Never retry a message after an ambiguous transport failure: duplicate task
// results and approvals are worse than an explicit delivery failure.
func (p *Platform) guardedAPI(ctx context.Context, endpoint string, body any, result any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		token, err := p.getAccessToken()
		if err != nil {
			return fmt.Errorf("QQ authentication failed")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.apiBase()+endpoint, bytes.NewReader(data))
		if err != nil {
			return fmt.Errorf("QQ API request invalid")
		}
		req.Header.Set("Authorization", "QQBot "+token)
		req.Header.Set("Content-Type", "application/json")
		client := *core.HTTPClient
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("QQ API transport failed")
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			if p.refreshToken() != nil {
				return fmt.Errorf("QQ token refresh failed")
			}
			continue
		}
		if readErr != nil {
			return fmt.Errorf("QQ API response incomplete")
		}
		var failure struct {
			Code int64 `json:"code"`
		}
		_ = json.Unmarshal(raw, &failure)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 || failure.Code != 0 {
			return &core.DeliveryRejection{HTTPStatus: resp.StatusCode, Code: fmt.Sprint(failure.Code)}
		}
		if result != nil && json.Unmarshal(raw, result) != nil {
			return fmt.Errorf("QQ API response invalid")
		}
		return nil
	}
	return fmt.Errorf("QQ authentication failed")
}

func (p *Platform) sendGuardedText(ctx context.Context, reply any, text string, proactive bool) error {
	r, ok := reply.(*replyContext)
	if !ok || r.messageType != "group" || !opaqueID(r.groupOpenID) {
		return fmt.Errorf("QQ reply context invalid")
	}
	for _, chunk := range core.SplitMessageCodeFenceAware(text, messageMaxLen) {
		if err := p.sendGuardedBody(ctx, r, map[string]any{"msg_type": 0, "content": chunk}, proactive); err != nil {
			return err
		}
	}
	return nil
}

func waitSend(ctx context.Context, when time.Time) error {
	if delay := time.Until(when); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	return ctx.Err()
}

func (p *Platform) sendGuardedBody(ctx context.Context, r *replyContext, body map[string]any, proactive bool) error {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	passive := !proactive && r.eventMsgID != "" && !r.receivedAt.IsZero() && time.Since(r.receivedAt) < 290*time.Second && r.passiveCount < 5
	if passive {
		r.passiveCount++
		body["msg_id"], body["msg_seq"] = r.eventMsgID, r.passiveCount
	} else {
		if p.nextGroupSend == nil {
			p.nextGroupSend = map[string]time.Time{}
		}
		when := p.nextGroupSend[r.groupOpenID]
		if p.nextBotSend.After(when) {
			when = p.nextBotSend
		}
		if err := waitSend(ctx, when); err != nil {
			return err
		}
		p.nextBotSend = time.Now().Add(2100 * time.Millisecond) // safe for unverified bots too: <30/minute
		p.nextGroupSend[r.groupOpenID] = time.Now().Add(3100 * time.Millisecond)
	}
	return p.guardedAPI(ctx, "/v2/groups/"+r.groupOpenID+"/messages", body, nil)
}

func (p *Platform) sendGuardedFile(ctx context.Context, reply any, kind int, name string, data []byte) error {
	r, ok := reply.(*replyContext)
	if !ok || r.messageType != "group" || !opaqueID(r.groupOpenID) || !attachmentName(name) || len(data) == 0 || len(data) > 8<<20 {
		return fmt.Errorf("QQ output file invalid or too large")
	}
	base := "/v2/groups/" + r.groupOpenID
	prefix := data
	if len(prefix) > 10002432 {
		prefix = prefix[:10002432]
	}
	var prepared struct {
		UploadID  string      `json:"upload_id"`
		BlockSize json.Number `json:"block_size"`
		Parts     []struct {
			Index int         `json:"index"`
			URL   string      `json:"presigned_url"`
			Size  json.Number `json:"block_size"`
		} `json:"parts"`
	}
	body := map[string]any{"file_type": kind, "file_name": name, "file_size": fmt.Sprint(len(data)), "md5": fmt.Sprintf("%x", md5.Sum(data)), "sha1": fmt.Sprintf("%x", sha1.Sum(data)), "md5_10m": fmt.Sprintf("%x", md5.Sum(prefix))}
	if err := p.guardedAPI(ctx, base+"/upload_prepare", body, &prepared); err != nil {
		return err
	}
	if prepared.UploadID == "" || len(prepared.UploadID) > 4096 || len(prepared.Parts) > 64 {
		return fmt.Errorf("QQ upload preparation invalid")
	}
	sort.Slice(prepared.Parts, func(i, j int) bool { return prepared.Parts[i].Index < prepared.Parts[j].Index })
	offset := 0
	for i, part := range prepared.Parts {
		size, e := part.Size.Int64()
		if part.Size == "" {
			size, e = prepared.BlockSize.Int64()
			if size > int64(len(data)-offset) {
				size = int64(len(data) - offset)
			}
		}
		if e != nil || size <= 0 || size > int64(len(data)-offset) || part.Index < 0 || !officialMediaURL(part.URL) || i > 0 && part.Index == prepared.Parts[i-1].Index {
			return fmt.Errorf("QQ upload part invalid")
		}
		block := data[offset : offset+int(size)]
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, part.URL, bytes.NewReader(block))
		if err != nil {
			return fmt.Errorf("QQ upload URL invalid")
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		client := p.mediaClient
		if client == nil {
			client = officialMediaClient()
		}
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("QQ upload transport failed")
		}
		resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("QQ upload HTTP %d", resp.StatusCode)
		}
		if err := p.guardedAPI(ctx, base+"/upload_part_finish", map[string]any{"upload_id": prepared.UploadID, "part_index": part.Index, "block_size": fmt.Sprint(size), "md5": fmt.Sprintf("%x", md5.Sum(block))}, nil); err != nil {
			return err
		}
		offset += int(size)
	}
	if len(prepared.Parts) > 0 && offset != len(data) {
		return fmt.Errorf("QQ upload parts incomplete")
	}
	var file struct {
		Info string `json:"file_info"`
	}
	if err := p.guardedAPI(ctx, base+"/files", map[string]any{"file_type": kind, "file_name": name, "upload_id": prepared.UploadID, "srv_send_msg": false}, &file); err != nil {
		return err
	}
	if file.Info == "" {
		return fmt.Errorf("QQ upload returned no file_info")
	}
	return p.sendGuardedBody(ctx, r, map[string]any{"msg_type": 7, "media": map[string]any{"file_info": file.Info}}, false)
}

var _ core.InboundMediaConfigurer = (*Platform)(nil)
