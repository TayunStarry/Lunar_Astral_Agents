package platform

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Config 平台配置
type Config struct {
	BufferSize int
	BotQQ      string
	Platform   string // 平台标识，如 "qq"，默认 "qq"
}

// Logger 平台所需日志接口
type Logger interface {
	Info(args ...any)
	Infow(msg string, keysAndValues ...any)
	Warn(args ...any)
	Warnw(msg string, keysAndValues ...any)
	Errorw(msg string, keysAndValues ...any)
	Debugw(msg string, keysAndValues ...any)
}

var (
	cfg Config
	log Logger

	// memberListCache 群成员列表缓存: groupID -> displayName -> userID
	memberListCache   = make(map[string]map[string]string)
	memberListCacheMu sync.RWMutex
	// memberListVersion 每个群的成员缓存版本号，用于"请求刷新后等待更新"的同步等待。
	memberListVersion = make(map[string]uint64)
	// memberListSignal 每个群成员列表更新的通知信号（非阻塞写入，等待方轮询版本即可）。
	memberListSignal = make(map[string]chan struct{})
	// groupNameCache 群名缓存: groupID -> 真实群名（由适配器经 /write/group-info 回传）。
	groupNameCache   = make(map[string]string)
	groupNameCacheMu sync.RWMutex
	// groupNameVersion 每个群群名缓存版本号，用于"请求刷新后等待更新"的同步等待。
	groupNameVersion = make(map[string]uint64)
	// groupNameSignal 每个群群名更新的通知信号。
	groupNameSignal = make(map[string]chan struct{})
)

// Init 初始化平台模块
func Init(c Config, l Logger) {
	cfg = c
	log = l
}

type LunarServer struct {
	wsConn     *websocket.Conn
	wsMutex    sync.Mutex
	writeMutex sync.Mutex
	// voiceWait 等待适配器回传 voice_result，key=语音帧 message_id。
	voiceMu   sync.Mutex
	voiceWait map[string]chan voiceReceipt
	stopOnce  sync.Once
	// eventMu 保护 eventChan 的发送与关闭，避免 Stop 关闭通道时仍有事件写入而 panic。
	eventMu sync.RWMutex

	httpServer *http.Server
	upgrader   websocket.Upgrader
	isRunning  bool
	port       int
	eventChan  chan Event
	closeChan  chan struct{}

	// preSendImageHook 发图统一识图钩子（由上层注册）。
	// 所有发出的图片（插件、内置工具、回复等任何路径）在真正发送到平台前，
	// 都会先经过此钩子，保证"发出的图片先统一识图再发出"。
	preSendImageHook func(imagesBase64 []string, groupID string, userID string, subType int)

	// fileURLWait 等待适配器回传的群文件直链，key=file_id
	fileURLMu   sync.Mutex
	fileURLWait map[string]chan groupFileURLResult
}

// groupFileURLResult 适配器回传的换链结果：成功带 url，失败带 error（如 NapCat 的具体报错）。
type groupFileURLResult struct {
	url string
	err string
}

var DefaultLunarServer *LunarServer

// LunarServer 同时实现 VoiceSender：QQ 语音条由适配器交给 NapCat 转码发送。
var _ VoiceSender = (*LunarServer)(nil)

func NewLunarServer(port int) *LunarServer {
	if port <= 0 {
		port = 36789
	}
	bufSize := cfg.BufferSize
	if bufSize <= 0 {
		bufSize = 256
	}
	return &LunarServer{
		port: port,
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool {
				return true
			},
		},
		eventChan:   make(chan Event, bufSize),
		closeChan:   make(chan struct{}),
		fileURLWait: make(map[string]chan groupFileURLResult),
		voiceWait:   make(map[string]chan voiceReceipt),
	}
}

// voiceReceipt 适配器回传的语音结果。
type voiceReceipt struct {
	ok      bool
	wording string
}

// SetImagePreSendHook 注册发图统一识图钩子。
// 钩子会在图片真正发送到平台之前被调用（保证"所有发出的图片先识图再发出"）。
func (s *LunarServer) SetImagePreSendHook(fn func(imagesBase64 []string, groupID string, userID string, subType int)) {
	s.wsMutex.Lock()
	defer s.wsMutex.Unlock()
	s.preSendImageHook = fn
}

// imagePreSendHook 获取当前注册的发图识图钩子（在锁内读取，锁外调用）
func (s *LunarServer) imagePreSendHook() func(imagesBase64 []string, groupID string, userID string, subType int) {
	s.wsMutex.Lock()
	defer s.wsMutex.Unlock()
	return s.preSendImageHook
}

func (s *LunarServer) Start() error {
	s.wsMutex.Lock()
	if s.isRunning {
		s.wsMutex.Unlock()
		return fmt.Errorf("Lunar server is already running")
	}
	s.isRunning = true
	s.wsMutex.Unlock()

	mux := http.NewServeMux()
	mux.HandleFunc("/write/message", s.handleWriteMessage)
	mux.HandleFunc("/write/member-list", s.handleWriteMemberList)
	mux.HandleFunc("/write/group-info", s.handleWriteGroupInfo)
	mux.HandleFunc("/write/group-file-url", s.handleWriteGroupFileURL)
	mux.HandleFunc("/ws", s.handleWebSocket)

	listener, err := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", s.port))
	if err != nil {
		s.wsMutex.Lock()
		s.isRunning = false
		s.wsMutex.Unlock()
		return fmt.Errorf("端口 %d 已被占用，可能有另一个实例正在运行: %w", s.port, err)
	}

	s.httpServer = &http.Server{
		Handler: mux,
	}

	go func() {
		log.Info(fmt.Sprintf("Lunar server starting on :%d", s.port))
		if err := s.httpServer.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Errorw("HTTP server error", "error", err)
		}
	}()

	return nil
}

// Reset 重置服务器状态，用于端口冲突后重试
func (s *LunarServer) Reset() {
	s.wsMutex.Lock()
	defer s.wsMutex.Unlock()
	s.isRunning = false
	s.httpServer = nil
}

// eventEnqueueTimeout 单条事件入队的最长等待时间；超时则让适配器重试，而不是静默丢弃。
const eventEnqueueTimeout = 2 * time.Second

// sendConnWait 适配器连接断开时，发送最多等这么久等它重连，避免重启窗口里直接丢回复。
// 2026-11-12 实测：NapCat 重启窗口约 24 秒（22:12:30 断、22:12:54 回连），
// 原来的 15 秒会在这个窗口里把回复丢掉，所以放到 30 秒。
const sendConnWait = 30 * time.Second

func (s *LunarServer) handleWriteMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		log.Errorw("Failed to read request body", "error", err)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	defer r.Body.Close()

	var req BatchMessageRequest
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		log.Errorw("Failed to decode request", "error", err)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	dropped := false
	for _, msg := range req.Messages {
		segments := ExtractSegments(msg.Content)
		log.Debugw("Extracted segments", "msg_id", msg.MessageID, "segment_count", len(segments), "segments", fmt.Sprintf("%v", segments))

		processedMsg, err := ProcessMessageSegments(segments)
		if err != nil {
			log.Errorw("Failed to process message segments", "error", err)
			continue
		}

		processedMsg.ID = GenerateMessageID()
		processedMsg.PlatformMessageID = fmt.Sprintf("%d", msg.MessageID)
		processedMsg.SenderID = fmt.Sprintf("%d", msg.SenderID)
		processedMsg.SenderName = msg.SenderName
		processedMsg.Platform = msg.Platform
		processedMsg.GroupID = msg.GroupID
		processedMsg.GroupName = msg.GroupName
		// 私聊：适配器明确标记 message_type=private 时不带群号，走 private_<sender> 会话。
		if strings.EqualFold(strings.TrimSpace(msg.MessageType), "private") {
			processedMsg.GroupID = ""
			processedMsg.GroupName = ""
		}
		// 文件消息元数据：file_id 用于稍后向适配器换新鲜直链。
		if msg.FileID != "" || msg.FileURL != "" {
			processedMsg.HasFileShare = true
			processedMsg.FileShareID = msg.FileID
			processedMsg.FileShareURL = msg.FileURL
			processedMsg.FileShareName = msg.FileName
		}

		// Lunar适配器将 sender_name : 作为content前缀发送，这里需要去掉
		// 否则显示时会出现 "月白清风: 月白清风 : 你好" 这种重复名字
		senderPrefix := msg.SenderName + " : "
		processedMsg.Content, _ = strings.CutPrefix(processedMsg.Content, senderPrefix)
		// [回复: ...] 格式的改写延迟到 chat_bot.preProcessMessage 中进行
		// 因为那里有会话上下文，可以查到 ReplySenderID 对应的真实发送者名字
		if msg.Timestamp > 0 {
			processedMsg.Timestamp = msg.Timestamp
		} else {
			processedMsg.Timestamp = time.Now().UnixMilli()
		}
		processedMsg.RawContent = ExtractRawContent(msg.Content)

		log.Infow("Processed message",
			"user_id", processedMsg.SenderID,
			"user_name", processedMsg.SenderName,
			"group_id", processedMsg.GroupID,
			"group_name", processedMsg.GroupName,
			"content", processedMsg.Content,
			"is_at_me", processedMsg.IsAtMe,
			"is_at_all", processedMsg.IsAtAll,
			"has_image", processedMsg.HasImage,
			"has_sticker", processedMsg.HasSticker,
			"has_emoji", processedMsg.HasEmoji,
			"has_voice", processedMsg.HasVoice,
			"image_count", len(processedMsg.Images),
			"at_users", processedMsg.AtUsers,
			"reply_to", processedMsg.ReplySenderID,
		)

		// 将发送者信息缓存到群成员列表，实现昵称→ID 登记
		// 这样只要用户在群里发过言，就能通过昵称查找到其 QQ 号
		if processedMsg.SenderID != "" && processedMsg.SenderName != "" && processedMsg.GroupID != "" {
			cacheSenderInfo(processedMsg.GroupID, processedMsg.SenderName, processedMsg.SenderID)
		}

		if processedMsg.Content == "" && !processedMsg.HasImage && !processedMsg.HasVoice {
			log.Info("Message is empty, skipping")
			continue
		}

		event := Event{
			Type:    "message.received",
			Message: *processedMsg,
			Data:    []byte(processedMsg.Content),
		}

		sent := false
		s.eventMu.RLock()
		select {
		case s.eventChan <- event:
			sent = true
			log.Infow("消息已发送到事件通道", "id", processedMsg.ID)
		case <-s.closeChan:
			dropped = true
		case <-time.After(eventEnqueueTimeout):
			dropped = true
		}
		s.eventMu.RUnlock()
		if !sent {
			log.Errorw("事件通道已满，消息未能入队", "id", processedMsg.ID, "group_id", processedMsg.GroupID)
		}
	}

	if dropped {
		// 返回非 2xx 让适配器重试，避免"丢弃消息却回 200"。
		http.Error(w, "event channel is full", http.StatusServiceUnavailable)
		return
	}

	w.WriteHeader(http.StatusOK)
	w.Write([]byte("OK"))
}

func (s *LunarServer) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Errorw("WebSocket upgrade failed", "error", err)
		return
	}

	// 新连接直接顶替旧连接：旧连接可能是半开状态（读不到错误也收不到消息），
	// 若继续保留会让适配器重连被永久拒绝。
	s.wsMutex.Lock()
	old := s.wsConn
	s.wsConn = conn
	s.wsMutex.Unlock()
	if old != nil {
		log.Warn("检测到新的适配器连接，关闭旧连接")
		// 先发正常关闭帧再断开：被顶替的一侧能读到 close 1000，而不是 1006 硬断。
		_ = old.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, "replaced by new connection"),
			time.Now().Add(2*time.Second))
		_ = old.Close()
	}

	log.Info("Bridge adapter connected via WebSocket")

	// 控制帧不会让 ReadMessage 返回，读超时必须在 ping/pong handler 内刷新。
	conn.SetPingHandler(func(appData string) error {
		_ = conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(10*time.Second))
		return conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	})
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	})

	stopPing := make(chan struct{})
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopPing:
				return
			case <-s.closeChan:
				return
			case <-ticker.C:
				// 应用层 ping：让对端持续有入站帧，从而刷新它的读超时。
				if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second)); err != nil {
					_ = conn.Close()
					return
				}
			}
		}
	}()

	for {
		// 90 秒内没有任何入站帧（含 pong）就认为连接已死。
		_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		_, data, err := conn.ReadMessage()
		if err != nil {
			break
		}
		s.handleAdapterFrame(data)
	}

	close(stopPing)
	_ = conn.Close()
	s.wsMutex.Lock()
	if s.wsConn == conn {
		s.wsConn = nil
	}
	s.wsMutex.Unlock()
	log.Info("Bridge adapter disconnected")
}

// handleAdapterFrame 处理适配器主动回传的帧（目前只有 voice_result）。
func (s *LunarServer) handleAdapterFrame(data []byte) {
	var frame LunarMessage
	if err := json.Unmarshal(data, &frame); err != nil {
		log.Warnw("无法解析适配器回传帧", "error", err)
		return
	}
	if frame.Type != "voice_result" {
		log.Debugw("忽略适配器回传帧", "type", frame.Type)
		return
	}
	var result LunarVoiceResultData
	if err := json.Unmarshal(frame.Data, &result); err != nil {
		log.Warnw("无法解析语音回执", "error", err)
		return
	}
	s.resolveVoiceWait(result.MessageID, voiceReceipt{ok: result.OK, wording: result.Wording})
}

// currentConn 返回当前适配器连接快照（锁外使用）。
func (s *LunarServer) currentConn() *websocket.Conn {
	s.wsMutex.Lock()
	defer s.wsMutex.Unlock()
	return s.wsConn
}

// writeLunarFrame 带写超时地写一帧；没有连接时最多等 sendConnWait，等适配器重连后再发。
func (s *LunarServer) writeLunarFrame(payload []byte) error {
	deadline := time.Now().Add(sendConnWait)
	for {
		conn := s.currentConn()
		if conn == nil {
			if time.Now().After(deadline) {
				return fmt.Errorf("no WebSocket connection")
			}
			time.Sleep(200 * time.Millisecond)
			continue
		}
		s.writeMutex.Lock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		err := conn.WriteMessage(websocket.TextMessage, payload)
		s.writeMutex.Unlock()
		if err == nil {
			return nil
		}
		// 连接刚好断了：丢掉这条连接，继续等适配器重连后的新连接。
		s.dropConn(conn)
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// dropConn 只在当前连接仍是它时清空，避免误删刚建立的新连接。
func (s *LunarServer) dropConn(conn *websocket.Conn) {
	s.wsMutex.Lock()
	if s.wsConn == conn {
		s.wsConn = nil
	}
	s.wsMutex.Unlock()
	_ = conn.Close()
}

func (s *LunarServer) registerVoiceWait(messageID string) chan voiceReceipt {
	ch := make(chan voiceReceipt, 1)
	s.voiceMu.Lock()
	s.voiceWait[messageID] = ch
	s.voiceMu.Unlock()
	return ch
}

func (s *LunarServer) removeVoiceWait(messageID string) {
	s.voiceMu.Lock()
	delete(s.voiceWait, messageID)
	s.voiceMu.Unlock()
}

func (s *LunarServer) resolveVoiceWait(messageID string, r voiceReceipt) {
	if messageID == "" {
		return
	}
	s.voiceMu.Lock()
	ch, ok := s.voiceWait[messageID]
	delete(s.voiceWait, messageID)
	s.voiceMu.Unlock()
	if ok {
		select {
		case ch <- r:
		default:
		}
	}
}

func (s *LunarServer) SendMessage(msg Message) error {
	// 私聊带图：图片/图文都按 user_id 投递，不走群聊分支。
	if strings.TrimSpace(msg.GroupID) == "" && strings.TrimSpace(msg.ToUserID) != "" && msg.HasImage && len(msg.Images) > 0 {
		userID := strings.TrimSpace(msg.ToUserID)
		imagesBase64 := extractImagesBase64(msg.Images)
		if !msg.SkipVision {
			if hook := s.imagePreSendHook(); hook != nil {
				hook(imagesBase64, "", userID, 0)
			}
		}
		if strings.TrimSpace(msg.Content) == "" {
			return s.writeImageFrame(imagesBase64, "", userID, 0)
		}
		return s.writeHybridFrame(msg.Content, imagesBase64, "", userID)
	}

	// 纯图片消息（无文本内容）：直接走图片处理（统一识图闸口）并发送，不产生文本帧
	if msg.HasImage && len(msg.Images) > 0 && msg.Content == "" {
		return s.sendMessageImages(msg)
	}

	// 图文混合消息：先统一识图，再合并为一条消息发送（文字与图片在同一个聊天框）
	if msg.HasImage && len(msg.Images) > 0 {
		return s.sendMessageHybrid(msg)
	}

	lunarMsg := LunarMessage{
		Type:    "response",
		GroupID: msg.GroupID,
	}

	data := LunarContextData{
		Content: msg.Content,
		GroupID: msg.GroupID,
	}
	// 私聊下行：GroupID 为空，改按 user_id 投递；群聊权限段（真@/@全体）在私聊没有意义。
	if strings.TrimSpace(msg.GroupID) == "" {
		userID := strings.TrimSpace(msg.ToUserID)
		if userID == "" {
			return fmt.Errorf("私聊消息缺少收件人 user_id")
		}
		lunarMsg.UserID = userID
		lunarMsg.MessageType = "private"
		data.UserID = userID
		data.MessageType = "private"
	} else {
		// 下行真@：若消息携带 AtUsers（被@目标列表），透传全部给适配器渲染多个真@。
		if len(msg.AtUsers) > 0 {
			data.AtUsers = msg.AtUsers
		}
		// 下行真@全体：若消息标记了 IsAtAll，透传给适配器渲染"@全体成员"段。
		data.AtAll = msg.IsAtAll
	}
	// 下行引用回复：若消息指定了引用目标，透传给适配器渲染"引用"段。
	data.QuoteMessageID = msg.QuoteTargetID

	dataBytes, err := json.Marshal(data)
	if err != nil {
		return err
	}
	lunarMsg.Data = dataBytes

	msgBytes, err := json.Marshal(lunarMsg)
	if err != nil {
		return err
	}

	if err := s.writeLunarFrame(msgBytes); err != nil {
		return err
	}

	log.Info("Message sent to adapter")

	return nil
}

// SendVoiceMessage 发送语音条（实现 VoiceSender）。
// NapCat 发送音频时会自行用内置 silk/ffmpeg 转码，因此这里只传本地 wav 路径。
// 发送后等待适配器回执（15s）。回执超时视为"未知"，按已发送处理，避免把正常语音拆成文字；
// 只有适配器明确回 ok=false 才返回 VoiceSendFailed 让上层降级。
func (s *LunarServer) SendVoiceMessage(groupID string, audioPath string) (VoiceSendResult, error) {
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return VoiceSendResult{Status: VoiceSendFailed}, fmt.Errorf("voice group_id is empty")
	}
	return s.sendVoiceFrame(groupID, "", audioPath)
}

// SendPrivateVoiceMessage 私聊发语音条（实现 PrivateMediaSender）。
func (s *LunarServer) SendPrivateVoiceMessage(userID string, audioPath string) (VoiceSendResult, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return VoiceSendResult{Status: VoiceSendFailed}, fmt.Errorf("voice user_id is empty")
	}
	return s.sendVoiceFrame("", userID, audioPath)
}

func (s *LunarServer) sendVoiceFrame(groupID, userID, audioPath string) (VoiceSendResult, error) {
	audioPath = strings.TrimSpace(audioPath)
	if audioPath == "" {
		return VoiceSendResult{Status: VoiceSendFailed}, fmt.Errorf("voice path is empty")
	}

	messageID := "v" + GenerateMessageID()
	wait := s.registerVoiceWait(messageID)
	defer s.removeVoiceWait(messageID)

	voiceData := LunarVoiceData{
		Type:      "voice",
		FilePath:  audioPath,
		GroupID:   groupID,
		MessageID: messageID,
	}
	frameData := LunarMessage{
		Type:    "voice",
		GroupID: groupID,
	}
	if userID != "" {
		voiceData.UserID = userID
		voiceData.MessageType = "private"
		frameData.UserID = userID
		frameData.MessageType = "private"
	}

	data, err := json.Marshal(voiceData)
	if err != nil {
		return VoiceSendResult{Status: VoiceSendFailed}, err
	}

	frameData.Data = data
	frame, err := json.Marshal(frameData)
	if err != nil {
		return VoiceSendResult{Status: VoiceSendFailed}, err
	}

	if err := s.writeLunarFrame(frame); err != nil {
		return VoiceSendResult{Status: VoiceSendFailed}, err
	}

	target := groupID
	if userID != "" {
		target = "user:" + userID
	}
	select {
	case receipt := <-wait:
		if receipt.ok {
			log.Infow("Voice message confirmed by adapter", "target", target, "path", audioPath)
			return VoiceSendResult{Status: VoiceSendOK}, nil
		}
		// 干净原文：不发"语音发送失败"这类提示，只把失败原因交给上层记录并降级文字。
		log.Warnw("Voice message rejected by adapter", "target", target, "wording", receipt.wording)
		return VoiceSendResult{Status: VoiceSendFailed, Wording: receipt.wording}, nil
	case <-time.After(15 * time.Second):
		log.Warnw("Voice receipt timeout, treat as sent", "target", target, "message_id", messageID)
		return VoiceSendResult{Status: VoiceSendUnknown}, nil
	case <-s.closeChan:
		return VoiceSendResult{Status: VoiceSendUnknown}, fmt.Errorf("lunar server stopped")
	}
}

// sendMessageHybrid 发送图文混合消息：先统一识图（记录聊天历史），
// 再把文字与图片合并为一个 "hybrid" 帧发给适配器，保证同一聊天框显示。
func (s *LunarServer) sendMessageHybrid(msg Message) error {
	imagesBase64 := extractImagesBase64(msg.Images)

	// 统一识图闸口：图片真正发送前先经 VLM 识图并记录到聊天历史（钩子在锁外调用）。
	// SkipVision 为真的图片（如插件卡片）内容已知，跳过识图；其文字记录由发送方另行落库。
	if !msg.SkipVision {
		if hook := s.imagePreSendHook(); hook != nil {
			hook(imagesBase64, msg.GroupID, "", 0)
		}
	}
	return s.writeHybridFrame(msg.Content, imagesBase64, msg.GroupID, "")
}

// writeHybridFrame 统一拼图文帧：groupID 非空发群，userID 非空走私聊。
func (s *LunarServer) writeHybridFrame(content string, imagesBase64 []string, groupID, userID string) error {
	lunarMsg := LunarMessage{
		Type:    "hybrid",
		GroupID: groupID,
	}

	data := LunarHybridData{
		Type:    "hybrid",
		Content: content,
		Images:  imagesBase64,
		GroupID: groupID,
	}
	if userID != "" {
		lunarMsg.UserID = userID
		lunarMsg.MessageType = "private"
		data.UserID = userID
		data.MessageType = "private"
	}

	dataBytes, err := json.Marshal(data)
	if err != nil {
		return err
	}
	lunarMsg.Data = dataBytes

	msgBytes, err := json.Marshal(lunarMsg)
	if err != nil {
		return err
	}

	if err := s.writeLunarFrame(msgBytes); err != nil {
		return err
	}

	log.Infow("Hybrid message sent to adapter", "image_count", len(imagesBase64))
	return nil
}

// extractImagesBase64 提取消息中的图片并剥离 data URL 前缀（如 "data:image/png;base64,"）
func extractImagesBase64(images []ImageInfo) []string {
	imagesBase64 := make([]string, 0, len(images))
	for _, img := range images {
		imageData := img.URL
		if idx := strings.Index(imageData, ";base64,"); idx != -1 {
			imageData = imageData[idx+8:]
		}
		imagesBase64 = append(imagesBase64, imageData)
	}
	return imagesBase64
}

// sendMessageImages 提取消息中的图片并统一走 SendImageMessage（含识图闸口）发送
func (s *LunarServer) sendMessageImages(msg Message) error {
	imagesBase64 := extractImagesBase64(msg.Images)
	if msg.SkipVision {
		return s.sendImageFrame(imagesBase64, msg.GroupID, 0)
	}
	return s.SendImageMessage(imagesBase64, msg.GroupID, 0)
}

func (s *LunarServer) SendImageMessage(imagesBase64 []string, groupID string, subType int) error {
	if strings.TrimSpace(groupID) == "" {
		return fmt.Errorf("图片消息缺少 group_id")
	}
	// 统一识图闸口：所有发出的图片在真正发送前先经过 VLM 识图。
	// 钩子在锁外调用，避免识图耗时阻塞同连接的其他消息发送。
	if hook := s.imagePreSendHook(); hook != nil {
		hook(imagesBase64, groupID, "", subType)
	}
	return s.sendImageFrame(imagesBase64, groupID, subType)
}

// sendImageFrame 只发图片帧给适配器，不经过识图闸口（供 SkipVision 的已知图片使用）。
func (s *LunarServer) sendImageFrame(imagesBase64 []string, groupID string, subType int) error {
	if strings.TrimSpace(groupID) == "" {
		return fmt.Errorf("图片消息缺少 group_id")
	}
	return s.writeImageFrame(imagesBase64, groupID, "", subType)
}

// SendPrivateImageMessage 私聊发图片（实现 PrivateMediaSender）。
// 识图闸口与群聊一致，只是目标换成 user_id。
func (s *LunarServer) SendPrivateImageMessage(userID string, imagesBase64 []string, subType int) error {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return fmt.Errorf("私聊图片缺少 user_id")
	}
	if hook := s.imagePreSendHook(); hook != nil {
		hook(imagesBase64, "", userID, subType)
	}
	return s.writeImageFrame(imagesBase64, "", userID, subType)
}

// writeImageFrame 统一拼图片帧：groupID 非空发群，userID 非空走私聊。
func (s *LunarServer) writeImageFrame(imagesBase64 []string, groupID, userID string, subType int) error {
	lunarMsg := LunarMessage{
		Type:    "image",
		GroupID: groupID,
	}
	imageData := LunarImageData{
		Type:    "image",
		Images:  imagesBase64,
		GroupID: groupID,
		SubType: subType,
	}
	if userID != "" {
		lunarMsg.UserID = userID
		lunarMsg.MessageType = "private"
		imageData.UserID = userID
		imageData.MessageType = "private"
	}

	dataBytes, err := json.Marshal(imageData)
	if err != nil {
		return err
	}
	lunarMsg.Data = dataBytes

	msgBytes, err := json.Marshal(lunarMsg)
	if err != nil {
		return err
	}

	if err := s.writeLunarFrame(msgBytes); err != nil {
		return err
	}

	log.Infow("Image sent to adapter", "image_count", len(imagesBase64), "sub_type", subType)
	return nil
}

func (s *LunarServer) Events() <-chan Event {
	return s.eventChan
}

func (s *LunarServer) Name() string {
	if cfg.Platform != "" {
		return cfg.Platform
	}
	return "qq"
}

func (s *LunarServer) IsRunning() bool {
	s.wsMutex.Lock()
	defer s.wsMutex.Unlock()
	return s.isRunning
}

func (s *LunarServer) SendEmojiMessage(emojiID string, groupID string) error {
	return s.SendImageMessage([]string{emojiID}, groupID, 1)
}

// SendTypingStatus 发送"正在输入"状态，模拟真人打字体验
// 当前平台暂不支持该状态指示，返回 nil 不阻塞流程
func (s *LunarServer) SendTypingStatus(groupID string, userID string) error {
	// TODO: 待平台支持 typing indicator API 后实现
	return nil
}

// SendFileMessage 发送文件消息到平台（通过 WebSocket 发送给桥接适配器）
func (s *LunarServer) SendFileMessage(filePath string, fileName string, groupID string) error {
	if strings.TrimSpace(groupID) == "" {
		return fmt.Errorf("文件消息缺少 group_id")
	}
	return s.writeFileFrame(filePath, fileName, groupID, "")
}

// SendPrivateFileMessage 私聊发文件（实现 PrivateMediaSender）。
func (s *LunarServer) SendPrivateFileMessage(userID string, filePath string, fileName string) error {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return fmt.Errorf("私聊文件缺少 user_id")
	}
	return s.writeFileFrame(filePath, fileName, "", userID)
}

func (s *LunarServer) writeFileFrame(filePath, fileName, groupID, userID string) error {
	fileData := LunarFileData{
		Type:     "file",
		FilePath: filePath,
		FileName: fileName,
		GroupID:  groupID,
	}
	msg := LunarMessage{
		Type:    "file",
		GroupID: groupID,
	}
	if userID != "" {
		fileData.UserID = userID
		fileData.MessageType = "private"
		msg.UserID = userID
		msg.MessageType = "private"
	}

	dataBytes, err := json.Marshal(fileData)
	if err != nil {
		return fmt.Errorf("序列化文件消息失败: %w", err)
	}
	msg.Data = dataBytes

	msgBytes, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("序列化消息失败: %w", err)
	}

	return s.writeLunarFrame(msgBytes)
}

// SendCommand 发送平台级命令（如禁言、撤回消息等）
func (s *LunarServer) SendCommand(commandName string, args map[string]any) error {
	groupID, _ := args["group_id"].(string)

	var msgType string
	var dataBytes []byte
	var err error

	switch commandName {
	case "GROUP_BAN":
		msgType = "group_ban"
		userID, _ := args["qq_id"].(string)
		duration := 0
		if d, ok := args["duration"]; ok {
			switch v := d.(type) {
			case string:
				fmt.Sscanf(v, "%d", &duration)
			case float64:
				duration = int(v)
			case int:
				duration = v
			}
		}
		banData := LunarGroupBanData{
			Type:     "group_ban",
			GroupID:  groupID,
			UserID:   userID,
			Duration: duration,
		}
		dataBytes, err = json.Marshal(banData)

	case "DELETE_MSG":
		msgType = "delete_msg"
		messageID, _ := args["message_id"].(string)
		delData := LunarDeleteMsgData{
			Type:      "delete_msg",
			GroupID:   groupID,
			MessageID: messageID,
		}
		dataBytes, err = json.Marshal(delData)

	case "GROUP_KICK":
		msgType = "group_kick"
		userID, _ := args["user_id"].(string)
		rejectAddRequest := false
		if r, ok := args["reject_add_request"]; ok {
			if v, ok := r.(bool); ok {
				rejectAddRequest = v
			}
		}
		kickData := LunarKickData{
			Type:             "group_kick",
			GroupID:          groupID,
			UserID:           userID,
			RejectAddRequest: rejectAddRequest,
		}
		dataBytes, err = json.Marshal(kickData)

	case "GROUP_WHOLE_BAN":
		msgType = "group_whole_ban"
		enable := false
		if e, ok := args["enable"]; ok {
			if v, ok := e.(bool); ok {
				enable = v
			}
		}
		banData := LunarWholeBanData{
			Type:    "group_whole_ban",
			GroupID: groupID,
			Enable:  enable,
		}
		dataBytes, err = json.Marshal(banData)

	case "SEND_POKE":
		msgType = "send_poke"
		userID, _ := args["user_id"].(string)
		pokeData := LunarPokeData{
			Type:    "send_poke",
			GroupID: groupID,
			UserID:  userID,
		}
		dataBytes, err = json.Marshal(pokeData)

	case "SET_GROUP_NAME":
		msgType = "set_group_name"
		name, _ := args["name"].(string)
		nameData := LunarSetNameData{
			Type:    "set_group_name",
			GroupID: groupID,
			Name:    name,
		}
		dataBytes, err = json.Marshal(nameData)

	case "GET_GROUP_MEMBER_LIST":
		msgType = "get_group_member_list"
		noCache := false
		if nc, ok := args["no_cache"]; ok {
			if v, ok := nc.(bool); ok {
				noCache = v
			}
		}
		listData := LunarGetMemberListData{
			Type:    "get_group_member_list",
			GroupID: groupID,
			NoCache: noCache,
		}
		dataBytes, err = json.Marshal(listData)

	case "GET_GROUP_INFO":
		msgType = "get_group_info"
		infoData := LunarGetMemberListData{
			Type:    "get_group_info",
			GroupID: groupID,
		}
		dataBytes, err = json.Marshal(infoData)

	case "GET_GROUP_FILE_URL":
		msgType = "get_group_file_url"
		fileID, _ := args["file_id"].(string)
		fileName, _ := args["file_name"].(string)
		fileData := LunarGetGroupFileURLData{
			Type:     "get_group_file_url",
			GroupID:  groupID,
			FileID:   fileID,
			FileName: fileName,
		}
		dataBytes, err = json.Marshal(fileData)

	default:
		return fmt.Errorf("未知的平台命令: %s", commandName)
	}

	if err != nil {
		return fmt.Errorf("序列化命令消息失败: %w", err)
	}

	msg := LunarMessage{
		Type:    msgType,
		GroupID: groupID,
		Data:    dataBytes,
	}

	msgBytes, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("序列化消息失败: %w", err)
	}

	return s.writeLunarFrame(msgBytes)
}

// GetGroupFileURL 通过适配器向 NapCat 换取群文件的新鲜直链。
// 分享链接会过期，下载前再换一次，避免拿到几天前的失效地址。
// fileName 是兜底：消息段的 file_id 是原始 file_uuid，NapCat 换链只认编码 token，
// 直连失败时适配器会用文件名回查群文件列表重新拿 token。
func (s *LunarServer) GetGroupFileURL(groupID, fileID, fileName string) (string, error) {
	fileID = strings.TrimSpace(fileID)
	if fileID == "" {
		return "", fmt.Errorf("缺少文件 ID")
	}
	ch := make(chan groupFileURLResult, 1)
	s.fileURLMu.Lock()
	if s.fileURLWait == nil {
		s.fileURLWait = make(map[string]chan groupFileURLResult)
	}
	s.fileURLWait[fileID] = ch
	s.fileURLMu.Unlock()
	defer func() {
		s.fileURLMu.Lock()
		delete(s.fileURLWait, fileID)
		s.fileURLMu.Unlock()
	}()

	if err := s.SendCommand("GET_GROUP_FILE_URL", map[string]any{
		"group_id":  groupID,
		"file_id":   fileID,
		"file_name": fileName,
	}); err != nil {
		return "", err
	}
	select {
	case r := <-ch:
		// 适配器会把 NapCat 的真实报错带回来（如"文件不存在"），别吞掉只说"没拿到"。
		if strings.TrimSpace(r.err) != "" {
			return "", fmt.Errorf("%s", strings.TrimSpace(r.err))
		}
		if strings.TrimSpace(r.url) == "" {
			return "", fmt.Errorf("适配器没有拿到文件直链")
		}
		return r.url, nil
	case <-time.After(20 * time.Second):
		return "", fmt.Errorf("等适配器返回文件直链超时")
	}
}

func (s *LunarServer) handleWriteGroupFileURL(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req LunarGroupFileURLData
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.fileURLMu.Lock()
	ch := s.fileURLWait[req.FileID]
	s.fileURLMu.Unlock()
	if ch != nil {
		select {
		case ch <- groupFileURLResult{url: strings.TrimSpace(req.URL), err: strings.TrimSpace(req.Error)}:
		default:
		}
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("OK"))
}

// handleWriteMemberList 接收桥接适配器发来的群成员列表
func (s *LunarServer) handleWriteMemberList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		log.Errorw("Failed to read member list body", "error", err)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	defer r.Body.Close()

	// 格式: {"group_id": "160063908", "members": {"昵称1": "qq号1", "昵称2": "qq号2", ...}}
	var req struct {
		GroupID string            `json:"group_id"`
		Members map[string]string `json:"members"`
	}
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		log.Errorw("Failed to parse member list", "error", err)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	memberListCacheMu.Lock()
	memberListCache[req.GroupID] = req.Members
	memberListVersion[req.GroupID]++
	if ch, ok := memberListSignal[req.GroupID]; ok {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	memberListCacheMu.Unlock()

	log.Infow("Member list updated", "group_id", req.GroupID, "count", len(req.Members))
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("OK"))
}

// handleWriteGroupInfo 接收桥接适配器回传的群名信息。
// 格式: {"group_id": "...", "group_name": "..."}
func (s *LunarServer) handleWriteGroupInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		log.Errorw("Failed to read group info body", "error", err)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	defer r.Body.Close()

	var req struct {
		GroupID   string `json:"group_id"`
		GroupName string `json:"group_name"`
	}
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		log.Errorw("Failed to parse group info", "error", err)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.GroupID == "" || req.GroupName == "" {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK"))
		return
	}

	groupNameCacheMu.Lock()
	groupNameCache[req.GroupID] = req.GroupName
	groupNameVersion[req.GroupID]++
	if ch, ok := groupNameSignal[req.GroupID]; ok {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	groupNameCacheMu.Unlock()

	log.Infow("Group info updated", "group_id", req.GroupID, "group_name", req.GroupName)
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("OK"))
}

// cacheSenderInfo 将发送者的昵称→ID映射缓存到群成员列表
// 只要用户在群里发过言，就能通过昵称查到QQ号
func cacheSenderInfo(groupID string, senderName string, senderID string) {
	memberListCacheMu.Lock()
	defer memberListCacheMu.Unlock()

	if _, ok := memberListCache[groupID]; !ok {
		memberListCache[groupID] = make(map[string]string)
	}
	memberListCache[groupID][senderName] = senderID
}

// LookupUser 通过群号和昵称查找用户ID，找不到返回空字符串
func LookupUser(groupID string, displayName string) string {
	memberListCacheMu.RLock()
	defer memberListCacheMu.RUnlock()

	groupMembers, ok := memberListCache[groupID]
	if !ok {
		return ""
	}
	userID, ok := groupMembers[displayName]
	if ok {
		return userID
	}
	// 精确匹配失败：做容错（去空白后比较），应对 @昵称 与缓存昵称间细微的空白/格式差异。
	// 不搞子串模糊，防止发错@。
	normDisplay := stripBlank(displayName)
	if normDisplay != "" {
		for nickname, qq := range groupMembers {
			if stripBlank(nickname) == normDisplay {
				return qq
			}
		}
	}
	return ""
}

// stripBlank 去除字符串中的所有空白字符（含全角空格），用于尼克名容错比较。
func stripBlank(s string) string {
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\u3000' {
			return -1
		}
		return r
	}, s)
}

// MemberInfo 群成员信息（昵称 + QQ号）。
type MemberInfo struct {
	Nickname string
	UserID   string
}

// GetGroupMembers 返回指定群的成员列表（基于缓存，昵称→QQ）。
// 缓存由适配器通过 /write/member-list 推送，未发言成员可能缺失。
func GetGroupMembers(groupID string) []MemberInfo {
	memberListCacheMu.RLock()
	defer memberListCacheMu.RUnlock()

	groupMembers, ok := memberListCache[groupID]
	if !ok {
		return nil
	}
	// map 遍历顺序随机，先收集再排序以保证输出稳定。
	members := make([]MemberInfo, 0, len(groupMembers))
	for nickname, userID := range groupMembers {
		members = append(members, MemberInfo{Nickname: nickname, UserID: userID})
	}
	sort.Slice(members, func(i, j int) bool {
		return members[i].Nickname < members[j].Nickname
	})
	return members
}

// memberListWaitTimeout 同步等待成员列表刷新的超时。
const memberListWaitTimeout = 8 * time.Second

// RequestGroupMembers 主动请求适配器刷新指定群的成员列表，并同步等待回传。
// 返回刷新后的成员（可能仍为空，说明适配器未上报或群无成员）。
// 若平台驱动未就绪或等待超时，返回当前缓存。
func RequestGroupMembers(groupID string) []MemberInfo {
	if groupID == "" {
		return nil
	}

	drv := DefaultPlatformDriver
	if drv == nil {
		return GetGroupMembers(groupID)
	}

	memberListCacheMu.Lock()
	if _, ok := memberListSignal[groupID]; !ok {
		memberListSignal[groupID] = make(chan struct{}, 1)
	}
	prevVersion := memberListVersion[groupID]
	memberListCacheMu.Unlock()

	if err := drv.SendCommand("GET_GROUP_MEMBER_LIST", map[string]any{
		"group_id": groupID,
		"no_cache": true,
	}); err != nil {
		log.Warnw("请求刷新群成员列表失败", "group_id", groupID, "error", err)
		return GetGroupMembers(groupID)
	}

	// 等待版本变化：轮询直到回传或超时。
	deadline := time.Now().Add(memberListWaitTimeout)
	for time.Now().Before(deadline) {
		memberListCacheMu.RLock()
		cur := memberListVersion[groupID]
		memberListCacheMu.RUnlock()
		if cur > prevVersion {
			break
		}
		select {
		case <-time.After(100 * time.Millisecond):
		}
	}

	return GetGroupMembers(groupID)
}

// groupNameWaitTimeout 同步等待群名刷新的超时。
const groupNameWaitTimeout = 5 * time.Second

// RequestGroupName 主动请求适配器查询指定群的真实群名，并同步等待回传。
// 返回拉取到的群名；失败或超时返回空串。
func RequestGroupName(groupID string) string {
	if groupID == "" {
		return ""
	}

	drv := DefaultPlatformDriver
	if drv == nil {
		return ""
	}

	groupNameCacheMu.Lock()
	if _, ok := groupNameSignal[groupID]; !ok {
		groupNameSignal[groupID] = make(chan struct{}, 1)
	}
	prevVersion := groupNameVersion[groupID]
	groupNameCacheMu.Unlock()

	if err := drv.SendCommand("GET_GROUP_INFO", map[string]any{
		"group_id": groupID,
	}); err != nil {
		log.Warnw("请求查询群名失败", "group_id", groupID, "error", err)
		return ""
	}

	deadline := time.Now().Add(groupNameWaitTimeout)
	for time.Now().Before(deadline) {
		groupNameCacheMu.RLock()
		cur := groupNameVersion[groupID]
		name := groupNameCache[groupID]
		groupNameCacheMu.RUnlock()
		if cur > prevVersion {
			return name
		}
		select {
		case <-time.After(100 * time.Millisecond):
		}
	}
	return ""
}

func (s *LunarServer) Stop() error {
	s.stopOnce.Do(func() {
		close(s.closeChan)

		s.wsMutex.Lock()
		conn := s.wsConn
		s.wsConn = nil
		s.isRunning = false
		s.wsMutex.Unlock()
		if conn != nil {
			_ = conn.Close()
		}

		if s.httpServer != nil {
			_ = s.httpServer.Close()
		}

		// 关闭事件通道前先拿写锁，确保不会与在途事件发送并发。
		s.eventMu.Lock()
		close(s.eventChan)
		s.eventMu.Unlock()
	})

	log.Info("Lunar server stopped")
	return nil
}

// ReformatReplyContent 将 Lunar 适配器的回复格式改写为更自然的显示格式
// targetName 来自 ReplySenderID 匹配，是真正发送被回复消息的人
// 输入: "[回复: 真的啊，我刷了半天B站全是美食视频，没看到什么新闻] 真的吗" + targetName="钛宇·星光阁"
// 输出: "[回复 钛宇·星光阁：真的啊，我刷了半天B站全是美食视频，没看到什么新闻]，说：真的吗"
func ReformatReplyContent(content string, targetName string) string {
	content = strings.TrimSpace(content)

	// 先去掉可能存在的 senderName 前缀（如 "月白清风⁧～喵⁧ : "）
	// 如果 senderPrefix 没有被 handleWriteMessage 中剥离，这里再兜底一次
	if idx := strings.Index(content, " : "); idx != -1 {
		beforeColon := content[:idx]
		if !strings.Contains(beforeColon, "[") {
			content = strings.TrimSpace(content[idx+3:])
		}
	}

	// 匹配 [回复: ...] 或 [回复：...] 格式
	if !strings.HasPrefix(content, "[回复:") && !strings.HasPrefix(content, "[回复：") {
		return content
	}

	// 去掉 "[回复:" 或 "[回复：" 前缀
	var rest string
	if after, ok := strings.CutPrefix(content, "[回复:"); ok {
		rest = after
	} else {
		rest, _ = strings.CutPrefix(content, "[回复：")
	}
	rest = strings.TrimSpace(rest)

	// 找到 ] 的位置，分割回复内容和实际消息
	replySection, afterBracketRaw, found := strings.Cut(rest, "]")
	if !found {
		return content
	}
	afterBracket := strings.TrimSpace(afterBracketRaw) // "真的吗"

	// 尝试从回复内容中提取目标名（以中文逗号" ，"分隔）
	// 优先使用传入的 targetName（来自 ReplySenderID），否则从文本中提取
	var formattedReply string
	if targetName != "" {
		// 有明确的目标名，直接使用
		formattedReply = fmt.Sprintf("[回复 %s：%s]", targetName, replySection)
	} else {
		// 没有目标名，保留原始格式 [回复: ...]
		formattedReply = fmt.Sprintf("[回复: %s]", replySection)
	}

	if afterBracket != "" {
		return fmt.Sprintf("%s，说：%s", formattedReply, afterBracket)
	}
	return formattedReply
}
