package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

// The probe replies with callback identities only. It never admits downloads,
// creates a model runner, opens user files, or enrolls anybody.
type appProbeGuard struct{}

func (appProbeGuard) AdmitMedia(context.Context, *core.Message, int) (*core.InboundMediaAdmission, error) {
	return nil, nil
}
func (appProbeGuard) MediaFailure(error) string { return "" }

func newAppProbePlatform(platform string, diagnostics bool) (core.Platform, error) {
	if platform != "feishu" && platform != "dingtalk" {
		return nil, fmt.Errorf("unsupported application platform")
	}
	app := os.Getenv("CC_GROUP_BOT_ID")
	if app == "" || os.Getenv("CC_GROUP_BOT_SECRET") == "" {
		return nil, fmt.Errorf("application credentials missing")
	}
	options := appOptions(platform, &appSettings{AppID: app, RobotCode: os.Getenv("CC_GROUP_ROBOT_CODE")})
	if diagnostics {
		options["assistant_diagnostics"] = true
	}
	p, err := core.CreatePlatform(platform, options)
	if err != nil {
		return nil, fmt.Errorf("application platform configuration invalid")
	}
	return p, nil
}

func runAppProbe(platform string) error {
	p, err := newAppProbePlatform(platform, true)
	if err != nil {
		return err
	}
	if root := os.Getenv("CC_GROUP_PROBE_LOCK_ROOT"); root != "" {
		// Use the same per-app lock as Desktop-Operator.ps1. The probe owns
		// the handle so its connection cannot outlive the lock.
		key := sha256.Sum256([]byte(platform + ":" + os.Getenv("CC_GROUP_BOT_ID")))
		release, err := operatorLock(filepath.Join(root, fmt.Sprintf("bind-%X.lock", key)))
		if err != nil {
			return fmt.Errorf("此应用暂时无法启动连接测试。请先取消同序绑定或关闭其他测试窗口后重试")
		}
		defer release()
	}
	p.(core.InboundMediaConfigurer).SetInboundMediaGuard(appProbeGuard{}, func(ctx context.Context, p core.Platform, msg *core.Message) {
		if text := wecomProbeReply(msg); text != "" {
			if strings.TrimSpace(msg.Content) == "/whoami" {
				slog.Info("群身份已取得，可手动填入同序", "platform", platform, "用户ID", msg.UserID, "群ID", msg.ChannelID)
			}
			if err := p.Reply(ctx, msg.ReplyCtx, text); err != nil {
				slog.Warn("平台探针已收到消息，但群回复发送失败", "platform", platform)
			}
		}
	})
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return serveWecomProbe(ctx, p)
}
