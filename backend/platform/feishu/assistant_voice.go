package feishu

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/platform/internal/groupchat"
)

const maxAssistantPCM = 16000 * 2 * 60

type pcmBuffer struct{ bytes.Buffer }

func (b *pcmBuffer) Write(data []byte) (int, error) {
	if len(data) > maxAssistantPCM-b.Len() {
		return 0, fmt.Errorf("voice exceeds 60 seconds")
	}
	return b.Buffer.Write(data)
}

// Feishu ASR accepts 16 kHz PCM. Reuse an already-installed ffmpeg only. OGG
// demuxing and pipe-only protocols prevent audio from opening files or URLs;
// both input/output and process lifetime are bounded. No shell or credential
// environment is passed to the decoder.
func assistantVoicePCM(ctx context.Context, audio []byte) ([]byte, error) {
	if len(audio) == 0 || len(audio) > 8<<20 {
		return nil, fmt.Errorf("invalid voice size")
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, fmt.Errorf("existing ffmpeg unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpeg, "-nostdin", "-hide_banner", "-loglevel", "error", "-max_alloc", "67108864", "-threads", "1", "-protocol_whitelist", "pipe", "-f", "ogg", "-i", "pipe:0", "-t", "61", "-vn", "-ac", "1", "-ar", "16000", "-f", "s16le", "pipe:1")
	cmd.WaitDelay = time.Second
	hideVoiceProcess(cmd)
	for _, key := range []string{"SystemRoot", "WINDIR", "TEMP", "TMP"} {
		if value := os.Getenv(key); value != "" {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	// A non-nil empty environment is intentional even on non-Windows hosts.
	if cmd.Env == nil {
		cmd.Env = []string{}
	}
	cmd.Stdin = bytes.NewReader(audio)
	var output pcmBuffer
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil || output.Len() == 0 {
		return nil, fmt.Errorf("voice conversion failed or exceeded 60 seconds")
	}
	return output.Bytes(), nil
}

func (p *Platform) assistantTranscribe(ctx context.Context, audio []byte) (string, error) {
	pcm, err := assistantVoicePCM(ctx, audio)
	if err != nil {
		return "", err
	}
	var id [8]byte
	if _, err = rand.Read(id[:]); err != nil {
		return "", err
	}
	body, _ := json.Marshal(map[string]any{"speech": map[string]string{"speech": base64.StdEncoding.EncodeToString(pcm)}, "config": map[string]string{"file_id": hex.EncodeToString(id[:]), "format": "pcm", "engine_type": "16k_auto"}})
	token, err := p.fetchResourceTokenOrDefault(ctx)
	if err != nil {
		return "", fmt.Errorf("voice authentication failed")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(p.domain, "/")+"/open-apis/speech_to_text/v1/speech/file_recognize", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.resourceDownloadHTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("voice recognition unavailable")
	}
	data, err := groupchat.ReadBody(resp, 64<<10)
	if err != nil {
		return "", err
	}
	var result struct {
		Code int `json:"code"`
		Data struct {
			Text string `json:"recognition_text"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &result) != nil || result.Code != 0 || strings.TrimSpace(result.Data.Text) == "" || len(result.Data.Text) > 32<<10 {
		return "", fmt.Errorf("voice recognition failed; check application speech permission")
	}
	return strings.TrimSpace(result.Data.Text), nil
}
