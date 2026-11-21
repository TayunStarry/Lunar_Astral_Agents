package platform

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type silentPlatformLogger struct{}

func (silentPlatformLogger) Info(args ...any)             {}
func (silentPlatformLogger) Infow(msg string, kv ...any)  {}
func (silentPlatformLogger) Warn(args ...any)             {}
func (silentPlatformLogger) Warnw(msg string, kv ...any)  {}
func (silentPlatformLogger) Errorw(msg string, kv ...any) {}
func (silentPlatformLogger) Debugw(msg string, kv ...any) {}

// SendVoiceMessage 必须把本地绝对路径和群号通过 voice 帧发给适配器。
func TestLunarServerSendVoiceMessage(t *testing.T) {
	received := make(chan []byte, 1)
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		// 模拟新适配器回执：voice_result 必须带回同一 message_id。
		var frame LunarMessage
		if err := json.Unmarshal(data, &frame); err == nil {
			var voice LunarVoiceData
			if err := json.Unmarshal(frame.Data, &voice); err == nil {
				resultBytes, _ := json.Marshal(LunarVoiceResultData{
					Type:      "voice_result",
					MessageID: voice.MessageID,
					GroupID:   voice.GroupID,
					OK:        true,
				})
				resultFrame, _ := json.Marshal(LunarMessage{
					Type:    "voice_result",
					GroupID: voice.GroupID,
					Data:    resultBytes,
				})
				_ = conn.WriteMessage(websocket.TextMessage, resultFrame)
			}
		}
		received <- data
	}))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	Init(Config{}, silentPlatformLogger{})
	lunar := NewLunarServer(0)
	lunar.wsConn = conn

	// 模拟平台侧 WS 读循环：接收适配器回执并交给 LunarServer 处理。
	go func() {
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			lunar.handleAdapterFrame(data)
		}
	}()

	result, err := lunar.SendVoiceMessage("123456", `F:\Euton\YaraFlow\YaraFlow\data\tts_voice\reply.wav`)
	if err != nil {
		t.Fatalf("SendVoiceMessage: %v", err)
	}
	if result.Status != VoiceSendOK {
		t.Fatalf("status = %v, want VoiceSendOK", result.Status)
	}

	select {
	case raw := <-received:
		var frame LunarMessage
		if err := json.Unmarshal(raw, &frame); err != nil {
			t.Fatalf("unmarshal frame: %v", err)
		}
		if frame.Type != "voice" || frame.GroupID != "123456" {
			t.Fatalf("frame = type %q group %q", frame.Type, frame.GroupID)
		}
		var data LunarVoiceData
		if err := json.Unmarshal(frame.Data, &data); err != nil {
			t.Fatalf("unmarshal voice data: %v", err)
		}
		if data.FilePath != `F:\Euton\YaraFlow\YaraFlow\data\tts_voice\reply.wav` || data.GroupID != "123456" {
			t.Fatalf("voice data = %+v", data)
		}
		if data.MessageID == "" {
			t.Fatalf("voice data 缺少 message_id，无法接收回执")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("adapter did not receive voice frame")
	}
}
