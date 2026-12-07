package feishu

import (
	"context"
	"encoding/json"
	"net/http"
	"os/exec"
	"testing"
	"time"
)

func TestAssistantShortVoiceUsesExistingConverterAndOfficialASR(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("existing ffmpeg unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpeg, "-nostdin", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=0.1", "-c:a", "libopus", "-f", "ogg", "pipe:1")
	hideVoiceProcess(cmd)
	audio, err := cmd.Output()
	if err != nil {
		t.Fatal("existing ffmpeg could not create isolated voice fixture", err)
	}
	called := false
	p := &Platform{domain: "https://open.feishu.cn", fetchResourceToken: func(context.Context) (string, error) { return "synthetic", nil }, resourceDownloadHTTP: &http.Client{Transport: assistantRT(func(r *http.Request) (*http.Response, error) {
		called = true
		if r.URL.Path != "/open-apis/speech_to_text/v1/speech/file_recognize" || r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Error("wrong speech API")
		}
		var body struct {
			Speech map[string]string `json:"speech"`
			Config map[string]string `json:"config"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Config["format"] != "pcm" || body.Config["engine_type"] != "16k_auto" || len(body.Config["file_id"]) != 16 || body.Speech["speech"] == "" {
			t.Error("invalid ASR payload")
		}
		return assistantResponse(`{"code":0,"data":{"recognition_text":"synthetic transcript"}}`), nil
	})}}
	text, err := p.assistantTranscribe(ctx, audio)
	if err != nil || text != "synthetic transcript" || !called {
		t.Fatal(text, err, called)
	}
	cancelled, stop := context.WithCancel(context.Background())
	stop()
	if _, err := assistantVoicePCM(cancelled, audio); err == nil {
		t.Fatal("cancelled voice conversion succeeded")
	}
	if _, err := assistantVoicePCM(context.Background(), make([]byte, (8<<20)+1)); err == nil {
		t.Fatal("oversized voice accepted")
	}
}
