package resourcehub

// render.go 单个句柄 / 路径的取回与解读（统一描述调度中心）。
//
// 顺序严格遵循规范：无定向问题时有效描述直接返回；否则按类型分流到
// 视觉描述 / 音频转写 / 网页现场读取 / 归档解析 / 文档原文。
//
// 描述生命周期只在这里与 Watch 调用方收口：
//   - 读取统一走 resource.DescriptionOf（状态与 TTL 的判定只在资源层）；
//   - 生成成功后经 persistDescription 写回一次，并声明生产者来源；
//   - 定向问题（ask 非空）绕过缓存读取且绝不写回，避免污染资源描述；
//   - 失败/占位文案不入库；同一内容哈希的跨副本复用在这里完成。
//
// 所有跨包能力都经 Hooks 注入，engine 不 import 任何 agents 包。

import (
	"errors"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/mediaobject"
	"LunarSubsystem/LunarHarness/engine/resource"
)

func videoDescriptionText(entry resource.Resource) string {
	return strings.TrimSpace(resource.DescriptionOf(entry))
}

// RenderHandle 读取单个句柄或文件名 / 路径，返回模型可见的资源块。
//
// 输入不是句柄时，先经统一定位器解析并登记为句柄，再走同一套渲染逻辑。
// 返回块文本、实际句柄与错误；错误发生时调用方可把它归入「无法取回」列表。
func RenderHandle(input, ask string) (string, string, error) {
	ask = strings.TrimSpace(ask)
	handle := parseHandleText(input)
	if handle == "" {
		match, err := ResolveToHandle(input, nil)
		if err != nil {
			return "", "", err
		}
		handle = match.Handle
	}
	entry, found := resource.Lookup(handle)
	if !found {
		return "", handle, fmt.Errorf("%s %s", handle, handleInvalidNotice)
	}
	normalized := entry.Handle
	if normalized == "" {
		normalized = handle
	}
	if entry.State == resource.StateLost {
		// 实体已回收但保留了描述：句柄仍然有效，按描述降级返回。
		// 回收/缺失的处置口径由 engine/resource 统一给出，这里不再重复判定。
		if text := strings.TrimSpace(resource.ParseTextOfResource(normalized)); text != "" {
			return resourceBlockHeader(normalized, entry) + text, normalized, nil
		}
		_ = resource.Delete(normalized)
		return resourceBlockHeader(normalized, entry) + lostFileNotice, normalized, nil
	}
	hooks := currentHooks()
	// 压缩包 / GGUF 等归档类实体：不按文本取回，交给归档解析
	if hooks.IsArchiveExt != nil && hooks.IsArchiveExt(entryExt(entry)) {
		return archiveBlock(normalized, entry, ask, hooks), normalized, nil
	}
	// 统一描述优先（文件类直接读原文，不在此短路）；
	// 定向问题绕过既有描述，过期文本视为未命中并走重新生成覆盖旧文本
	if entry.Kind != resource.KindDocument && ask == "" {
		if desc := resource.DescriptionOf(entry); desc != "" {
			return resourceBlockHeader(normalized, entry) + desc, normalized, nil
		}
	}
	switch entry.Kind {
	case resource.KindImage, resource.KindAnimated:
		return imageBlock(normalized, entry, ask, hooks), normalized, nil
	case resource.KindAudio:
		return audioBlock(normalized, entry), normalized, nil
	case resource.KindVideo:
		return videoBlock(normalized, entry, ask, hooks), normalized, nil
	case resource.KindURL:
		return webBlock(normalized, entry, ask, hooks), normalized, nil
	default:
		return documentBlock(normalized, entry, ask, hooks), normalized, nil
	}
}

// imageBlock 图片 / 动图：本地已有副本直接解读；远程直链先下载再解读。
//
// 远程直链下载后以落盘副本为内容主体（缓存与描述写回都归它），
// 返回块仍沿用调用方传入的句柄，保证同一次查询的身份稳定。
func imageBlock(handle string, entry resource.Resource, ask string, hooks Hooks) string {
	mediaHandle, subject := handle, entry
	// 远程句柄落盘过一次后已回填内容指纹：直接复用同内容副本的既有描述，避免重复下载
	if ask == "" && entry.ContentHash != "" {
		if desc, _ := resource.ParsedDescriptionByHash(entry.Kind, entry.ContentHash); desc != "" {
			return resourceBlockHeader(handle, entry) + desc
		}
	}
	if entry.BlobPath == "" && resource.IsRemoteURL(entry.URL) {
		if admitted := admitMedia(entry.URL, mediaName(entry.URL, ".gif"), entry.Origin, entry.Kind); admitted != nil && admitted.Handle != "" {
			if local, ok := resource.Lookup(admitted.Handle); ok {
				mediaHandle, subject = admitted.Handle, local
				linkContentFingerprint(entry, subject)
			}
		}
	}
	// 内容主体已有描述（例如远程句柄二次渲染时副本已生成过）：直接复用
	if ask == "" {
		if desc := resource.DescriptionOf(subject); desc != "" {
			return resourceBlockHeader(handle, entry) + desc
		}
		if subject.ContentHash != "" {
			if text, source := resource.ParsedDescriptionByHash(subject.Kind, subject.ContentHash); text != "" {
				persistDescription(subject, text, source)
				return resourceBlockHeader(handle, entry) + text
			}
		}
	}
	desc := ""
	if hooks.DescribeMedia != nil {
		desc = hooks.DescribeMedia(mediaHandle, ask)
	}
	desc = strings.TrimSpace(desc)
	if desc == "" {
		if _, ok := resource.Lookup(mediaHandle); !ok {
			return resourceBlockHeader(handle, entry) + lostFileNotice
		}
		return resourceBlockHeader(handle, entry) + "（暂无描述，且本体不可直接解读）"
	}
	if ask == "" {
		source := resource.DescriptionSourceVisionImage
		if subject.Kind == resource.KindAnimated {
			source = resource.DescriptionSourceVisionAnimated
		}
		persistDescription(subject, desc, source)
	}
	return resourceBlockHeader(handle, entry) + desc
}

// audioBlock 音频：读取接入阶段写入的转写描述（无实体音频可解码）
func audioBlock(handle string, entry resource.Resource) string {
	text := resource.DescriptionOf(entry)
	if text == "" {
		text = resource.ASRFallbackText
	}
	return resourceBlockHeader(handle, entry) + text
}

// videoBlock 视频：平台页面（无本地副本）直接读取已写入的切片描述；有副本走视觉理解管线。
//
// 远程视频下载落盘后以本地副本为内容主体（缓存与描述写回归它），
// 同一视频不会在页面句柄与本地副本句柄上各自保存一份描述。
func videoBlock(handle string, entry resource.Resource, ask string, hooks Hooks) string {
	rawURL := entry.URL
	if strings.TrimSpace(entry.BlobPath) == "" && mediaobject.IsVideoPlatformURL(rawURL) {
		desc := videoDescriptionText(entry)
		if desc == "" {
			return resourceBlockHeader(handle, entry) + "（视频暂无可用描述）"
		}
		return resourceBlockHeader(handle, entry) + desc
	}
	source := rawURL
	subject := entry
	// 远程句柄落盘过一次后已回填内容指纹：直接复用同内容副本的既有描述，避免重复下载
	if ask == "" && entry.ContentHash != "" {
		if desc, _ := resource.ParsedDescriptionByHash(entry.Kind, entry.ContentHash); desc != "" {
			return resourceBlockHeader(handle, entry) + desc
		}
	}
	if !resource.IsLocalURL(rawURL) {
		admitted := admitMedia(rawURL, mediaName(rawURL, ".mp4"), entry.Origin, entry.Kind)
		if admitted == nil || admitted.Handle == "" {
			return resourceBlockHeader(handle, entry) + "视频读取失败：本地副本未能下载落盘"
		}
		source = admitted.URL
		if local, ok := resource.Lookup(admitted.Handle); ok {
			subject = local
			linkContentFingerprint(entry, subject)
		}
	}
	if ask == "" {
		if desc := resource.DescriptionOf(subject); desc != "" {
			return resourceBlockHeader(handle, entry) + desc
		}
		if subject.ContentHash != "" {
			if text, source := resource.ParsedDescriptionByHash(subject.Kind, subject.ContentHash); text != "" {
				persistDescription(subject, text, source)
				return resourceBlockHeader(handle, entry) + text
			}
		}
	}
	desc, err := describeVideo(source, ask, hooks)
	if err != nil {
		return resourceBlockHeader(handle, entry) + "视频读取失败：" + err.Error()
	}
	desc = strings.TrimSpace(desc)
	if desc == "" {
		return resourceBlockHeader(handle, entry) + "（视频暂无可用描述）"
	}
	if ask == "" {
		persistDescription(subject, desc, resource.DescriptionSourceVisionVideo)
	}
	return resourceBlockHeader(handle, entry) + desc
}

// webBlock 网页：U 句柄现场读取；视频平台页面在接入时已声明为 web_video 并登记为 V。
func webBlock(handle string, entry resource.Resource, ask string, hooks Hooks) string {
	rawURL := entry.URL
	if hooks.ReadPage == nil {
		return resourceBlockHeader(handle, entry) + "（当前没有可用的网页读取能力）"
	}
	title, summary, err := hooks.ReadPage(rawURL, ask)
	if err != nil {
		return resourceBlockHeader(handle, entry) + "这个链接现在打不开：" + err.Error()
	}
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return resourceBlockHeader(handle, entry) + "（这个链接没有读取出可用内容）"
	}
	if ask == "" {
		persistDescription(entry, summary, resource.DescriptionSourceWeb)
	}
	if strings.TrimSpace(title) != "" {
		_, _ = resource.AdmitURL(resource.URLAdmitInput{URL: rawURL, Title: title, Origin: entry.Origin, KindHint: resource.KindURL})
	}
	return resourceBlockHeader(handle, entry) + summary
}

// linkContentFingerprint 把落盘副本的内容指纹回填到远程源记录，供后续同内容描述复用。
//
// 只在源记录尚无指纹、且确实切换到本地副本时回填；描述本身仍只保存在本地副本，
// 不向源记录复制第二份描述正文。
func linkContentFingerprint(entry, subject resource.Resource) {
	if entry.ID <= 0 || subject.ID <= 0 || entry.ID == subject.ID {
		return
	}
	if entry.ContentHash != "" || subject.ContentHash == "" {
		return
	}
	if err := resource.SetResourceContentHash(entry.ID, subject.ContentHash); err != nil {
		logger.Warn("FileManager", "回填资源 %s 内容指纹失败: %v", entry.Handle, err)
	}
}

// persistDescription 统一描述写回落点：成功生成的描述按资源 ID 写入一次。
//
// 空文本（占位/失败文案）与无 ID 的临时资源不写；写入失败只告警不阻断渲染。
func persistDescription(entry resource.Resource, text, source string) {
	text = strings.TrimSpace(text)
	if text == "" || entry.ID <= 0 {
		return
	}
	if err := resource.SetDescription(entry.ID, text, source); err != nil {
		logger.Warn("FileManager", "写入资源 %s 描述失败: %v", entry.Handle, err)
	}
}

// documentBlock 文件：按单次上下文预算分段取回原文，并在片段末尾给出续读锚点；带 ask 时交给文献解析智能体探查
func documentBlock(handle string, entry resource.Resource, ask string, hooks Hooks) string {
	if ask != "" {
		answer := ""
		if hooks.InspectText != nil {
			answer = hooks.InspectText(handle, ask)
		}
		if answer == "" {
			return resourceBlockHeader(handle, entry) + "探查失败：文献解析没有给出答复，可去掉 ask 直接取原文"
		}
		return resourceBlockHeader(handle, entry) + answer
	}
	result, err := resource.Read(handle, documentReadBytes)
	if err != nil {
		return resourceBlockHeader(handle, entry) + "取回失败：" + err.Error()
	}
	if result.Lost {
		// 与 StateLost 同一口径：有描述就降级返回描述，无描述才回收句柄。
		if strings.TrimSpace(result.Content) != "" {
			return resourceBlockHeader(handle, entry) + result.Content
		}
		_ = resource.Delete(handle)
		return resourceBlockHeader(handle, entry) + lostFileNotice
	}
	rangeNote := ""
	if result.LineStart > 0 && result.LineEnd > 0 {
		rangeNote = fmt.Sprintf("｜第 %d-%d 行", result.LineStart, result.LineEnd)
	}
	sectionNote := ""
	if result.SectionTitle != "" {
		sectionNote = "｜" + result.SectionTitle
	}
	continuation := ""
	if result.Truncated {
		continuation = "\n" + continuationHint(handle, result)
	}
	return fmt.Sprintf("【%s%s%s｜共 %d 行】\n%s%s", handle, sectionNote, rangeNote, result.TotalLines, result.Content, continuation)
}

// continuationHint 本次片段未覆盖全文时给出可执行的续读指引：明确本次实际返回的区间与下一页行锚点，
// 避免模型以为已拿到全文而反复用同一参数重取。
func continuationHint(handle string, result resource.ReadResult) string {
	if result.TotalLines > 0 && result.LineEnd >= result.TotalLines {
		return fmt.Sprintf("（本次返回第 %d-%d 行，共 %d 行；已到末尾）",
			result.LineStart, result.LineEnd, result.TotalLines)
	}
	base := handle
	if parsed, ok := resource.ParseHandle(handle); ok {
		base = parsed.Text()
	}
	nextStart := result.LineEnd + 1
	nextEnd := nextStart + documentChunkLines - 1
	if result.TotalLines > 0 && nextEnd > result.TotalLines {
		nextEnd = result.TotalLines
	}
	return fmt.Sprintf("（本次只返回第 %d-%d 行，共 %d 行；继续读取请用 %s|L%d-%d，不要用 handle/path 从头重取）",
		result.LineStart, result.LineEnd, result.TotalLines, base, nextStart, nextEnd)
}

// archiveBlock 压缩包 / GGUF：交给归档解析智能体做确定性解析
func archiveBlock(handle string, entry resource.Resource, ask string, hooks Hooks) string {
	if strings.TrimSpace(entry.BlobPath) == "" {
		return resourceBlockHeader(handle, entry) + "（该归档实体没有可读取的本地副本）"
	}
	if hooks.InspectArchive == nil {
		return resourceBlockHeader(handle, entry) + "（当前没有可用的归档解析能力）"
	}
	text, err := hooks.InspectArchive(entry.BlobPath, ask)
	if err != nil {
		return resourceBlockHeader(handle, entry) + "解析失败：" + err.Error()
	}
	return resourceBlockHeader(handle, entry) + text
}

// describeVideo 调用注入的视频描述能力
func describeVideo(rawURL, ask string, hooks Hooks) (string, error) {
	if hooks.DescribeVideo == nil {
		return "", errors.New("当前没有可用的视频解读能力")
	}
	return hooks.DescribeVideo(rawURL, ask)
}

// admitMedia 把媒体收进资源目录（失败时静默返回 nil，由调用方降级）
func admitMedia(source, name, origin, kindHint string) *resource.AdmitResult {
	if source == "" {
		return nil
	}
	lower := strings.ToLower(source)
	sourceKind := resource.SourceKindPath
	if strings.HasPrefix(lower, "data:") {
		sourceKind = resource.SourceKindData
	} else if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		sourceKind = resource.SourceKindURL
	}
	result, err := resource.Admit(resource.AdmitInput{
		SourceKind: sourceKind,
		Source:     source,
		Name:       name,
		KindHint:   kindHint,
		Origin:     origin,
	})
	if err != nil {
		return nil
	}
	return &result
}

// resourceBlockHeader 统一的资源块标题
func resourceBlockHeader(handle string, entry resource.Resource) string {
	kind := ""
	if parsed, ok := resource.ParseHandle(handle); ok {
		kind = parsed.Kind
	}
	title := strings.TrimSpace(entry.Title)
	if title == "" {
		title = strings.TrimSpace(entry.Name)
	}
	if title == "" {
		title = handle
	}
	return "【" + handle + "｜" + resource.KindLabel(kind) + "｜" + title + "】\n"
}
