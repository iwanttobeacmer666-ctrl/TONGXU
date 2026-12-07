package dingtalk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/internal/groupchat"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
)

func (p *Platform) SetInboundMediaGuard(g core.InboundMediaGuard, h func(context.Context, core.Platform, *core.Message)) {
	p.inbound.Guard, p.inbound.Handler = g, h
}
func (p *Platform) assistantReply(ctx context.Context, rctx any, content string) error {
	rc, ok := rctx.(replyContext)
	if !ok || !rc.isGroup || rc.conversationId == "" {
		return fmt.Errorf("invalid group reply context")
	}
	for _, part := range core.SplitMessageCodeFenceAware(content, 3000) {
		var err error
		route := "session_webhook"
		if rc.useProactiveAPI() {
			route = "group_openapi"
			err = p.sendProactiveMessage(ctx, rc, part)
		} else {
			err = sendWebhookMarkdown(ctx, p.httpClient, rc, part)
		}
		if err != nil {
			if p.assistantDiagnostics {
				var rejection *core.DeliveryRejection
				if errors.As(err, &rejection) {
					slog.Warn("钉钉拒绝发送群回复", "route", route, "http_status", rejection.HTTPStatus, "code", rejection.SafeCode())
				} else {
					slog.Warn("钉钉群回复未获发送确认", "route", route)
				}
			}
			return err
		}
	}
	return nil
}

func assistantSessionWebhook(raw string, expires int64) string {
	if expires <= 0 || len(raw) > 8192 {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "oapi.dingtalk.com" || u.User != nil ||
		u.EscapedPath() != "/robot/sendBySession" || u.Fragment != "" || u.Query().Get("session") == "" {
		return ""
	}
	return raw
}

type assistantMedia struct{ code, name, kind string }

func assistantContent(kind string, content map[string]any, text string) (string, []assistantMedia, error) {
	str := func(k string) string { v, _ := content[k].(string); return v }
	switch kind {
	case "text":
		return text, nil, nil
	case "audio":
		if recognition := str("recognition"); recognition != "" {
			return recognition, nil, nil
		}
		return "", []assistantMedia{{kind: "untranscribed_audio"}}, nil
	case "picture", "image":
		return "", []assistantMedia{{code: str("downloadCode"), kind: "image"}}, nil
	case "file":
		return "", []assistantMedia{{code: str("downloadCode"), name: str("fileName"), kind: "file"}}, nil
	case "richText":
		plain, pictures := extractRichText(content)
		media := make([]assistantMedia, 0, len(pictures))
		for _, picture := range pictures {
			media = append(media, assistantMedia{code: picture.DownloadCode, kind: "image"})
		}
		return plain, media, nil
	default:
		return "", nil, fmt.Errorf("message type unsupported")
	}
}

func (p *Platform) onAssistantRaw(raw string) {
	if len(raw) > 256<<10 {
		return
	}
	var data chatbot.BotCallbackDataModel
	var envelope struct {
		InAtList  bool            `json:"isInAtList"`
		RobotCode string          `json:"robotCode"`
		Text      richTextContent `json:"text"`
		Content   map[string]any  `json:"content"`
	}
	if json.Unmarshal([]byte(raw), &data) != nil || json.Unmarshal([]byte(raw), &envelope) != nil {
		if p.assistantDiagnostics {
			slog.Warn("钉钉群消息回调无法解析")
		}
		return
	}
	isGroup := data.ConversationType == "2"
	validIdentity := data.SenderStaffId != "" && data.ConversationId != "" && data.MsgId != "" && !strings.ContainsAny(data.SenderStaffId+data.ConversationId, ":\x00\r\n")
	matchingRobot := envelope.RobotCode == "" || envelope.RobotCode == p.robotCode
	sameOrganization := data.ChatbotCorpId != "" && data.SenderCorpId == data.ChatbotCorpId
	if p.assistantDiagnostics {
		slog.Info("钉钉消息回调已收到", "group", isGroup, "mentioned", envelope.InAtList,
			"valid_identity", validIdentity, "matching_robot", matchingRobot, "same_organization", sameOrganization)
	}
	// Staff IDs are organization-local.
	if !isGroup || !envelope.InAtList || !validIdentity || !matchingRobot || !sameOrganization {
		return
	}
	if data.CreateAt > 0 && core.IsOldMessage(time.UnixMilli(data.CreateAt)) {
		return
	}
	if p.dedup.IsDuplicate(data.MsgId) {
		return
	}
	text, media, parseErr := assistantContent(data.Msgtype, envelope.Content, data.Text.Content)
	var quote string
	if envelope.Text.IsReplyMsg && envelope.Text.RepliedMsg != nil {
		ref := envelope.Text.RepliedMsg
		var content map[string]any
		if json.Unmarshal(ref.Content, &content) != nil {
			parseErr = fmt.Errorf("quoted message unavailable")
		} else {
			refText, _ := content["text"].(string)
			q, resources, err := assistantContent(ref.MsgType, content, refText)
			if err != nil {
				parseErr = err
			}
			quote = q
			// Only authenticated callback-supplied download codes are used; never
			// accept arbitrary URLs or query another user's workspace.
			media = append(media, resources...)
		}
	}
	group := groupchat.Identity("dingtalk", p.clientID, data.ConversationId)
	reply := replyContext{
		conversationId: data.ConversationId, senderStaffId: data.SenderStaffId, messageID: data.MsgId, isGroup: true,
		sessionWebhook:            assistantSessionWebhook(data.SessionWebhook, data.SessionWebhookExpiredTime),
		sessionWebhookExpiredTime: data.SessionWebhookExpiredTime,
	}
	msg := &core.Message{Platform: "dingtalk", ChannelID: group, MessageID: data.MsgId, UserID: groupchat.Identity("dingtalk", p.clientID, data.SenderStaffId), UserName: data.SenderNick, ChatName: data.ConversationTitle, SessionKey: group + ":" + data.SenderStaffId, Content: strings.TrimSpace(text), ExtraContent: quote, FromVoice: data.Msgtype == "audio", ReplyCtx: reply}
	if msg.ChatName == "" {
		msg.ChatName = data.ConversationId
	}
	count := len(media)
	if parseErr != nil || len(text)+len(quote) > 32<<10 {
		count = 1
		parseErr = fmt.Errorf("invalid message content")
	}
	p.inbound.Dispatch(p, msg, count, func(ctx context.Context, budget int64, _ int) error {
		if parseErr != nil {
			return parseErr
		}
		for _, a := range media {
			if a.kind == "untranscribed_audio" {
				return fmt.Errorf("voice transcription unavailable")
			}
			if a.code == "" || len(a.code) > 8192 || a.kind == "file" && !groupchat.FileName(a.name) {
				return fmt.Errorf("invalid attachment")
			}
			data, err := p.assistantDownload(ctx, a.code, budget)
			if err != nil {
				return err
			}
			budget -= int64(len(data))
			if a.kind == "image" {
				msg.Images = append(msg.Images, core.ImageAttachment{Data: data, MimeType: http.DetectContentType(data)})
			} else {
				msg.Files = append(msg.Files, core.FileAttachment{FileName: a.name, Data: data, MimeType: http.DetectContentType(data)})
			}
		}
		return nil
	})
}

func (p *Platform) assistantDownload(ctx context.Context, code string, budget int64) ([]byte, error) {
	if budget <= 0 {
		return nil, fmt.Errorf("attachment limit exceeded")
	}
	token, err := p.getAccessTokenContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("attachment authentication failed")
	}
	body, _ := json.Marshal(map[string]string{"robotCode": p.robotCode, "downloadCode": code})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.dingtalk.com/v1.0/robot/messageFiles/download", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-acs-dingtalk-access-token", token)
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("attachment URL unavailable")
	}
	meta, err := groupchat.ReadBody(resp, 16<<10)
	if err != nil {
		return nil, err
	}
	var result downloadResponse
	if json.Unmarshal(meta, &result) != nil || !groupchat.AllowedURL(result.DownloadUrl, "dingtalk.com", "alicdn.com", "aliyuncs.com") {
		return nil, fmt.Errorf("invalid attachment origin")
	}
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, result.DownloadUrl, nil)
	if err != nil {
		return nil, err
	}
	resp, err = p.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("attachment download failed")
	}
	return groupchat.ReadBody(resp, budget)
}
