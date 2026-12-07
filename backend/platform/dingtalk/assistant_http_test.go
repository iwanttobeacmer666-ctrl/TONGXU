package dingtalk

import (
	"net/http"
	"testing"
)

func TestAssistantHTTPTransportRoutesOnlyOfficialPosts(t *testing.T) {
	for _, tc := range []struct {
		name, method, url, hostOverride string
		official                        bool
	}{
		{"token", "POST", "https://api.dingtalk.com/v1.0/oauth2/accessToken", "", true},
		{"group reply", "POST", "https://api.dingtalk.com/v1.0/robot/groupMessages/send", "", true},
		{"session reply", "POST", "https://oapi.dingtalk.com/robot/sendBySession?session=fixture", "", true},
		{"upload", "POST", "https://oapi.dingtalk.com/media/upload?access_token=fixture&type=file", "", true},
		{"get download link", "POST", "https://api.dingtalk.com/v1.0/robot/messageFiles/download", "", true},
		{"download", "GET", "https://media.dingtalk.com/file", "", false},
		{"download on API host", "GET", "https://api.dingtalk.com/v1.0/robot/messageFiles/download", "", false},
		{"foreign host", "POST", "https://api.dingtalk.com.example.org/v1.0/oauth2/accessToken", "", false},
		{"host override", "POST", "https://api.dingtalk.com/v1.0/oauth2/accessToken", "example.org", false},
		{"wrong port", "POST", "https://api.dingtalk.com:8443/v1.0/oauth2/accessToken", "", false},
		{"plaintext", "POST", "http://api.dingtalk.com/v1.0/oauth2/accessToken", "", false},
		{"session without token", "POST", "https://oapi.dingtalk.com/robot/sendBySession", "", false},
		{"encoded path", "POST", "https://api.dingtalk.com/v1.0/oauth2/%61ccessToken", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newAssistantHTTPClient()
			calledOfficial := false
			client.Transport = assistantHTTPTransport{
				official: assistantRT(func(*http.Request) (*http.Response, error) {
					calledOfficial = true
					return assistantResponse("official"), nil
				}),
				media: assistantRT(func(*http.Request) (*http.Response, error) {
					return assistantResponse("media"), nil
				}),
			}
			req, err := http.NewRequest(tc.method, tc.url, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.hostOverride != "" {
				req.Host = tc.hostOverride
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if calledOfficial != tc.official {
				t.Errorf("used official transport = %v, want %v", calledOfficial, tc.official)
			}
		})
	}
}

func TestAssistantHTTPClientDoesNotFollowRedirect(t *testing.T) {
	client := newAssistantHTTPClient()
	calls := 0
	client.Transport = assistantHTTPTransport{
		official: assistantRT(func(*http.Request) (*http.Response, error) {
			calls++
			resp := assistantResponse("")
			resp.StatusCode = http.StatusTemporaryRedirect
			resp.Header.Set("Location", "https://api.dingtalk.com/v1.0/robot/groupMessages/send")
			return resp, nil
		}),
	}
	resp, err := client.Post("https://api.dingtalk.com/v1.0/oauth2/accessToken", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if calls != 1 || resp.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("expected the original redirect response, got %d calls and HTTP %d", calls, resp.StatusCode)
	}
}
