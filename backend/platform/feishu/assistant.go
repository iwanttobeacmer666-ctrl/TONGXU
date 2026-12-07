package feishu

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/internal/groupchat"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func (p *Platform) SetInboundMediaGuard(g core.InboundMediaGuard, h func(context.Context, core.Platform, *core.Message)) {
	p.inbound.Guard, p.inbound.Handler = g, h
}
func (p *Platform) assistantReply(ctx context.Context, rctx any, content string) error {
	rc, ok := rctx.(replyContext)
	if !ok || rc.chatID == "" {
		return fmt.Errorf("invalid group reply context")
	}
	for _, part := range core.SplitMessageCodeFenceAware(content, 3000) {
		body, _ := json.Marshal(map[string]string{"text": part})
		if err := p.sendNewMessageToChat(ctx, rc, larkim.MsgTypeText, string(body)); err != nil {
			return err
		}
	}
	return nil
}
func (p *Platform) setAssistantState(state string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.assistantState == "stopped" && state == "connected" {
		return
	}
	p.assistantState = state
	if state == "connected" {
		p.assistantConnectedAt = time.Now().UTC()
	} else {
		p.assistantConnectedAt = time.Time{}
	}
}
func (p *Platform) ConnectionStatus() (string, time.Time) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.assistantState == "connected" && p.botOpenID == "" {
		return "connecting", time.Time{}
	}
	return p.assistantState, p.assistantConnectedAt
}

// The installed SDK exposes connection events through its logger. Observe its
// actual connect/disconnect events, without ever logging signed WebSocket URLs.
type assistantWSLogger struct{ p *Platform }

func (l *assistantWSLogger) Debug(context.Context, ...interface{}) {}
func (l *assistantWSLogger) Warn(context.Context, ...interface{})  {}
func (l *assistantWSLogger) Error(_ context.Context, args ...interface{}) {
	s := fmt.Sprint(args...)
	if strings.Contains(s, "connect failed") || strings.Contains(s, "receive message failed") || strings.Contains(s, "connection is closed") {
		l.p.mu.Lock()
		if l.p.assistantState != "stopped" {
			l.p.assistantState = "connecting"
			l.p.assistantConnectedAt = time.Time{}
		}
		l.p.mu.Unlock()
	}
}
func (l *assistantWSLogger) Info(_ context.Context, args ...interface{}) {
	s := fmt.Sprint(args...)
	if strings.Contains(s, "disconnected to ") {
		l.Error(context.Background(), "connection is closed")
	} else if strings.Contains(s, "connected to ") {
		l.p.setAssistantState("connected")
		if l.p.assistantDiagnostics {
			slog.Info("飞书长连接已建立", "bot_identified", l.p.getBotOpenID() != "")
		}
	}
}

type assistantResource struct {
	messageID, key, name, kind string
	quoted                     bool
}

// Parse only metadata. In particular the upstream post/quote parsers perform
// eager downloads and must not be called before the assistant's admission gate.
func assistantParts(kind, raw, messageID string, mentions []*larkim.MentionEvent, bot string) (string, []assistantResource, error) {
	if len(raw) > 64<<10 {
		return "", nil, fmt.Errorf("message too large")
	}
	var body struct {
		Text        string `json:"text"`
		ImageKey    string `json:"image_key"`
		FileKey     string `json:"file_key"`
		FileName    string `json:"file_name"`
		Recognition string `json:"recognition"`
	}
	if json.Unmarshal([]byte(raw), &body) != nil {
		return "", nil, fmt.Errorf("invalid content")
	}
	var resources []assistantResource
	var text string
	switch kind {
	case "text":
		text = stripMentions(body.Text, mentions, bot)
	case "image":
		resources = append(resources, assistantResource{messageID: messageID, key: body.ImageKey, kind: "image"})
	case "file":
		resources = append(resources, assistantResource{messageID: messageID, key: body.FileKey, name: body.FileName, kind: "file"})
	case "audio":
		text = body.Recognition
		if text == "" {
			resources = append(resources, assistantResource{messageID: messageID, key: body.FileKey, kind: "audio"})
		}
	case "post":
		var post postLang
		if json.Unmarshal([]byte(raw), &post) != nil {
			return "", nil, fmt.Errorf("invalid post")
		}
		if post.Content == nil {
			var langs map[string]postLang
			if json.Unmarshal([]byte(raw), &langs) != nil {
				return "", nil, fmt.Errorf("invalid post")
			}
			for _, lang := range []string{"zh_cn", "en_us", "ja_jp"} {
				if v, ok := langs[lang]; ok {
					post = v
					break
				}
			}
			if post.Content == nil {
				for _, v := range langs {
					post = v
					break
				}
			}
		}
		var parts []string
		if post.Title != "" {
			parts = append(parts, post.Title)
		}
		for _, line := range post.Content {
			for _, e := range line {
				switch e.Tag {
				case "text", "md", "markdown", "code_block":
					parts = append(parts, e.Text)
				case "a":
					parts = append(parts, e.Text+" "+e.Href)
				case "at":
					if !isPostBotMention(e.UserId, bot, mentions) {
						parts = append(parts, "@"+e.UserId)
					}
				case "img":
					resources = append(resources, assistantResource{messageID: messageID, key: e.ImageKey, kind: "image"})
				}
			}
		}
		for _, f := range post.Files {
			if f.IsFolder {
				return "", nil, fmt.Errorf("folder attachment unsupported")
			}
			resources = append(resources, assistantResource{messageID: messageID, key: f.FileKey, name: f.FileName, kind: "file"})
		}
		text = strings.Join(parts, "\n")
	default:
		return "", nil, fmt.Errorf("message type unsupported")
	}
	if len(text) > 32<<10 || len(resources) > 20 {
		return "", nil, fmt.Errorf("message limit exceeded")
	}
	return strings.TrimSpace(text), resources, nil
}

func (p *Platform) onAssistantMessage(event *larkim.P2MessageReceiveV1) error {
	if event == nil || event.Event == nil || event.Event.Message == nil || event.Event.Sender == nil {
		return nil
	}
	e, sender := event.Event.Message, event.Event.Sender
	bot := p.getBotOpenID()
	mentioned := bot != "" && isBotMentioned(e.Mentions, bot)
	if p.assistantDiagnostics {
		slog.Info("飞书消息事件已收到", "group", stringValue(e.ChatType) == "group", "mentioned", mentioned,
			"sender_identified", sender.SenderId != nil && stringValue(sender.SenderId.OpenId) != "")
	}
	if stringValue(e.ChatType) != "group" || stringValue(sender.SenderType) != "user" || sender.SenderId == nil {
		return nil
	}
	// Never fall back to user_id/union_id: enrollment uses the app-scoped open_id.
	user := stringValue(sender.SenderId.OpenId)
	group, id := stringValue(e.ChatId), stringValue(e.MessageId)
	if !mentioned || user == "" || group == "" || id == "" || strings.ContainsAny(user+group+id, ":\x00\r\n") {
		return nil
	}
	if e.CreateTime != nil {
		if ms, err := time.ParseDuration(*e.CreateTime + "ms"); err == nil && core.IsOldMessage(time.Unix(0, int64(ms))) {
			return nil
		}
	}
	if p.dedup.IsDuplicate(id) {
		return nil
	}
	kind, raw := stringValue(e.MessageType), stringValue(e.Content)
	text, resources, parseErr := assistantParts(kind, raw, id, e.Mentions, bot)
	qualifiedGroup := groupchat.Identity("feishu", p.appID, group)
	msg := &core.Message{Platform: "feishu", MessageID: id, ChannelID: qualifiedGroup, UserID: groupchat.Identity("feishu", p.appID, user), ChatName: group, Content: text, FromVoice: kind == "audio", SessionKey: qualifiedGroup + ":" + user, ReplyCtx: replyContext{messageID: id, chatID: group}}
	parent := stringValue(e.ParentId)
	count := len(resources)
	if parent != "" && count == 0 {
		count = 1 // Reserve before fetching quote metadata; check exact count below.
	}
	if parseErr != nil {
		count = 1
	}
	p.inbound.Dispatch(p, msg, count, func(ctx context.Context, budget int64, maxCount int) error {
		if parseErr != nil {
			return parseErr
		}
		if parent != "" {
			quoted, media, err := p.assistantQuote(ctx, parent, group, user)
			if err != nil {
				return err
			}
			msg.ExtraContent = quoted
			for j := range media {
				media[j].quoted = true
			}
			resources = append(resources, media...)
		}
		if len(resources) > 20 || (maxCount > 0 && len(resources) > maxCount) || len(msg.Content)+len(msg.ExtraContent) > 32<<10 {
			return fmt.Errorf("message limit exceeded")
		}
		for _, r := range resources {
			if r.key == "" || strings.ContainsAny(r.key+r.messageID, "/\\?#:\x00\r\n") || r.kind == "file" && !groupchat.FileName(r.name) || budget <= 0 {
				return fmt.Errorf("invalid attachment")
			}
			data, err := p.assistantResource(ctx, r, budget)
			if err != nil {
				return fmt.Errorf("attachment download failed")
			}
			budget -= int64(len(data))
			if r.kind == "audio" {
				transcript, err := p.assistantTranscribe(ctx, data)
				if err != nil {
					return err
				}
				if r.quoted {
					msg.ExtraContent += "\n" + transcript
				} else {
					msg.Content = transcript
				}
			} else if r.kind == "image" {
				msg.Images = append(msg.Images, core.ImageAttachment{Data: data, MimeType: http.DetectContentType(data)})
			} else {
				msg.Files = append(msg.Files, core.FileAttachment{FileName: r.name, Data: data, MimeType: http.DetectContentType(data)})
			}
		}
		return nil
	})
	return nil
}

func (p *Platform) assistantQuote(ctx context.Context, id, group, user string) (string, []assistantResource, error) {
	if id == "" || strings.ContainsAny(id, "/\\?#:\x00\r\n") {
		return "", nil, fmt.Errorf("invalid quote")
	}
	resp, err := p.client.Get(ctx, "/open-apis/im/v1/messages/"+url.PathEscape(id), nil, larkcore.AccessTokenTypeTenant)
	if err != nil || len(resp.RawBody) > 128<<10 {
		return "", nil, fmt.Errorf("quoted message unavailable")
	}
	var result struct {
		Code int `json:"code"`
		Data struct {
			Items []struct {
				MessageID string `json:"message_id"`
				ChatID    string `json:"chat_id"`
				Type      string `json:"msg_type"`
				Sender    struct {
					ID   string `json:"id"`
					Type string `json:"sender_type"`
				} `json:"sender"`
				Body struct {
					Content string `json:"content"`
				} `json:"body"`
			} `json:"items"`
		} `json:"data"`
	}
	if json.Unmarshal(resp.RawBody, &result) != nil || result.Code != 0 {
		return "", nil, fmt.Errorf("quoted message unavailable")
	}
	for _, item := range result.Data.Items {
		if item.MessageID != id || item.ChatID != group {
			continue
		}
		text, resources, err := assistantParts(item.Type, item.Body.Content, id, nil, p.getBotOpenID())
		// A quote must not import another member's attachments into this workspace.
		if len(resources) > 0 && (item.Sender.Type != "user" || item.Sender.ID != user) {
			return "", nil, fmt.Errorf("quoted attachment belongs to another sender")
		}
		return text, resources, err
	}
	return "", nil, fmt.Errorf("quoted message group mismatch")
}
