package main

import "time"

type localServiceStatus struct {
	Service, Platform, Agent string
	Started, ConnectedAt     time.Time
	UpdatePaused             bool
	Connections              []connectionState `json:",omitempty"`
	WeComChat                []wecomChatStatus `json:",omitempty"`
}

func (m *operatorManager) serviceStatus() *localServiceStatus {
	out := &localServiceStatus{Service: "offline", Platform: "stopped", Agent: "unchecked", Started: m.started}
	if m.service != nil {
		if m.wecomChat != nil {
			out.WeComChat = m.wecomChat.snapshot()
		}
		out.UpdatePaused = m.service.UpdatePaused()
		out.Service = "running"
		if m.stopping {
			out.Service = "stopping"
		}
		out.Agent = "unavailable"
		if m.service.AgentReady() {
			out.Agent = "ready"
		}
		out.Platform = "unknown"
		if m.platform != nil {
			out.Platform, out.ConnectedAt = m.platform.ConnectionStatus()
			if reporter, ok := m.platform.(interface{ ConnectionStatuses() []connectionState }); ok {
				out.Connections = reporter.ConnectionStatuses()
			}
		}
	}
	return out
}
