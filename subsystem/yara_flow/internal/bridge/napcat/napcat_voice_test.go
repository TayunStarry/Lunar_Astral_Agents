package napcat

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"YaraFlow/internal/bridge/config"
)

// NapCat 的语音发送就是普通 record 段；文件用本地路径，转码由 NapCat 完成。
func TestSendGroupVoiceMessage(t *testing.T) {
	var payload struct {
		GroupID int64 `json:"group_id"`
		Message []struct {
			Type string `json:"type"`
			Data struct {
				File string `json:"file"`
			} `json:"data"`
		} `json:"message"`
	}
	var response string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/send_group_msg" {
			t.Errorf("path = %s, want /send_group_msg", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(response))
	}))
	defer server.Close()

	oldServer := config.AppConfig.QQAdapter.NapcatWsServer
	config.AppConfig.QQAdapter.NapcatWsServer = "ws://" + strings.TrimPrefix(server.URL, "http://")
	defer func() { config.AppConfig.QQAdapter.NapcatWsServer = oldServer }()

	audioPath := filepath.Join(t.TempDir(), "reply.wav")
	response = `{"status":"ok","retcode":0}`
	if err := SendGroupVoiceMessage(123456, audioPath); err != nil {
		t.Fatalf("SendGroupVoiceMessage: %v", err)
	}

	if payload.GroupID != 123456 {
		t.Fatalf("group_id = %d", payload.GroupID)
	}
	if len(payload.Message) != 1 || payload.Message[0].Type != "record" {
		t.Fatalf("message = %+v", payload.Message)
	}
	want := "file:///" + filepath.ToSlash(audioPath)
	if payload.Message[0].Data.File != want {
		t.Fatalf("record file = %q, want %q", payload.Message[0].Data.File, want)
	}

	response = `{"status":"failed","retcode":1200,"wording":"转码失败"}`
	err := SendGroupVoiceMessage(123456, audioPath)
	if err == nil || !strings.Contains(err.Error(), "转码失败") {
		t.Fatalf("expected napcat error, got %v", err)
	}
}
