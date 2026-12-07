package main

import (
	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/groupassistant"
	"testing"
)

func TestApplicationConnectionDoesNotLoadOtherPlatforms(t *testing.T) {
	t.Setenv("CC_GROUP_BOT_ID", "app1")
	t.Setenv("CC_GROUP_BOT_SECRET", "synthetic-secret")
	for _, platform := range []string{"feishu", "dingtalk"} {
		cfg := settings{Config: groupassistant.Config{Platform: platform, Owner: groupassistant.AppIdentity(platform, "app1", "owner"), Groups: []string{groupassistant.AppIdentity(platform, "app1", "chat")}}, Application: &appSettings{AppID: "app1"}}
		p, err := newConnections(cfg)
		if err != nil {
			t.Fatal(err)
		}
		set := p.(*connectionSet)
		if len(set.platforms) != 1 || set.platforms[0].Name() != platform {
			t.Fatal("wrong connection")
		}
		if _, ok := set.platforms[0].(core.InboundMediaConfigurer); !ok {
			t.Fatal("guard missing")
		}
		cfg.Owner = groupassistant.AppIdentity(platform, "other", "owner")
		if validateConnectionRoster(cfg) == nil {
			t.Fatal("foreign owner allowed")
		}
	}
}
