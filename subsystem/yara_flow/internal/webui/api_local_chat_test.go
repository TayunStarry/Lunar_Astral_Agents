package webui

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type fakeLocalChatProvider struct {
	got           LocalChatRequest
	allowMCPTools bool
	localServerID string
	identity      LocalChatIdentity
}

func (f *fakeLocalChatProvider) LocalChat(_ context.Context, req LocalChatRequest) (LocalChatResult, error) {
	f.got = req
	return LocalChatResult{
		Reply:         "测试回复",
		SessionID:     "local:local_user",
		TurnID:        "turn_1",
		Status:        "completed",
		Source:        req.Source,
		CallerContext: req.CallerContext,
		ActionHint:    req.ActionHint,
		Attachments:   []LocalChatAttachment{{Kind: "emoji", URL: "/api/emoji/file?hash=abcd", Tag: "开心"}},
		ToolTrace:     []LocalChatToolTrace{{Name: "life_status", DurationMs: 12, Success: true, Result: "正常"}},
	}, nil
}

func (f *fakeLocalChatProvider) LocalChatHistory(_ context.Context, _ string, _ int) ([]LocalChatHistoryItem, error) {
	return []LocalChatHistoryItem{{Role: "user", Content: "旧消息"}}, nil
}

func (f *fakeLocalChatProvider) ClearLocalChatHistory(_ context.Context, _ string) error {
	return nil
}

func (f *fakeLocalChatProvider) LocalChatStatus(_ context.Context, _ string) (LocalChatStatus, error) {
	return LocalChatStatus{State: "idle"}, nil
}

func (f *fakeLocalChatProvider) CancelLocalChat(_ context.Context, _ string) error {
	return nil
}

func (f *fakeLocalChatProvider) UploadLocalChatMedia(_ context.Context, _ string, _ string, _ []byte) (LocalChatAttachment, error) {
	return LocalChatAttachment{
		Kind:        "image",
		URL:         "/api/local-chat/media/abcdef0123456789.png",
		Description: "测试图片",
		MediaID:     "abcdef0123456789.png",
	}, nil
}

func (f *fakeLocalChatProvider) ReadLocalChatMedia(_ context.Context, _ string) ([]byte, string, error) {
	return []byte("image-bytes"), "image/png", nil
}

func (f *fakeLocalChatProvider) LocalChatMCPState(_ context.Context) (LocalChatMCPState, error) {
	return LocalChatMCPState{
		AllowMCPTools: f.allowMCPTools,
		Servers: []LocalChatMCPServerInfo{{
			ID:           "search",
			Name:         "搜索服务",
			Enabled:      true,
			LocalEnabled: f.localServerID == "search",
			Status:       "connected",
			ToolCount:    2,
		}},
	}, nil
}

func (f *fakeLocalChatProvider) SetLocalChatMCPEnabled(_ context.Context, enabled bool) error {
	f.allowMCPTools = enabled
	return nil
}

func (f *fakeLocalChatProvider) SetLocalChatMCPServerEnabled(_ context.Context, serverID string, enabled bool) error {
	if enabled {
		f.localServerID = serverID
	} else if f.localServerID == serverID {
		f.localServerID = ""
	}
	return nil
}

func (f *fakeLocalChatProvider) LocalChatIdentity(_ context.Context) (LocalChatIdentity, error) {
	if f.identity.UserNickname == "" {
		f.identity = LocalChatIdentity{
			UserNickname:        "本地用户",
			UserAddress:         "本地用户",
			DefaultUserNickname: "本地用户",
			DefaultUserAddress:  "本地用户",
		}
	}
	return f.identity, nil
}

func (f *fakeLocalChatProvider) SetLocalChatIdentity(_ context.Context, req LocalChatIdentity) (LocalChatIdentity, error) {
	f.identity = req
	return req, nil
}

func (f *fakeLocalChatProvider) LocalChatOffice(_ context.Context) (LocalChatOffice, error) {
	return LocalChatOffice{Workspace: f.identity.UserAddress}, nil
}

func (f *fakeLocalChatProvider) SetLocalChatOffice(_ context.Context, req LocalChatOffice) (LocalChatOffice, error) {
	return req, nil
}

func TestHandleLocalChatRequestAndResponse(t *testing.T) {
	provider := &fakeLocalChatProvider{}
	server := &Server{localChatProvider: provider}
	body := `{"content":"你好","client_msg_id":"c1","source":"desktop_pet","caller_context":{"mood":"calm"},"action_hint":"nod","attachments":[{"kind":"image","media_id":"abcdef0123456789.png"}]}`
	req := httptest.NewRequest(http.MethodPost, "/api/local-chat", strings.NewReader(body))
	rec := httptest.NewRecorder()

	server.handleLocalChat(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Success     bool                  `json:"success"`
		Reply       string                `json:"reply"`
		SessionID   string                `json:"session_id"`
		TurnID      string                `json:"turn_id"`
		Status      string                `json:"status"`
		Source      string                `json:"source"`
		ActionHint  string                `json:"action_hint"`
		Attachments []LocalChatAttachment `json:"attachments"`
		ToolTrace   []LocalChatToolTrace  `json:"tool_trace"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.Success || resp.Reply != "测试回复" || resp.SessionID != "local:local_user" || resp.TurnID != "turn_1" || resp.Status != "completed" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if resp.Source != "desktop_pet" || resp.ActionHint != "nod" || len(resp.Attachments) != 1 {
		t.Fatalf("extension fields not echoed: %+v", resp)
	}
	if len(resp.ToolTrace) != 1 || resp.ToolTrace[0].Name != "life_status" {
		t.Fatalf("tool trace not echoed: %+v", resp.ToolTrace)
	}
	if provider.got.Content != "你好" || provider.got.ClientMsgID != "c1" || provider.got.Source != "desktop_pet" {
		t.Fatalf("provider got = %+v", provider.got)
	}
	if provider.got.CallerContext["mood"] != "calm" || provider.got.ActionHint != "nod" {
		t.Fatalf("caller context/action hint = %+v / %q", provider.got.CallerContext, provider.got.ActionHint)
	}
	if len(provider.got.Attachments) != 1 || provider.got.Attachments[0].MediaID != "abcdef0123456789.png" {
		t.Fatalf("attachments should be retained, got %+v", provider.got.Attachments)
	}
}

func TestHandleLocalChatHistoryAndStatus(t *testing.T) {
	server := &Server{localChatProvider: &fakeLocalChatProvider{}}

	req := httptest.NewRequest(http.MethodGet, "/api/local-chat/history", nil)
	rec := httptest.NewRecorder()
	server.handleLocalChatHistory(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("history status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "旧消息") {
		t.Fatalf("history body = %s", rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/local-chat/history", nil)
	rec = httptest.NewRecorder()
	server.handleLocalChatHistory(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear status = %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/local-chat/status", nil)
	rec = httptest.NewRecorder()
	server.handleLocalChatStatus(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "idle") {
		t.Fatalf("status response = %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/local-chat/cancel", nil)
	rec = httptest.NewRecorder()
	server.handleLocalChatCancel(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel status = %d", rec.Code)
	}
}

func TestHandleLocalChatUploadAndMedia(t *testing.T) {
	server := &Server{localChatProvider: &fakeLocalChatProvider{}}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "test.png")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	_, _ = part.Write([]byte("image-bytes"))
	_ = writer.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/local-chat/upload", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	server.handleLocalChatUpload(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "测试图片") {
		t.Fatalf("upload response = %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/local-chat/media/abcdef0123456789.png", nil)
	rec = httptest.NewRecorder()
	server.handleLocalChatMedia(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("media response = %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec.Body.String() != "image-bytes" {
		t.Fatalf("media body = %q", rec.Body.String())
	}
}

func TestLocalChatEventHubPublishAndReplay(t *testing.T) {
	ch, cancel := SubscribeLocalChatEvents()
	defer cancel()

	PublishLocalChatEvent(LocalChatEvent{Type: "waiting", State: "waiting", TurnID: "turn_hub", WaitReason: "等消息"})
	select {
	case event := <-ch:
		if event.Type != "waiting" || event.ID == 0 || event.CreatedAt == 0 {
			t.Fatalf("unexpected event: %+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("event not delivered")
	}

	PublishLocalChatEvent(LocalChatEvent{Type: "reply", TurnID: "turn_hub", Reply: "收到"})
	last, ok := LastLocalChatReply()
	if !ok || last.Reply != "收到" || last.TurnID != "turn_hub" {
		t.Fatalf("last reply = %+v, ok = %v", last, ok)
	}
	events := RecentLocalChatEvents()
	if len(events) == 0 || events[len(events)-1].Type != "reply" {
		t.Fatalf("recent events = %+v", events)
	}
}

func TestHandleLocalChatEventsSendsSnapshot(t *testing.T) {
	server := &Server{localChatProvider: &fakeLocalChatProvider{}}
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/api/local-chat/events", nil).WithContext(ctx)
	rec := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		server.handleLocalChatEvents(rec, req)
		close(done)
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done

	if !strings.Contains(rec.Body.String(), `"type":"status"`) || !strings.Contains(rec.Body.String(), `"state":"idle"`) {
		t.Fatalf("snapshot event missing: %s", rec.Body.String())
	}
}

func TestHandleLocalChatMCP(t *testing.T) {
	provider := &fakeLocalChatProvider{allowMCPTools: true}
	server := &Server{localChatProvider: provider}

	req := httptest.NewRequest(http.MethodGet, "/api/local-chat/mcp", nil)
	rec := httptest.NewRecorder()
	server.handleLocalChatMCP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "搜索服务") {
		t.Fatalf("get mcp = %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPut, "/api/local-chat/mcp", strings.NewReader(`{"allow_mcp_tools":false}`))
	rec = httptest.NewRecorder()
	server.handleLocalChatMCP(rec, req)
	if rec.Code != http.StatusOK || provider.allowMCPTools {
		t.Fatalf("toggle master = %d, allow = %v", rec.Code, provider.allowMCPTools)
	}

	req = httptest.NewRequest(http.MethodPut, "/api/local-chat/mcp/servers/search", strings.NewReader(`{"local_enabled":true}`))
	rec = httptest.NewRecorder()
	server.handleLocalChatMCPServer(rec, req)
	if rec.Code != http.StatusOK || provider.localServerID != "search" {
		t.Fatalf("toggle server = %d, id = %q", rec.Code, provider.localServerID)
	}
}

func TestHandleLocalChatAllowsAttachmentOnly(t *testing.T) {
	server := &Server{localChatProvider: &fakeLocalChatProvider{}}
	req := httptest.NewRequest(http.MethodPost, "/api/local-chat", strings.NewReader(`{"content":"","attachments":[{"kind":"image","media_id":"abcdef0123456789.png"}]}`))
	rec := httptest.NewRecorder()

	server.handleLocalChat(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestHandleLocalChatRejectsEmptyContent(t *testing.T) {
	server := &Server{localChatProvider: &fakeLocalChatProvider{}}
	req := httptest.NewRequest(http.MethodPost, "/api/local-chat", strings.NewReader(`{"content":"  "}`))
	rec := httptest.NewRecorder()

	server.handleLocalChat(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}
