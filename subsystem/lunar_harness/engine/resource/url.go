package resource

// url.go 外部链接（网页 / 视频 / 动图）的 URL 主表登记
//
// 规则：
//   - 链接进入系统时只做登记与句柄化，不在接入阶段解析内容；
//   - 描述统一存入 url_master.parse_text，写入只经 description.go 的 SetDescription；
//   - B 站句柄指向完整页面 URL（不使用分片地址、不用 BV 号做主键）；
//   - 同一规范化 URL 复用同一句柄，数据库唯一索引兜底。

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/internal/textutil"
)

// RememberWebPage 登记一条检索访问记录（不建句柄，仅写 URL 主表）
//
// WebSearch 的「近期已访问」与页面摘要共用同一张 URL 主表，
// 因此检索详情页不会额外占用句柄，但统一描述仍可被 fetch_resources 命中。
func RememberWebPage(rawURL, title, summary string) error {
	if err := EnsureReady(); err != nil {
		return err
	}
	norm := NormalizeURL(rawURL)
	if norm == "" {
		return nil
	}
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return nil
	}
	// B 站链接的描述只能由标准观看流程（随机一分钟切片描述）写入，检索摘要不得覆盖
	if BilibiliBvid(norm) != "" {
		_, _ = AdmitURL(URLAdmitInput{URL: norm, Title: title, Origin: "web-search"})
		return nil
	}
	// 已绑定句柄且已有有效描述：保持唯一绑定，不覆盖
	if existing, found := archiveDB.FindResourceByURL(norm); found &&
		existing.Handle != "" && HasDescription(existing) {
		return nil
	}
	res := &Resource{
		Kind:   KindURL,
		URL:    norm,
		Name:   textutil.FirstNonEmpty(title, norm),
		Title:  textutil.FirstNonEmpty(title, norm),
		Origin: "web-search",
		Retain: RetainSoft,
		State:  StateActive,
	}
	if err := archiveDB.upsertURLRecord(res); err != nil {
		return err
	}
	if res.ID <= 0 {
		if existing, found := archiveDB.FindResourceByURL(norm); found {
			res.ID = existing.ID
		}
	}
	if res.ID <= 0 {
		return fmt.Errorf("登记页面记录失败: %s", norm)
	}
	return archiveDB.UpdateResourceDescription(res.ID, textutil.CutRunes(summary, DescriptionMaxRunes), DescriptionSourceSearch)
}

// WebPageFresh 判断某 URL 的解析文本是否在 TTL 内（供「近期已访问」过滤）
//
// ttl <= 0 时回落到网页档默认有效期；判定统一委托 parseTextFreshWithin，
// 与其他调用点共用同一份实现。
func WebPageFresh(rawURL string, ttl time.Duration) bool {
	if EnsureReady() != nil {
		return false
	}
	res, found := archiveDB.FindResourceByURL(rawURL)
	if !found {
		return false
	}
	if ttl <= 0 {
		ttl = WebParseTTL
	}
	return parseTextFreshWithin(res, ttl)
}

// BilibiliBvid 从链接或文本中提取 BV 号（无则空串）；规则唯一实现在 internal/textutil。
func BilibiliBvid(source string) string {
	return textutil.ExtractBVID(strings.TrimSpace(source))
}

// AdmitURL 登记链接资源并返回句柄；同一地址复用既有句柄
func AdmitURL(in URLAdmitInput) (AdmitResult, error) {
	if err := EnsureReady(); err != nil {
		return AdmitResult{}, err
	}
	rawURL := NormalizeURL(in.URL)
	if rawURL == "" {
		return AdmitResult{}, fmt.Errorf("链接地址不能为空")
	}
	origin := strings.TrimSpace(in.Origin)
	if origin == "" {
		origin = OriginChannel
	}
	title := strings.TrimSpace(in.Title)

	if existing, found := archiveDB.FindResourceByURL(rawURL); found {
		archiveDB.TouchResource(existing.ID)
		newTitle := textutil.FirstNonEmpty(title, existing.Title)
		if newTitle != existing.Title {
			if err := archiveDB.UpdateResourceTitle(existing.ID, newTitle); err != nil {
				logger.Warn("FileManager", "更新链接标题失败(%s): %v", rawURL, err)
			}
			existing.Title = newTitle
		}
		if existing.Handle != "" {
			return admitResultOf(existing, true), nil
		}
	}
	kind := URLKind(rawURL, in.KindHint)
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = textutil.FirstNonEmpty(title, rawURL)
	}
	res := &Resource{
		Kind:       kind,
		URL:        rawURL,
		BlobPath:   RelFromURL(rawURL),
		Name:       name,
		MIME:       linkMIME(kind),
		Title:      textutil.FirstNonEmpty(title, name),
		ParseState: ParseNone,
		Origin:     origin,
		Retain:     DefaultRetain(origin),
		State:      StateActive,
		CreatedAt:  time.Now().Unix(),
		UsedAt:     time.Now().Unix(),
	}
	if err := archiveDB.InsertResource(res); err != nil {
		return AdmitResult{}, err
	}
	return admitResultOf(*res, false), nil
}

// linkMIME 链接资源的 MIME 标记
func linkMIME(kind string) string {
	switch kind {
	case KindVideo:
		return "text/uri-list"
	case KindAnimated:
		return "text/uri-list"
	case KindAudio:
		return "text/uri-list"
	}
	return URLMIME
}

// URLSummaryOf 读取已登记链接的有效描述（未登记、未解析或过期返回空串）
func URLSummaryOf(rawURL string) string {
	return ParseTextOf(rawURL)
}

// ParseTextOf 读取某 URL 的有效描述（统一走 DescriptionOf 判定）
func ParseTextOf(rawURL string) string {
	if EnsureReady() != nil {
		return ""
	}
	existing, found := archiveDB.FindResourceByURL(rawURL)
	if !found {
		return ""
	}
	return DescriptionOf(existing)
}

// LookupURLCache 按地址查有效描述与标题（过期/未解析时只返回标题）
func LookupURLCache(rawURL string) (summary, title string) {
	if EnsureReady() != nil {
		return "", ""
	}
	res, found := archiveDB.FindResourceByURL(rawURL)
	if !found {
		return "", ""
	}
	summary = DescriptionOf(res)
	return summary, strings.TrimSpace(res.Title)
}

// URLLabel 链接的展示名：站点域名（解析失败时用中性词）
func URLLabel(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || strings.TrimSpace(parsed.Host) == "" {
		return "链接"
	}
	return parsed.Host
}

// UpgradeCDNScheme 把名单内的腾讯图床直链升级为 https；其它地址原样返回
func UpgradeCDNScheme(raw string) string {
	trimmed := strings.TrimSpace(raw)
	lower := strings.ToLower(trimmed)
	if !strings.HasPrefix(lower, "http://") {
		return trimmed
	}
	host := lower[len("http://"):]
	if cut := strings.IndexAny(host, "/?#"); cut >= 0 {
		host = host[:cut]
	}
	if slices.Contains(qqCDNHosts, host) {
		return "https://" + trimmed[len("http://"):]
	}
	return trimmed
}

// ShortURLForLog 日志用的地址摘要：去掉查询串并截断长度
func ShortURLForLog(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if cut := strings.IndexAny(trimmed, "?#"); cut >= 0 {
		trimmed = trimmed[:cut]
	}
	if runes := []rune(trimmed); len(runes) > 512 {
		return string(runes[:512]) + "…"
	}
	return trimmed
}

// formatURLContent 链接的取回文本：地址 + 站点 + 标题 + 统一描述
func formatURLContent(res Resource) string {
	var builder strings.Builder
	builder.WriteString("地址: ")
	builder.WriteString(strings.TrimSpace(res.URL))
	if IsLocalURL(res.URL) {
		builder.WriteString("\n本地: ")
		builder.WriteString(res.URL)
	} else {
		builder.WriteString("\n站点: ")
		builder.WriteString(URLLabel(res.URL))
	}
	if title := strings.TrimSpace(res.Title); title != "" && title != res.URL {
		builder.WriteString("\n标题: ")
		builder.WriteString(title)
	}
	// 统一读取口径：过期、失败或未解析都不回吐旧内容，只说明当前状态
	if summary := DescriptionOf(res); summary != "" {
		builder.WriteString("\n解析: ")
		builder.WriteString(summary)
	} else if res.ParseState == ParseFailed {
		builder.WriteString("\n解析: （上次解析失败，需要重新获取）")
	} else if strings.TrimSpace(res.ParseText) != "" {
		builder.WriteString("\n解析: （之前的解析已过期，需要重新获取）")
	} else {
		builder.WriteString("\n解析: （这条链接还没有读到内容）")
	}
	return builder.String()
}
