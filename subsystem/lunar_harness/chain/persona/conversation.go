package persona

import (
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"regexp"
	"slices"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/agentstatus"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/lyricsync"
	"LunarSubsystem/LunarHarness/engine/mediaobject"
	memory "LunarSubsystem/LunarHarness/engine/memory"
	persistence "LunarSubsystem/LunarHarness/engine/persistence"
	"LunarSubsystem/LunarHarness/engine/resource"
	"LunarSubsystem/LunarHarness/engine/runmode"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

var (
	// 以下正则都由 engine/resource 的权威文法拼出，禁止另写类型码集合
	noticeRegex = regexp.MustCompile(`^\[已收录\]\s*(` + resource.HandlePattern + `)\s*(.*)$`)
)

// newID 生成消息 ID（时间戳 + 随机后缀）
func newID() string {
	return fmt.Sprintf("%s%s", strings.ToLower(fmt.Sprintf("%x", time.Now().UnixNano()/1e6)), randomLetters())
}

func randomLetters() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	var builder strings.Builder
	for i := 0; i < 6; i++ {
		builder.WriteByte(alphabet[rand.Intn(len(alphabet))])
	}
	return builder.String()
}

// splitUserPrefix 拆出 `[群聊: 群名][用户: 名字]: ` 前缀
//
// 解析复用 engine/memory 的权威实现，本包不维护第二份前缀正则。
// 没有用户前缀时返回空发送者与原始文本（与旧实现一致，群名前缀不在此剥离）。
func splitUserPrefix(text string) (sender, body string) {
	parts := memory.SplitConversationPrefix(text)
	if strings.TrimSpace(parts.UserName) == "" {
		return "", text
	}
	return strings.TrimSpace(parts.UserName), parts.Body
}

// pathPartOf 去掉地址中的查询串与锚点
func pathPartOf(source string) string {
	path := source
	if cut := strings.IndexAny(path, "?#"); cut >= 0 {
		path = path[:cut]
	}
	return path
}

// toDisplaySource 转成前端可查看原图的地址
func toDisplaySource(source string) string {
	raw := strings.TrimSpace(source)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "data:") || strings.HasPrefix(raw, "blob:") {
		return raw
	}
	path := pathPartOf(raw)
	if index := strings.Index(path, fileReadPath); index >= 0 {
		return path[index:]
	}
	if strings.HasPrefix(path, "multimedia/") {
		return fileReadPath + path
	}
	return raw
}

// localPathToReadURL 本地路径 → /file/read/ 地址（仅 multimedia/ 下）
func localPathToReadURL(source string) string {
	if source == "" {
		return ""
	}
	normalized := strings.ReplaceAll(source, "\\", "/")
	if cut := strings.IndexAny(normalized, "?#"); cut >= 0 {
		normalized = normalized[:cut]
	}
	marker := strings.LastIndex(strings.ToLower(normalized), "/multimedia/")
	rel := ""
	if marker >= 0 {
		rel = normalized[marker+1:]
	} else if strings.HasPrefix(strings.ToLower(normalized), "multimedia/") {
		rel = normalized
	}
	if rel == "" {
		return ""
	}
	return fileReadPath + rel
}

// attachmentLabel 附件显示名。
//
// 图片与视频的入站地址常是 data URI（QQ 图传）或内容哈希路径（multimedia/<哈希>.jpg），
// 都没有用户可读的文件名；早先截地址末段当标签，结果把 base64 尾巴（如
// "5JlkPQAAAABJRU5ErkJggg=="）当成名字显示在图片角标上。这里统一按类型给中文标签。
func attachmentLabel(kind string) string {
	switch kind {
	case "image":
		return "图片"
	case "video":
		return "视频"
	case "audio":
		return "语音"
	default:
		return "文件"
	}
}

// buildUserRecordWithID 用指定 ID 构造用户消息记录；id 为空时生成新 ID。
func buildUserRecordWithID(id string, content any) *CachedMessage {
	attachments := make([]CachedAttachment, 0)
	texts := make([]string, 0)
	quotes := make([]QuotedMessage, 0)
	sender := ""
	hasImage := false
	hasVoice := false

	pushAttachment := func(kind, source string) {
		src := toDisplaySource(source)
		if src == "" {
			return
		}
		attachments = append(attachments, CachedAttachment{Type: kind, Src: src, Label: attachmentLabel(kind)})
	}
	pushText := func(raw string) {
		parsedSender, parsedBody := splitUserPrefix(raw)
		if sender == "" && parsedSender != "" {
			sender = parsedSender
		}
		if parsedBody == "" {
			return
		}
		texts = append(texts, raw)
	}

	if text, ok := content.(string); ok {
		pushText(text)
	} else {
		for _, item := range asItems(content) {
			switch item.Type {
			case ContentText:
				pushText(item.Text)
			case ContentImageURL:
				if item.ImageURL != nil {
					pushAttachment("image", item.ImageURL.URL)
					hasImage = true
				}
			case ContentImageStatic:
				if item.ImageStatic != nil {
					pushAttachment("image", item.ImageStatic.Reference())
					hasImage = true
				}
			case ContentImageAnimated:
				if item.ImageAnimated != nil {
					pushAttachment("image", item.ImageAnimated.Reference())
					hasImage = true
				}
			case ContentVideo:
				if item.Video != nil {
					pushAttachment("video", item.Video.Reference())
					hasImage = true
				}
			case ContentAudio:
				// 音频实体在接入阶段落盘并转写，缓存只记录语音分类
				if item.Audio != nil {
					attachments = append(attachments, CachedAttachment{Type: "audio", Label: "语音"})
					hasVoice = true
				}
			case ContentAudioHandle:
				if item.AudioHandle != nil {
					attachments = append(attachments, CachedAttachment{
						Type:   "audio",
						Label:  "语音",
						Handle: item.AudioHandle.Handle,
						Text:   item.AudioHandle.Text,
					})
					hasVoice = true
				}
			case ContentQuote:
				if item.Quote != nil {
					for _, quoted := range item.Quote.Messages {
						quotes = append(quotes, quoted)
						if strings.TrimSpace(quoted.AudioHandle) != "" {
							hasVoice = true
						}
					}
				}
			}
		}
	}

	text := strings.TrimSpace(strings.Join(texts, "\n"))
	if text == "" && len(attachments) == 0 && len(quotes) == 0 {
		return nil
	}
	categories := make([]string, 0)
	if text != "" {
		categories = append(categories, "text")
	}
	if hasImage {
		categories = append(categories, "image")
	}
	if hasVoice {
		categories = append(categories, "voice")
	}
	hasFileRef := false
	for _, rawHandle := range resource.ExtractHandles(text) {
		parsed, ok := resource.ParseHandle(rawHandle)
		if ok && parsed.Kind != resource.KindVideo && parsed.Kind != resource.KindURL {
			hasFileRef = true
			break
		}
	}
	if hasFileRef {
		categories = append(categories, "file")
	}
	if len(categories) == 0 {
		categories = []string{"text"}
	}
	if id == "" {
		id = newID()
	}
	record := &CachedMessage{
		ID:         id,
		Role:       RoleUser,
		Categories: categories,
		Content:    text,
		Timestamp:  time.Now().UnixMilli(),
	}
	if sender != "" {
		record.Sender = sender
	}
	if len(attachments) > 0 {
		record.Attachments = attachments
	}
	if len(quotes) > 0 {
		record.Quotes = quotes
	}
	return record
}

// appendUserRecord 写入一条用户消息记录；同一 ID 已在缓存中时跳过并按需补写快照。
func appendUserRecord(record *CachedMessage) {
	if record == nil {
		return
	}
	if !appendCachedMessageUnique(*record) {
		return
	}
	persistConversation()
}

// syncUserRecord 把资源转换后的用户消息同步到展示缓存并广播。
//
// 用户消息入队时会先按原文广播；若原文只含被前端抽成信封的链接，入队阶段
// 甚至没有可展示正文。进入模型上下文前资源化完成后，这里按同一 ID 补建或
// 更新记录并重新广播，前端据此把同一条气泡换成句柄卡片；内容未变化不写盘、不广播。
func syncUserRecord(record *CachedMessage) bool {
	if record == nil || record.ID == "" {
		return false
	}
	cacheMu.Lock()
	index := -1
	for i := len(cachedMessages) - 1; i >= 0; i-- {
		if cachedMessages[i].ID == record.ID && cachedMessages[i].Role == RoleUser {
			index = i
			break
		}
	}
	if index < 0 {
		cachedMessages = append(cachedMessages, *record)
		if len(cachedMessages) > maxCacheMessages {
			cachedMessages = cachedMessages[len(cachedMessages)-maxCacheMessages:]
		}
		cacheMu.Unlock()
		persistConversation()
		PushMessageFunc("user_message", *record)
		return true
	}
	existing := cachedMessages[index]
	unchanged := existing.Content == record.Content && existing.Pending == record.Pending && (existing.Sender != "" || record.Sender == "")
	if unchanged {
		for _, category := range record.Categories {
			if !slices.Contains(existing.Categories, category) {
				unchanged = false
				break
			}
		}
	}
	if unchanged {
		cacheMu.Unlock()
		return false
	}
	merged := existing
	merged.Content = record.Content
	merged.Pending = record.Pending
	// 资源转换只改展示正文；引用、附件、语音、到达时间等入队阶段字段原样保留。
	merged.Categories = append([]string(nil), existing.Categories...)
	for _, category := range record.Categories {
		if !slices.Contains(merged.Categories, category) {
			merged.Categories = append(merged.Categories, category)
		}
	}
	if merged.Sender == "" && record.Sender != "" {
		merged.Sender = record.Sender
	}
	cachedMessages[index] = merged
	cacheMu.Unlock()
	persistConversation()
	PushMessageFunc("user_message", merged)
	return true
}

// recordAssistantContextFrom 记录一条带发言者的助手消息（sender 为空表示默认人格）
//
// 正文入库时已带说话人前缀：月华由 pushAssistantContextFrom 统一补，琉璃由
// agents/Crystal 在产出时自带。
func recordAssistantContextFrom(sender, kind, content, audio string) {
	appendCachedMessage(buildAssistantContextCard(sender, kind, content, audio))
}

// buildAssistantContextCard 构造一条带发言者的助手消息记录。
func buildAssistantContextCard(sender, kind, content, audio string) CachedMessage {
	record := CachedMessage{
		ID:         newID(),
		Role:       RoleAssistant,
		Sender:     sender,
		Categories: []string{"text"},
		Content:    content,
		Timestamp:  time.Now().UnixMilli(),
	}
	switch kind {
	case "text":
		if audio != "" {
			record.Categories = []string{"text", "voice"}
			record.Audio = audio
		}
		body := memory.SplitConversationPrefix(strings.TrimSpace(content)).Body
		if match := noticeRegex.FindStringSubmatch(strings.TrimSpace(body)); match != nil {
			record.Categories = []string{"text", "file"}
			record.FileRef = match[1]
			// 句柄文法内含 5 个捕获组，标签是最后一个捕获组
			label := strings.TrimSpace(match[len(match)-1])
			if label == "" {
				label = match[1]
			}
			record.FileLabel = label
		}
	default:
		record.Categories = []string{kind}
	}
	return record
}

// pushContext 推送上下文数据
func pushContext(kind, content, audio string, auto bool) bool {
	if runmode.PureServerMode() {
		return false
	}
	PushMessageFunc("context", PushContextData{
		Type: kind, Content: content, Audio: audio, Auto: auto,
	})
	return true
}

// pushAssistantContextFrom 以指定发言者推送助手上下文并写入缓存
//
// 月华（sender 为空）的正式发言在推送前补说话人前缀；过程产物（auto）不补。
// 双人格的正式输出统一走 persona_emit.go 的 emitPersonaText。
func pushAssistantContextFrom(sender, kind, content, audio string, auto bool) bool {
	if !auto && sender == "" {
		content = memory.WithSpeakerPrefix(agentinfo.SpeakerLunar, content)
	}
	return pushAssistantRaw(sender, kind, content, audio, auto)
}

// pushAssistantRaw 推送一条已经带好发言者前缀的正文，不再改写内容。
func pushAssistantRaw(sender, kind, content, audio string, auto bool) bool {
	if runmode.PureServerMode() {
		return false
	}
	// 正式正文（含配音）即将推给前端与 QQ：在发送点上报「发消息」。
	// 过程块（auto）不改变人物状态：它属于当前推理，仍由回合起始的「思考中」表示。
	if !auto && kind == "text" {
		agentstatus.Push(agentstatus.Message)
	}
	record := buildAssistantContextCard(sender, kind, content, audio)
	PushMessageFunc("context", PushContextData{
		ID: record.ID, Type: kind, Content: content, Audio: audio, Auto: auto, Sender: sender,
	})
	appendCachedMessage(record)
	persistConversation()
	return true
}

// PushResourceCard 把一条网络资源句柄作为月华的独立卡片消息推给前端。
//
// 观影工具看完视频后调用：正文只有规范句柄（@V / @U），标题、站点与摘要
// 由前端沿用资源解析接口补全，不另设卡片字段或专用消息类型。
func PushResourceCard(handle string) bool {
	parsed, ok := resource.ParseHandle(strings.TrimSpace(handle))
	if !ok || parsed.Seq <= 0 {
		return false
	}
	if parsed.Kind != resource.KindVideo && parsed.Kind != resource.KindURL {
		return false
	}
	return pushAssistantRaw("", "text", parsed.Text(), "", true)
}

// PushAssistantMusic 推送一条音乐消息并写入缓存。
//
// 两个前端共用同一份数据：音频地址 + 标题 + 描述 + 时长；完整 MV 再附带
// MV 页面的打开地址、资源句柄与相对路径，前端可直接在 WebView / 内嵌视图中
// 渲染页面，无需用户去本地目录里找文件。
// lyrics 是带演唱时间轴的歌词行，与音频同批下发，前端播放时据此同步高亮。
func PushAssistantMusic(title, summary string, duration float64, audio, mvURL, mvHandle, mvPath string, lyrics []lyricsync.Line) bool {
	if runmode.PureServerMode() {
		return false
	}
	record := CachedMessage{
		ID:            newID(),
		Role:          RoleAssistant,
		Categories:    []string{"music"},
		Audio:         audio,
		MusicTitle:    title,
		MusicSummary:  summary,
		MusicDuration: duration,
		MusicLyrics:   lyrics,
		MVURL:         mvURL,
		MVHandle:      mvHandle,
		MVPath:        mvPath,
		Timestamp:     time.Now().UnixMilli(),
	}
	PushMessageFunc("context", PushContextData{
		ID: record.ID, Type: "music", Audio: audio, Title: title, Summary: summary, Duration: duration,
		MVURL: mvURL, MVHandle: mvHandle, MVPath: mvPath, Lyrics: lyrics,
	})
	appendCachedMessage(record)
	persistConversation()
	return true
}

// pushAssistantImage 推送助手图片并写入近期记忆。
//
// sender 是本轮人格的发言者显示名：表情包、插图都必须以产出它的角色身份出现，
// 不能统一落到默认人格月华头上。
func pushAssistantImage(images []string, isSticker bool, sender string) []string {
	if runmode.PureServerMode() {
		return nil
	}
	canonical := RegisterPainterImages(images)
	ids := make([]string, len(canonical))
	records := make([]CachedMessage, 0, len(canonical))
	label := "图片"
	if isSticker {
		label = "表情包"
	}
	for index, image := range canonical {
		if image == "" {
			continue
		}
		src := toDisplaySource(image)
		if src == "" || strings.HasPrefix(src, "data:") || strings.HasPrefix(src, "blob:") {
			continue
		}
		record := CachedMessage{
			ID:         newID(),
			Role:       RoleAssistant,
			Categories: []string{"image"},
			Sender:     sender,
			ImageSrc:   src,
			ImageLabel: label,
			Timestamp:  time.Now().UnixMilli(),
		}
		ids[index] = record.ID
		records = append(records, record)
	}
	PushMessageFunc("image", PushImageData{Type: "image", Images: canonical, Sticker: isSticker, Sender: sender, IDs: ids})
	for _, record := range records {
		appendCachedMessage(record)
	}
	persistConversation()
	return canonical
}

// registerPushedImage 把待推送图片登记进句柄体系并归一化 URL
func registerPushedImage(raw string) string {
	rel := ""
	switch {
	case strings.HasPrefix(raw, fileReadPath):
		rel = strings.TrimPrefix(raw, fileReadPath)
	case strings.HasPrefix(raw, "multimedia/"):
		rel = raw
	default:
		return raw
	}
	canonical, _, err := resource.RegisterPath(rel)
	if err != nil || canonical == "" || strings.HasPrefix(canonical, "@") {
		return raw
	}
	return fileReadPath + canonical
}

// appendCachedMessage 追加一条缓存消息
func appendCachedMessage(record CachedMessage) {
	cacheMu.Lock()
	cachedMessages = append(cachedMessages, record)
	if len(cachedMessages) > maxCacheMessages {
		cachedMessages = cachedMessages[len(cachedMessages)-maxCacheMessages:]
	}
	cacheMu.Unlock()
}

// appendCachedMessageUnique 按 ID 去重后追加；返回是否真正写入。
func appendCachedMessageUnique(record CachedMessage) bool {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	for i := len(cachedMessages) - 1; i >= 0; i-- {
		if cachedMessages[i].ID == record.ID {
			return false
		}
	}
	cachedMessages = append(cachedMessages, record)
	if len(cachedMessages) > maxCacheMessages {
		cachedMessages = cachedMessages[len(cachedMessages)-maxCacheMessages:]
	}
	return true
}

// stampArchivedTimes 从对话缓存回填被淘汰消息的原始发言时间。
//
// 缓存的 Timestamp 是毫秒（与前端 messages.js 一致），记忆库按秒落库；
// 找不到对应 ID 时保持 0，由记忆写入层按入档时间兜底。
func stampArchivedTimes(messages []PostMessage) {
	if len(messages) == 0 {
		return
	}
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if len(cachedMessages) == 0 {
		return
	}
	times := make(map[string]int64, len(cachedMessages))
	for _, record := range cachedMessages {
		if record.ID != "" && record.Timestamp > 0 {
			times[record.ID] = record.Timestamp / 1000
		}
	}
	for i := range messages {
		if messages[i].Timestamp > 0 {
			continue
		}
		if ts := times[strings.TrimSpace(messages[i].ID)]; ts > 0 {
			messages[i].Timestamp = ts
		}
	}
}

// dropCachedBefore 让持久化缓存跟上近期记忆的批量淘汰。
//
// 窗口里保留的第一条带 ID 的真实消息就是缓存边界：它之前的记录已经入档。
// 那些记录若继续留在 messages.json 里，重启后会被读回窗口，重复占用近期额度；
// 记忆库虽按 MessageID 去重，窗口仍会被同一批旧消息重新挤满。找不到边界时不动。
func dropCachedBefore(messages []PostMessage) {
	index := -1
	cacheMu.Lock()
	for _, message := range messages {
		id := strings.TrimSpace(message.ID)
		if id == "" {
			continue
		}
		index = -1
		for i, record := range cachedMessages {
			if record.ID == id {
				index = i
				break
			}
		}
		if index >= 0 {
			break
		}
	}
	if index > 0 {
		cachedMessages = append([]CachedMessage{}, cachedMessages[index:]...)
	}
	cacheMu.Unlock()
	if index > 0 {
		persistConversation()
	}
}

// persistConversation 把当前缓存写入文件
func persistConversation() {
	cacheMu.Lock()
	if len(cachedMessages) > maxCacheMessages {
		cachedMessages = cachedMessages[len(cachedMessages)-maxCacheMessages:]
	}
	text := safeJSON(cachedMessages, "[]")
	if text == lastSnapshot {
		cacheMu.Unlock()
		return
	}
	cacheMu.Unlock()
	if _, err := persistence.SaveFileEx(conversationCacheFile, persistence.SaveOptions{Overwrite: true}, strings.NewReader(text)); err != nil {
		logger.Warn(lunarCoreModule, "[对话缓存] 写入失败: %v", err)
		return
	}
	cacheMu.Lock()
	lastSnapshot = text
	cacheMu.Unlock()
}

// normalizeRecord 规整缓存条目
func normalizeRecord(raw map[string]any) *CachedMessage {
	role, _ := raw["role"].(string)
	if role != RoleUser && role != RoleAssistant && role != RoleEvent {
		return nil
	}
	content, _ := raw["content"].(string)
	sender, _ := raw["sender"].(string)
	switch role {
	case RoleUser:
		content = normalizeInboundUserText(content)
		if parsedSender, _ := splitUserPrefix(content); parsedSender != "" {
			sender = parsedSender
		}
	case RoleEvent:
		// 事件气泡没有发送者用户名，正文原样保留。
		sender = ""
	default:
		content = cleanAssistantRecordContent(sender, content)
		if parsedSender, _ := splitUserPrefix(content); sender == "" {
			sender = parsedSender
		}
	}
	record := &CachedMessage{
		ID:        randomIDFrom(raw["id"]),
		Role:      role,
		Content:   content,
		Sender:    sender,
		Timestamp: int64(numberArg(raw, "timestamp")),
	}
	if categories, ok := raw["categories"].([]any); ok {
		for _, item := range categories {
			if text, ok := item.(string); ok {
				record.Categories = append(record.Categories, text)
			}
		}
	}
	if len(record.Categories) == 0 {
		if role == RoleEvent {
			record.Categories = []string{"life_event"}
		} else {
			record.Categories = []string{"text"}
		}
	}
	if attachments, ok := raw["attachments"].([]any); ok {
		for _, item := range attachments {
			entry, ok := item.(map[string]any)
			if !ok {
				continue
			}
			// 音频附件的句柄与转写文本必须一并还原：
			// 少了它们，重启后历史语音既无法显示转写，也无法在下一轮重放给模型，
			// 而且随后的整表回写会把这两个字段从缓存文件里彻底抹掉。
			record.Attachments = append(record.Attachments, CachedAttachment{
				Type:   stringArg(entry, "type"),
				Src:    stringArg(entry, "src"),
				Label:  stringArg(entry, "label"),
				Handle: stringArg(entry, "handle"),
				Text:   stringArg(entry, "text"),
			})
		}
	}
	record.ImageSrc, _ = raw["imageSrc"].(string)
	record.ImageLabel, _ = raw["imageLabel"].(string)
	record.Audio, _ = raw["audio"].(string)
	record.MusicTitle, _ = raw["musicTitle"].(string)
	record.MusicSummary, _ = raw["musicSummary"].(string)
	record.MusicDuration = numberArg(raw, "musicDuration")
	record.FileRef, _ = raw["fileRef"].(string)
	record.FileLabel, _ = raw["fileLabel"].(string)
	if record.Timestamp == 0 {
		record.Timestamp = time.Now().UnixMilli()
	}
	return record
}

func randomIDFrom(value any) string {
	if text, ok := value.(string); ok && text != "" {
		return text
	}
	return newID()
}

// cachedToContext 把一条缓存消息还原成对话者上下文消息
func cachedToContext(record CachedMessage) *PostMessage {
	if record.Role == RoleEvent {
		text := strings.TrimSpace(record.Content)
		if text == "" {
			return nil
		}
		// 事件气泡以无说话人前缀的用户侧上下文进入共享历史，与前端展示内容保持一致。
		return &PostMessage{Role: RoleUser, Content: text}
	}
	if record.Role == RoleUser {
		sender, body := splitUserPrefix(record.Content)
		if sender == "" {
			sender = strings.TrimSpace(record.Sender)
		}
		text := record.Content
		prefix := ""
		if sender != "" && body == text {
			prefix = memory.SpeakerPrefix(sender)
		}
		items := make([]ContentItem, 0)
		if text != "" {
			items = append(items, ContentItem{Type: ContentText, Text: prefix + text})
		} else if sender != "" {
			items = append(items, ContentItem{Type: ContentText, Text: strings.TrimSuffix(memory.SpeakerPrefix(sender), " ")})
		}
		for _, attachment := range record.Attachments {
			switch attachment.Type {
			case "image":
				items = append(items, ContentItem{Type: ContentImageURL, ImageURL: &URLPayload{Type: mediaobject.TypeImageStatic, URL: attachment.Src}})
			case "video":
				// 历史缓存重放：视频只登记远程句柄，不重新下载落盘
				if handleText := videoHandleText(attachment.Src, channelOrigin, true); handleText != "" {
					items = append(items, ContentItem{Type: ContentText, Text: handleText})
				}
			case "audio":
				if attachment.Handle != "" || attachment.Text != "" {
					items = append(items, ContentItem{
						Type:        ContentAudioHandle,
						AudioHandle: &AudioHandlePayload{Handle: attachment.Handle, Text: attachment.Text},
					})
				} else if attachment.Src != "" {
					if handleText := audioHandleText(attachment.Src, mediaName(attachment.Src, ".wav"), channelOrigin); handleText != "" {
						items = append(items, ContentItem{Type: ContentText, Text: handleText})
					}
				}
			}
		}
		if len(items) == 0 {
			if text != "" {
				return &PostMessage{Role: RoleUser, Content: text}
			}
			return nil
		}
		// 历史重放只恢复已有资源句柄，不重新触发 B 站观看流程
		converted := convertMessageResourcesForReplay(PostMessage{Role: RoleUser, Content: items})
		if convertedItems := asItems(converted.Content); len(convertedItems) == 1 && convertedItems[0].Type == ContentText {
			return &PostMessage{Role: RoleUser, Content: convertedItems[0].Text}
		}
		return &PostMessage{Role: RoleUser, Content: converted.Content}
	}
	for _, category := range record.Categories {
		if category == "image" || category == "action" || category == "music" {
			return nil
		}
	}
	text := strings.TrimSpace(record.Content)
	if text == "" {
		return nil
	}
	// 助手记录回放为 assistant：正文写入历史前就带好了 `[用户: 名字]: ` 前缀，
	// 装配提示词时角色原样保留（见 model.go 的 dialogMessage），这里不做剥离。
	return &PostMessage{Role: RoleAssistant, Content: text}
}

// initConversationCache 读取缓存文件并载入对话者上下文
func initConversationCache(loadContext func([]PostMessage)) {
	file, _, _, err := persistence.ReadFile(conversationCacheFile)
	if err != nil {
		return
	}
	defer file.Close()
	raw, err := io.ReadAll(file)
	if err != nil || len(raw) == 0 {
		return
	}
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil {
		logger.Warn(lunarCoreModule, "[对话缓存] 载入失败: %v", err)
		return
	}
	records := make([]CachedMessage, 0, len(rows))
	for _, row := range rows {
		record := normalizeRecord(row)
		if record == nil {
			continue
		}
		records = append(records, *record)
	}
	if len(records) > maxCacheMessages {
		records = records[len(records)-maxCacheMessages:]
	}
	cacheMu.Lock()
	cachedMessages = records
	lastSnapshot = safeJSON(records, "[]")
	cacheMu.Unlock()
	context := make([]PostMessage, 0, len(records))
	for _, record := range records {
		message := cachedToContext(record)
		if message == nil {
			continue
		}
		// 带回稳定 ID：窗口下次批量淘汰时靠它对齐持久化缓存的退让边界。
		message.ID = record.ID
		// 带回原始发言时间：记忆入档用它，不能用入档时刻冒充。
		message.Timestamp = record.Timestamp / 1000
		context = append(context, *message)
	}
	if len(context) > 0 {
		loadContext(context)
	}
	logger.Info(lunarCoreModule, "[对话缓存] 已载入 %d 条近期记忆", len(context))
}
