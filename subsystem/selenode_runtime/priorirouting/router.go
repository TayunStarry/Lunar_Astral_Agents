package priorirouting

// router.go PR08v2 重置版能力路由：
//   - 内置正则匹配表：type="auto" 的一级快速判定；
//   - route 模块（adapter.route + tool.ngram）：二级针对性推理；
//   - 仍无法识别或置信度低于阈值：返回标准 JSON 错误，绝不猜测能力。
//
// 注意：该表只识别本模型保留的五项能力（asr / embed / abstract / spleeter / reverse）。
// 天气查询、网页搜索等业务判定属于宿主层，模型侧不包含任何相关规则。

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"regexp"
	"sort"
	"strings"
)

// RegexTableVersion 内置正则匹配表版本（同步写入 GGUF 元数据）。
const RegexTableVersion = "pr08v2-reset-regex-v2"

// DefaultRouteConfidenceThreshold route 模块可接受的最低置信度。
const DefaultRouteConfidenceThreshold = 0.70

// capabilityRouteSystemPrompt 必须与训练侧 route LoRA 的系统提示词完全一致。
const capabilityRouteSystemPrompt = "你是能力路由器。将用户请求分类为以下五项能力之一：" +
	"asr（语音转文字）、embed（文本或图片向量化）、abstract（长文摘要/概括）、spleeter（人声提取/分离）、reverse（嵌入向量反向理解/从向量生成整体印象）。" +
	"只输出一个 JSON 对象：{\"type\":\"asr|embed|abstract|spleeter|reverse\",\"confidence\":0.0,\"reason\":\"简短理由\"}；" +
	"无法判断时 type 输出 unknown、confidence 输出 0。"

// RegexRule 正则匹配表中的一条标准化规则。
type RegexRule struct {
	ID          string     `json:"id"`
	Capability  Capability `json:"capability"`
	Pattern     string     `json:"pattern"`
	Priority    int        `json:"priority"`
	Description string     `json:"description,omitempty"`
}

// regexRuleSpecs 有序正则匹配表：数值越大优先级越高，同优先级按表内顺序。
var regexRuleSpecs = []RegexRule{
	{
		ID: "spleeter_zh_extract", Capability: CapSpleeter, Priority: 100,
		Pattern:     `(?i)(人声|伴奏|音轨).{0,10}(提取|分离|去除|剥离|分轨|独立)|(?:提取|分离|去除|剥离|拆出).{0,10}(人声|伴奏|音轨)`,
		Description: "中文人声/伴奏提取或分离请求",
	},
	{
		ID: "spleeter_en", Capability: CapSpleeter, Priority: 100,
		Pattern:     `(?i)vocal[\s_-]*separat|separate\s+(?:the\s+)?vocals?|\bspleeter\b|\bkaraoke\s*(?:track|mode)?\b`,
		Description: "英文人声分离请求",
	},
	{
		ID: "asr_zh", Capability: CapASR, Priority: 90,
		Pattern:     `(?i)(语音|音频|录音|声音|会议记录|通话|歌曲|视频|播客).{0,12}(转写|转文字|转成文字|识别|听写|转录|字幕|文本)|(?:转写|识别|听写|转录|提取字幕).{0,10}(语音|音频|录音|声音|内容|字幕)`,
		Description: "中文语音/音频转写请求",
	},
	{
		ID: "asr_en", Capability: CapASR, Priority: 90,
		Pattern:     `(?i)speech[\s-]*to[\s-]*text|\btranscri(?:be|ption|pt)\b|\basr\b`,
		Description: "英文语音转写请求",
	},
	{
		ID: "reverse_en", Capability: CapReverse, Priority: 95,
		Pattern:     `(?i)reverse[\s_-]*impression|impression\s+from\s+(?:an?\s+)?embedding|embedding.{0,12}(?:to|into).{0,8}impression|global\s+impression.{0,12}(?:vector|embedding)`,
		Description: "英文嵌入向量反向理解/整体印象请求",
	},
	{
		ID: "reverse_zh", Capability: CapReverse, Priority: 95,
		Pattern:     `(?i)反向理解|逆向量|(?:根据|从|基于|由).{0,12}(?:嵌入向量|向量|embedding).{0,12}(?:印象|主题|内容|在讲什么|说的是什么)|(?:嵌入向量|向量|embedding).{0,12}(?:反向|还原|解读|推断|对应.{0,8}(?:内容|主题|印象))|(?:整体|全局)印象.{0,8}(?:生成|还原|解读)`,
		Description: "中文嵌入向量反向理解/整体印象请求",
	},
	{
		ID: "embed_zh_obj", Capability: CapEmbed, Priority: 80,
		Pattern:     `(?i)(文本|文字|句子|段落|图片|图像|照片|语义|内容|这句话).{0,8}(向量化|向量表示|特征向量|语义向量|嵌入向量|嵌入|embedding)`,
		Description: "中文对象 + 向量化请求",
	},
	{
		ID: "embed_zh_action", Capability: CapEmbed, Priority: 80,
		Pattern:     `(?i)(?:向量化|计算|生成|获取|提取|编码|做).{0,10}(向量|嵌入|embedding)|(?:转为|转成|变成).{0,6}向量`,
		Description: "中文向量化动作请求",
	},
	{
		ID: "embed_en", Capability: CapEmbed, Priority: 80,
		Pattern:     `(?i)text[\s_-]*embedding|image[\s_-]*embedding|vision[\s_-]*embedding|\bembed(?:ding)?s?\b`,
		Description: "英文向量/嵌入请求",
	},
	{
		ID: "abstract_zh", Capability: CapAbstract, Priority: 70,
		Pattern:     `(?i)(摘要|总结|概括|提炼|归纳|浓缩|大纲)|(?:压缩|缩短).{0,8}(长文|文章|文本|内容|文档)|长文.{0,6}(摘要|总结|概括|压缩)`,
		Description: "中文摘要/概括请求",
	},
	{
		ID: "abstract_en", Capability: CapAbstract, Priority: 70,
		Pattern:     `(?i)summari[sz]e|\bsummary\b|abstract\s+(?:this|the|text|article|document)|\bgist\b|\btl;?dr\b`,
		Description: "英文摘要/概括请求",
	},
}

type compiledRegexRule struct {
	spec RegexRule
	re   *regexp.Regexp
}

var builtinRegexRules = compileRegexRules(regexRuleSpecs)

func compileRegexRules(specs []RegexRule) []compiledRegexRule {
	out := make([]compiledRegexRule, 0, len(specs))
	for _, spec := range specs {
		out = append(out, compiledRegexRule{spec: spec, re: regexp.MustCompile(spec.Pattern)})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].spec.Priority == out[j].spec.Priority {
			return i < j
		}
		return out[i].spec.Priority > out[j].spec.Priority
	})
	return out
}

// RegexTable 返回内置正则匹配表的拷贝（用于文档、审计与打包元数据）。
func RegexTable() []RegexRule {
	out := make([]RegexRule, len(regexRuleSpecs))
	copy(out, regexRuleSpecs)
	return out
}

// MatchRegexRule 执行一级快速判定：返回最高优先级的命中规则。
func MatchRegexRule(text string) (RegexRule, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return RegexRule{}, false
	}
	for _, rule := range builtinRegexRules {
		if rule.re.MatchString(text) {
			return rule.spec, true
		}
	}
	return RegexRule{}, false
}

// ExtractRouteJSON 从模型输出中取第一个完整 JSON 对象（括号配平、感知字符串转义）。
func ExtractRouteJSON(text string) string {
	l := strings.Index(text, "{")
	if l < 0 {
		return text
	}
	depth := 0
	inString := false
	escaped := false
	for i := l; i < len(text); i++ {
		c := text[i]
		if inString {
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return text[l : i+1]
			}
		}
	}
	return text
}

type routeDecision struct {
	Tier        string
	Confidence  float64
	MatchedRule string
	Threshold   float64
	Reason      string
}

// routingText 收集 auto 路由文本：params.route_text / hint / instruction / query
// 优先，其次 input.prompt / input.text。
func routingText(req InvokeRequest) string {
	var parts []string
	if len(req.Params) > 0 {
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(req.Params, &raw); err == nil {
			for _, key := range []string{"route_text", "hint", "instruction", "query"} {
				if v, ok := raw[key]; ok {
					var s string
					if json.Unmarshal(v, &s) == nil && strings.TrimSpace(s) != "" {
						parts = append(parts, strings.TrimSpace(s))
					}
				}
			}
		}
	}
	for _, s := range []string{req.Input.Prompt, req.Input.Text} {
		if strings.TrimSpace(s) != "" {
			parts = append(parts, strings.TrimSpace(s))
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

// sanitizeAutoParams 在 auto 解析出能力之后，移除仅用于一级/二级路由判定的
// 路由文本字段，避免它们被目标能力严格的 params 校验拒绝。
//   - route_text / hint 永远只属于 auto 路由信号；
//   - instruction / query 仅 abstract 自身接受；其他能力只把它们当路由信号剥离。
//
// 其他未知字段不会被剥离，仍由目标能力按统一协议返回 ERR_INVALID_REQUEST。
func sanitizeAutoParams(raw json.RawMessage, capability Capability) json.RawMessage {
	if len(bytes.TrimSpace(raw)) == 0 {
		return raw
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return raw
	}
	keys := []string{"route_text", "hint"}
	if capability != CapAbstract {
		keys = append(keys, "instruction", "query")
	}
	changed := false
	for _, key := range keys {
		if _, ok := fields[key]; ok {
			delete(fields, key)
			changed = true
		}
	}
	if !changed {
		return raw
	}
	if len(fields) == 0 {
		return nil
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return raw
	}
	return out
}

func routeThreshold(req InvokeRequest) (float64, error) {
	if req.Options.RouteThreshold == nil {
		return DefaultRouteConfidenceThreshold, nil
	}
	t := *req.Options.RouteThreshold
	if math.IsNaN(t) || math.IsInf(t, 0) || t < 0 || t > 1 {
		return 0, InvalidRequest("options.route_threshold", "route_threshold 必须在 [0,1] 内")
	}
	return t, nil
}

// resolveRequestType 解析 type：显式类型直接返回；auto 依次走正则表与 route 模块。
func (s *Service) resolveRequestType(ctx context.Context, req InvokeRequest) (Capability, routeDecision, error) {
	requested := RequestType(strings.TrimSpace(string(req.Type)))
	if requested == "" {
		return "", routeDecision{}, InvalidRequest("type", "缺少必填字段 type（可选值：%s）", AllowedTypeList())
	}
	if !requested.Valid() {
		return "", routeDecision{}, NewProtocolError(ErrorCodeUnsupportedType, "type", ErrUnsupportedType, nil,
			map[string]any{"type": string(requested), "allowed": InvokeTypes()},
			"不支持的 type %q；可选值严格限定为 %s", requested, AllowedTypeList())
	}
	if requested != TypeAuto {
		cap, _ := requested.Capability()
		return cap, routeDecision{Tier: "explicit", Confidence: 1}, nil
	}

	// 一级：正则匹配表。
	text := routingText(req)
	if text == "" {
		return "", routeDecision{Tier: "regex"}, NewProtocolError(ErrorCodeAutoSignalMissing, "auto.regex", ErrAutoSignalMissing, nil,
			map[string]any{"fields": []string{"input.prompt", "input.text", "params.route_text", "params.hint", "params.instruction", "params.query"}},
			"type=auto 缺少可判定的路由文本；请提供 input.text/input.prompt 或 params.route_text")
	}
	if rule, ok := MatchRegexRule(text); ok {
		return rule.Capability, routeDecision{
			Tier:        "regex",
			Confidence:  0.99,
			MatchedRule: rule.ID,
			Reason:      rule.Description,
		}, nil
	}

	// 二级：route 模块针对性推理。
	decision := routeDecision{Tier: "route_module"}
	threshold, err := routeThreshold(req)
	if err != nil {
		return "", decision, err
	}
	decision.Threshold = threshold
	if choice := strings.TrimSpace(req.Options.LoRA); choice != "" && !strings.EqualFold(choice, "auto") {
		return "", decision, NewProtocolError(ErrorCodeLoRANotAvailable, "auto.route_module", ErrLoRANotAvailable, nil,
			map[string]any{"lora": choice}, "type=auto 由 adapter.route 固定控制，不接受 options.lora=%q", choice)
	}
	loraID := strings.TrimSpace(s.cfg.Loras["route"])
	if loraID == "" {
		return "", decision, NewProtocolError(ErrorCodeLoRANotAvailable, "auto.route_module", ErrLoRANotAvailable, nil,
			map[string]any{"role": "route"}, "auto 路由回落需要 adapter.route 专项适配器")
	}
	userText := "用户请求：" + text
	out, err := s.backend.Chat(ctx, s.cfg.Model, ChatRequest{
		Messages:    buildTextMessages(capabilityRouteSystemPrompt, userText),
		LoRA:        loraID,
		Ngram:       boolOr(req.Options.Ngram, true),
		MaxTokens:   96,
		Temperature: 0,
		Thinking:    false,
	})
	if err != nil {
		return "", decision, NewProtocolError(ErrorCodeRouteBackend, "auto.route_module", ErrRouteBackend, err, nil,
			"route 模块推理失败: %v", err)
	}
	var parsed struct {
		Type       string  `json:"type"`
		Confidence float64 `json:"confidence"`
		Reason     string  `json:"reason"`
	}
	rawObject := ExtractRouteJSON(out.Text)
	if err := json.Unmarshal([]byte(rawObject), &parsed); err != nil {
		return "", decision, NewProtocolError(ErrorCodeRouteOutputInvalid, "auto.route_module", ErrRouteOutputInvalid, err,
			map[string]any{"output": truncateRunes(strings.TrimSpace(out.Text), 240)},
			"route 模块输出不是合法 JSON: %v", err)
	}
	parsedType := strings.ToLower(strings.TrimSpace(parsed.Type))
	parsedReason := strings.TrimSpace(parsed.Reason)
	decision.Reason = parsedReason
	if math.IsNaN(parsed.Confidence) || parsed.Confidence < 0 || parsed.Confidence > 1 {
		return "", decision, NewProtocolError(ErrorCodeRouteOutputInvalid, "auto.route_module", ErrRouteOutputInvalid, nil,
			map[string]any{"confidence": parsed.Confidence, "type": parsedType},
			"route 模块 confidence 越界: %v", parsed.Confidence)
	}
	decision.Confidence = parsed.Confidence
	if parsedType == "" || parsedType == "unknown" {
		return "", decision, NewProtocolError(ErrorCodeRouteUnrecognized, "auto.route_module", ErrRouteUnrecognized, nil,
			map[string]any{"route_type": parsedType, "reason": parsedReason},
			"route 模块无法识别目标能力")
	}
	cap, ok := ParseCapability(parsedType)
	if !ok {
		return "", decision, NewProtocolError(ErrorCodeRouteUnrecognized, "auto.route_module", ErrRouteUnrecognized, nil,
			map[string]any{"route_type": parsedType, "reason": parsedReason},
			"route 模块返回了非目标能力 %q", parsedType)
	}
	if parsed.Confidence < threshold {
		return "", decision, NewProtocolError(ErrorCodeRouteLowConfidence, "auto.route_module", ErrRouteLowConfidence, nil,
			map[string]any{"type": string(cap), "confidence": parsed.Confidence, "threshold": threshold, "reason": parsedReason},
			"route 模块置信度 %.3f 低于阈值 %.3f（%s）", parsed.Confidence, threshold, cap)
	}
	decision.Reason = parsedReason
	return cap, decision, nil
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}
