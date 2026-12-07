package dingtalk

import (
	"net"
	"net/http"
	"time"

	"github.com/chenhg5/cc-connect/platform/internal/groupchat"
)

type assistantHTTPTransport struct {
	official http.RoundTripper
	media    http.RoundTripper
}

func newAssistantHTTPClient() *http.Client {
	client := groupchat.HTTPClient()
	client.Transport = assistantHTTPTransport{
		official: &http.Transport{
			DialContext:            (&net.Dialer{Timeout: 15 * time.Second}).DialContext,
			DisableKeepAlives:      true,
			MaxResponseHeaderBytes: 32 << 10,
			TLSHandshakeTimeout:    10 * time.Second,
			ResponseHeaderTimeout:  20 * time.Second,
		},
		media: client.Transport,
	}
	return client
}

func (t assistantHTTPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if isOfficialAssistantAPI(req) {
		return t.official.RoundTrip(req)
	}
	return t.media.RoundTrip(req)
}

// Only known DingTalk API POSTs use normal system dialing. Media URLs returned
// by the API still use the DNS-pinning transport, even on a DingTalk domain.
func isOfficialAssistantAPI(req *http.Request) bool {
	u := req.URL
	if req.Method != http.MethodPost || u.Scheme != "https" || u.User != nil ||
		u.Opaque != "" || u.Fragment != "" || (req.Host != "" && req.Host != u.Host) {
		return false
	}
	switch u.Host {
	case "api.dingtalk.com":
		switch u.EscapedPath() {
		case "/v1.0/oauth2/accessToken", "/v1.0/robot/groupMessages/send", "/v1.0/robot/messageFiles/download":
			return u.RawQuery == ""
		}
	case "oapi.dingtalk.com":
		switch u.EscapedPath() {
		case "/robot/sendBySession":
			return u.Query().Get("session") != ""
		case "/media/upload":
			return u.Query().Get("access_token") != ""
		}
	}
	return false
}
