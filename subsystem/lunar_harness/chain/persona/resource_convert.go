package persona

// resource_convert.go 未读上下文的统一资源清洗（ResourcesConversionHandle）
//
// 入站多模态信封已在 prepareInboundMessages 中完成「声明校验 + 落盘 + 字节校验」，
// 这里只处理清洗后的内部内容项：
//   - 静态图 → 原始资源链接（句柄由内容项单独携带，模型侧缩放与叠印由引擎完成）；
//   - 音频 → 句柄 + 转写文本；
//   - 引用消息 → 引用快照文本；
//   - 文本保持纯文本：URL 抽取由发送侧负责，接收侧不做任何猜测。
//
// 旧信封（image_url / video_url / audio_url / input_audio）在入站阶段即判定无效，
// 这里不保留任何兼容分支；历史缓存重放由 cachedToContext 直接生成清洗后的内容。

import (
	"fmt"
	"regexp"
	"strings"

	"LunarSubsystem/LunarHarness/engine/agentstatus"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/mediaobject"
	"LunarSubsystem/LunarHarness/engine/resource"
	"LunarSubsystem/LunarHarness/internal/textutil"
)

var (
	// bilibiliVideoURLPattern 聊天里出现的 B 站视频页链接（含可选协议与站点前缀，
	// 只吃 ASCII URL 字符，避免把链接后的中文标点一起替换掉）。
	bilibiliVideoURLPattern = regexp.MustCompile(`(?i)(?:https?://)?(?:www\.|m\.)?bilibili\.com/video/BV[0-9A-Za-z]{10}(?:[/?#][A-Za-z0-9\-._~:/?#\[\]@!$&'()*+,;=%]*)?`)
)

// convertBilibiliTokens 把聊天文本里的 BV 号 / B 站视频链接替换成 @V 句柄。
//
// 每个 BV 号走一次标准观看流程（拉取视频、随机看一分钟、视觉描述写回句柄），
// 替换后的句柄由月华按需读取；观看失败时保留原文，不阻断消息入上下文。
func convertBilibiliTokens(text string) string {
	if textutil.ExtractBVID(text) == "" {
		return text
	}
	agentstatus.Push(agentstatus.Watching)
	defer agentstatus.Clear(agentstatus.Watching)
	cache := make(map[string]string)
	resolve := func(token string) string {
		bvid := textutil.ExtractBVID(token)
		if bvid == "" {
			return token
		}
		if handle, seen := cache[bvid]; seen {
			if handle == "" {
				return token
			}
			return handle
		}
		result, err := bilibiliWatchHook(bvid)
		if err != nil || strings.TrimSpace(result.Handle) == "" {
			if err != nil {
				logger.Warn(lunarCoreModule, "[资源转换] 观看 B 站视频 %s 失败，保留原文: %v", bvid, err)
			}
			cache[bvid] = ""
			return token
		}
		handle := strings.TrimSpace(result.Handle)
		cache[bvid] = handle
		return handle
	}
	text = bilibiliVideoURLPattern.ReplaceAllStringFunc(text, resolve)
	return textutil.ReplaceBVID(text, resolve)
}

// bilibiliVideoPageURL 规范化视频页地址（与标准观看流程写回描述使用的 URL 一致）。
func bilibiliVideoPageURL(bvid string) string {
	return "https://www.bilibili.com/video/" + bvid
}

// bilibiliVideoWatched 判断某 BV 的视频页是否已有有效切片描述。
func bilibiliVideoWatched(bvid string) bool {
	existing, found := resource.FindByURL(bilibiliVideoPageURL(bvid))
	return found && resource.DescriptionOf(existing) != ""
}

// admitBilibiliTokens 入站即时登记 B 站视频页句柄，不触发下载与观看。
//
// 返回替换后的正文与是否仍有待观看的视频：待观看的句柄在进入模型上下文前
// 由 convertBilibiliTokens 走标准观看流程，前端先按句柄渲染「处理中」卡片。
func admitBilibiliTokens(text string) (string, bool) {
	if textutil.ExtractBVID(text) == "" {
		return text, false
	}
	pending := false
	cache := make(map[string]string)
	resolve := func(token string) string {
		bvid := textutil.ExtractBVID(token)
		if bvid == "" {
			return token
		}
		if handle, seen := cache[bvid]; seen {
			if handle == "" {
				return token
			}
			return handle
		}
		pageURL := bilibiliVideoPageURL(bvid)
		title := "哔哩哔哩视频"
		if existing, found := resource.FindByURL(pageURL); found {
			if current := strings.TrimSpace(existing.Title); current != "" && current != existing.URL {
				title = current
			}
		}
		result, err := resource.AdmitURL(resource.URLAdmitInput{
			URL:      pageURL,
			Title:    title,
			Origin:   resource.OriginChannel,
			KindHint: resource.KindVideo,
		})
		if err != nil || strings.TrimSpace(result.Handle) == "" {
			if err != nil {
				logger.Warn(lunarCoreModule, "[资源转换] B 站视频页预登记失败 %s: %v", bvid, err)
			}
			cache[bvid] = ""
			return token
		}
		if !bilibiliVideoWatched(bvid) {
			pending = true
		}
		handle := strings.TrimSpace(result.Handle)
		cache[bvid] = handle
		return handle
	}
	text = bilibiliVideoURLPattern.ReplaceAllStringFunc(text, resolve)
	text = textutil.ReplaceBVID(text, resolve)
	return text, pending
}

// admitBilibiliContentForDisplay 入站展示记录用：把正文里的 B 站视频换成句柄，
// 同时返回是否处于待观看状态；原始入队内容保持不变，进入上下文时再走观看流程。
func admitBilibiliContentForDisplay(content any) (any, bool) {
	if text, ok := content.(string); ok {
		return admitBilibiliTokens(text)
	}
	items := asItems(content)
	if len(items) == 0 {
		return content, false
	}
	out := make([]ContentItem, len(items))
	copy(out, items)
	pending := false
	for i := range out {
		if out[i].Type != ContentText {
			continue
		}
		converted, itemPending := admitBilibiliTokens(out[i].Text)
		out[i].Text = converted
		if itemPending {
			pending = true
		}
	}
	return out, pending
}

// ResourcesConversionHandle 未读上下文的统一资源预处理：返回「可直接进模型上下文」的消息副本。
func ResourcesConversionHandle(messages []PostMessage) []PostMessage {
	converted, _ := ResourcesConversionHandleWithReport(messages)
	return converted
}

// ResourcesConversionHandleWithReport 同 ResourcesConversionHandle，并返回被丢弃信封的原因。
//
// 供 HTTP 面使用：外部调用方是程序，媒体静默没进来只会让它对着看不见的图继续对话，
// 因此 /agent 会把非空原因直接变成 4xx。
func ResourcesConversionHandleWithReport(messages []PostMessage) ([]PostMessage, []string) {
	if len(messages) == 0 {
		return messages, nil
	}
	prepared := prepareInboundMessages(messages)
	converted := make([]PostMessage, len(prepared.Messages))
	for index := range prepared.Messages {
		converted[index] = convertMessageResources(prepared.Messages[index])
	}
	return converted, prepared.Reasons
}

// convertMessageResources 单条消息的内部内容项清洗
func convertMessageResources(message PostMessage) PostMessage {
	return convertMessageResourcesWithWatch(message, true)
}

// convertMessageResourcesForReplay 历史缓存重放时的清洗。
//
// 重放只恢复已有内容，不触发 B 站观看流程：否则历史里的视频链接会在每次启动时
// 重新下载视频、调用视觉理解，阻塞启动并留下临时文件。用户新发的 BV 号仍走标准观看流程。
func convertMessageResourcesForReplay(message PostMessage) PostMessage {
	return convertMessageResourcesWithWatch(message, false)
}

func convertMessageResourcesWithWatch(message PostMessage, watchBilibili bool) PostMessage {
	watchBV := watchBilibili && message.Role == RoleUser && !message.ContextOnly
	if text, ok := message.Content.(string); ok {
		if watchBV {
			message.Content = convertBilibiliTokens(text)
		}
		return message
	}
	items := asItems(message.Content)
	if len(items) == 0 {
		return message
	}
	out := make([]ContentItem, 0, len(items))
	for _, item := range items {
		if watchBV && item.Type == ContentText {
			item.Text = convertBilibiliTokens(item.Text)
		}
		out = append(out, convertResourceItem(item))
	}
	message.Content = out
	return message
}

// convertResourceItem 单项内部资源转换
func convertResourceItem(item ContentItem) ContentItem {
	switch item.Type {
	case ContentText:
		return item
	case ContentImageURL:
		if item.ImageURL == nil || strings.TrimSpace(item.ImageURL.URL) == "" {
			return ContentItem{Type: ContentText, Text: ""}
		}
		// 已带服务端句柄的图片是清洗产物：URL 指向原始资源，句柄随内容项单独携带。
		if item.ResourceHandle != "" {
			if visionSourceMissing(item.ImageURL.URL) {
				logger.Warn(lunarCoreModule, "[资源] 图片句柄 %s 的本体已被回收，本轮按读取失败处理: %s", item.ResourceHandle, item.ImageURL.URL)
				return ContentItem{Type: ContentText, Text: imageFailureText(fmt.Errorf("图片本体已被配额回收，无法查看"))}
			}
			return item
		}
		return convertImageResource(item.ImageURL)
	case ContentVideoURL:
		if item.Video == nil || strings.TrimSpace(item.Video.URL) == "" {
			return ContentItem{Type: ContentText, Text: ""}
		}
		if visionSourceMissing(item.Video.URL) {
			logger.Warn(lunarCoreModule, "[资源] 视频句柄 %s 的本体已被回收，本轮按读取失败处理: %s", item.ResourceHandle, item.Video.URL)
			return ContentItem{Type: ContentText, Text: mediaFailureText("视频", fmt.Errorf("视频本体已被配额回收，无法查看"))}
		}
		return item
	case ContentAudioHandle:
		if item.AudioHandle == nil {
			return ContentItem{Type: ContentText, Text: ""}
		}
		return ContentItem{Type: ContentText, Text: audioHandleContextText(item.AudioHandle.Handle, item.AudioHandle.Text)}
	case ContentQuote:
		return ContentItem{Type: ContentText, Text: quoteContextText(item.Quote)}
	default:
		return ContentItem{Type: ContentText, Text: ""}
	}
}

// convertImageResource 内部 image_url 只承载静态图：无句柄时落盘登记并生成原始资源引用。
func convertImageResource(payload *URLPayload) ContentItem {
	source := resource.UpgradeCDNScheme(payload.URL)
	name := imageNameFor(source, resource.KindImage, payload.MIME)
	admitted, admitErr := admitImageSource(source, name, resource.KindImage)
	if admitted == nil || admitted.Handle == "" || admitted.BlobPath == "" {
		if admitted != nil && admitted.Handle != "" {
			forgetResourceSource(admitted.Handle)
		}
		return ContentItem{Type: ContentText, Text: imageFailureText(admitErr)}
	}
	if err := resource.VerifyStored(resource.KindImage, resource.AbsPathOfBlob(admitted.BlobPath), payload.MIME); err != nil {
		if !admitted.Deduped {
			_ = resource.Delete(admitted.Handle)
		}
		return ContentItem{Type: ContentText, Text: imageFailureText(err)}
	}
	return ContentItem{
		Type:           ContentImageURL,
		ImageURL:       &URLPayload{URL: visionReference(admitted.Handle, admitted.BlobPath)},
		ResourceHandle: admitted.Handle,
	}
}

// mediaFailureText 媒体读取失败的模型可见说明：标注媒体种类并带上真实原因
func mediaFailureText(label string, err error) string {
	reason := "资源未能读取"
	if err != nil && strings.TrimSpace(err.Error()) != "" {
		reason = strings.TrimSpace(err.Error())
	}
	return "（" + label + "读取失败：" + textutil.TruncateRunes(reason, 200) + "）"
}

func imageFailureText(err error) string {
	return mediaFailureText("图片", err)
}

// urlHandleText 链接按显式声明登记句柄；kindHint 由调用方给出
func urlHandleText(source, kindHint, origin string) string {
	raw := strings.TrimSpace(source)
	if raw == "" {
		return ""
	}
	result, err := resource.AdmitURL(resource.URLAdmitInput{
		URL:      raw,
		Origin:   origin,
		KindHint: kindHint,
	})
	if err != nil {
		logger.Warn(lunarCoreModule, "[资源转换] 链接入库失败: %v", err)
		return unavailableLinkText
	}
	if result.Handle == "" {
		return unavailableLinkText
	}
	return result.Handle
}

// videoHandleText 视频 → @V 句柄。
//
// 平台页面（发送侧声明 web_video，共享域名表核对）只登记远程句柄；
// 其余来源按声明类型下载落盘。这里不比对域名或扩展名猜测类型。
func videoHandleText(source, origin string, replay bool) string {
	raw := strings.TrimSpace(source)
	if raw == "" {
		return ""
	}
	if mediaobject.IsVideoPlatformURL(raw) {
		return urlHandleText(raw, resource.KindVideo, origin)
	}
	if replay {
		return urlHandleText(raw, resource.KindVideo, origin)
	}
	name := mediaName(raw, ".mp4")
	admitted := admitMedia(raw, name, origin, resource.KindVideo)
	if admitted == nil || admitted.Handle == "" {
		logger.Warn(lunarCoreModule, "[资源转换] 视频落盘失败: %s", resource.ShortURLForLog(raw))
		return urlHandleText(raw, resource.KindVideo, origin)
	}
	if err := resource.VerifyStored(resource.KindVideo, resource.AbsPathOfBlob(admitted.BlobPath), ""); err != nil {
		if !admitted.Deduped {
			_ = resource.Delete(admitted.Handle)
		}
		logger.Warn(lunarCoreModule, "[资源转换] 视频声明校验失败: %v", err)
		return urlHandleText(raw, resource.KindVideo, origin)
	}
	return admitted.Handle
}

// audioHandleText 音频 → 落盘 multimedia + 转写文本 + @A 句柄
func audioHandleText(source, name, origin string) string {
	if strings.TrimSpace(source) == "" {
		return ""
	}
	handle, text, err := resource.IngestAudio(source, name, origin)
	if err != nil || handle == "" {
		if text != "" {
			return text
		}
		return name
	}
	return audioHandleContextText(handle, text)
}

// quoteContextText 引用消息 → 模型可见的引用文本。
// 被引用消息若包含音频，则按音频句柄读取转写描述（音频句柄的唯一取用时机）。
func quoteContextText(quote *QuotePayload) string {
	if quote == nil || len(quote.Messages) == 0 {
		return ""
	}
	var builder strings.Builder
	builder.WriteString("[引用消息]")
	for index, message := range quote.Messages {
		builder.WriteString("\n")
		builder.WriteString(fmt.Sprintf("[%d] ", index+1))
		sender := strings.TrimSpace(message.Sender)
		if sender == "" {
			if message.Role == RoleAssistant {
				sender = "月华"
			} else {
				sender = "用户"
			}
		}
		builder.WriteString(sender)
		builder.WriteString("：")
		content := strings.TrimSpace(message.Content)
		if handle := strings.TrimSpace(message.AudioHandle); handle != "" {
			description := audioHandleContextText(handle, message.Text)
			content = strings.TrimSpace(content + " " + description)
		} else if content == "" && strings.TrimSpace(message.Text) != "" {
			content = strings.TrimSpace(message.Text)
		}
		if content == "" {
			content = "（无可读文本）"
		}
		builder.WriteString(content)
	}
	return builder.String()
}
