package processor

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"YaraFlow/internal/agentcore"
	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/plugin"
	"YaraFlow/internal/processor/tool"
	"YaraFlow/internal/processor/types"
	"YaraFlow/internal/webui"
)

const (
	// privateToolVisibleCap 单轮最多投给模型的工具数；核心常驻之外按需发现，避免小模型超载。
	privateToolVisibleCap = 16
	// privateToolSearchLimit tool_search 单次最多带回几个工具。
	privateToolSearchLimit = 5
)

// privateGroupOnlyTools 只对群聊有意义的工具；本地私聊不投放。
var privateGroupOnlyTools = map[string]bool{
	"list_groups":        true,
	"list_group_members": true,
	"relay_task":         true,
	"scan_interest":      true,
}

// privateInternalOnlyTools 群聊内部流程工具：本地不直接投放，tool_search 由本地自行补一版。
var privateInternalOnlyTools = map[string]bool{
	"tool_search":          true,
	"inject_reply_context": true,
}

// privateCoreTools 核心常驻工具：4B 模型一轮最多看 8 个。
// 其余工具全部进 deferred，通过 tool_search 按关键词或场景组加入本轮。
var privateCoreTools = map[string]bool{
	"tool_search":    true,
	"wait":           true,
	"work_task":      true,
	"query_memory":   true,
	"describe_image": true,
	"send_emoji":     true,
	"send_voice":     true,
	"life_status":    true,
	"web_search":     true,
	"forum_agent":    true,
}

// privateSubagentOnlyTools 子智能体专用的工具：不在本地聊天直接投放。
// 论坛智能体有自己的提示词和工具集，父模型只通过 forum_agent 委派，
// 不走 forum_read / forum_write 直接操作（否则就绕过了智能体的判断）。
var privateSubagentOnlyTools = map[string]bool{
	"forum_read":  true,
	"forum_write": true,
}

// privateToolGroups 场景组：模型说"办公/生活/心灵/记忆"时整组加入，
// 不用逐个工具开关。
var privateToolGroups = map[string][]string{
	"life":   {"life_status", "life_recent", "send_emoji", "send_voice", "describe_image", "web_search", "fetch_url", "wait"},
	"office": {"work_task", "resume_work_task", "download_file", "fetch_url", "office_workspace"},
	"psyche": {"psyche_watch", "psyche_listen", "psyche_think", "psyche_diary", "life_status", "life_recent"},
	"memory": {"query_memory", "query_facts", "query_profile", "forget_memory", "search_messages"},
}

// privateCoreToolSummaries 一句话用途，替换内置的长段说明；参数细节由 schema 承担。
var privateCoreToolSummaries = map[string]string{
	"tool_search":    "按关键词或场景组（life/office/psyche/memory）查找当前没展示的工具；命中后自动加入后续轮次。",
	"forum_agent":    "把论坛相关的事交给论坛智能体：它会自己看帖、判断要不要回、必要时发帖或回帖。用户提到论坛、自己的帖子、有没有人回复、想让论坛帮忙时调用。",
	"wait":           "等待一会儿再继续；只在用户明确要求等待时调用，且不能和其他工具同时调用。",
	"work_task":      "在选定的办公区执行任务，完成后会把结果摘要和产物文件名带回当前本地会话（不会投递附件）。",
	"query_memory":   "回想当前本地会话里聊过的事；默认只看本地，查分身要显式传 scope/group_name。",
	"describe_image": "深入分析本轮上传的图片：对比、找不同、OCR、提取细节；可一次传多张。",
	"send_emoji":     "发一张贴合情绪的表情包，作为图片气泡显示；一轮最多一张。",
	"send_voice":     "把本轮最终回复合成语音发送；language 只能从工具枚举里的可用语言选择。",
	"life_status":    "查询你自己此刻在做什么、以及最近的活动。",
	"web_search":     "联网搜索公开资料，返回标题、链接和摘要。",
	"fetch_url":      "抓取链接内容并生成摘要；用户给出链接时直接调用。",
	"forget_memory":  "删除本地长期记忆（人物事实和本地经历）；必须显式传 confirm=true。",
}

// privateCoreToolParams 核心工具只保留必要参数，减少弱模型的参数负担。
var privateCoreToolParams = map[string][]string{
	"tool_search":      {"query", "group", "limit"},
	"wait":             {"seconds", "reason"},
	"work_task":        {"goal", "mode", "deadline_sec"},
	"query_memory":     {"query", "scope", "group_name", "from", "to", "order", "limit"},
	"query_facts":      {"query", "scope", "from", "to", "order", "limit"},
	"query_profile":    {"name"},
	"search_messages":  {"query", "scope", "group_name", "from", "to", "limit"},
	"describe_image":   {"image_indices", "prompt", "check_self"},
	"send_emoji":       {"emotion", "context_hint"},
	"send_voice":       {"language"},
	"life_status":      {},
	"web_search":       {"query"},
	"fetch_url":        {"url"},
	"forget_memory":    {"confirm"},
	"resume_work_task": {},
	"office_workspace": {"workspace"},
	"psyche_watch":     {"target", "random"},
	"psyche_listen":    {"query", "random"},
	"psyche_think":     {},
	"psyche_diary":     {},
}

type privateToolSet struct {
	visible  []config.ToolDefData
	deferred []config.ToolDefData
	bctx     *tool.BuiltinToolContext
	// evicted 记录因可见上限被 LRU 收起的工具名，由调用方展示给模型，
	// 避免 16 个上限静默挤掉工具。
	evicted []string
}

// buildPrivateToolSet 是本地私聊工具投影的唯一入口：
// 先收集本地可用工具，再切成"核心常驻 + 按需发现"两层。
func (bot *ChatBot) buildPrivateToolSet(ctx context.Context, message *platform.Message, processedMsg *platform.ProcessedMessage, session *privateChatSession, batch []*privateChatInput) privateToolSet {
	sessionID := ""
	var imageURLs []string
	var emojiSink func(hash, tag string)
	if session != nil {
		sessionID = session.sessionID()
		emojiSink = func(hash, tag string) {
			if strings.TrimSpace(hash) == "" {
				return
			}
			session.AddAttachment(webui.LocalChatAttachment{
				Kind: "emoji",
				URL:  "/api/emoji/file?hash=" + url.QueryEscape(hash),
				Tag:  tag,
			})
		}
	}
	for _, input := range batch {
		if input == nil {
			continue
		}
		for _, att := range input.Attachments {
			if att.Kind == "image" && att.MediaID != "" {
				imageURLs = append(imageURLs, filepath.Join(localChatMediaDir, att.MediaID))
			}
		}
	}
	var defs []config.ToolDefData

	if bt := bot.toolExecutor.GetBuiltinTools(); bt != nil {
		for _, def := range bt.GetToolDefinitions() {
			if privateToolAllowed(def.Name) {
				defs = append(defs, localizePrivateToolDef(def))
			}
		}
	}

	var excludedPluginNames, unavailablePluginNames []string
	if plugin.DefaultPluginManager != nil {
		for _, def := range plugin.DefaultPluginManager.GetAllToolDefinitionsForLocal() {
			if !privateToolAllowed(def.Name) {
				continue
			}
			class, reason, classified := privatePluginPolicyFor(def.Name)
			if classified && class == privatePluginGroupAdmin {
				excludedPluginNames = append(excludedPluginNames, def.Name)
				continue
			}
			if classified && class == privatePluginGroupDelivery {
				def.Description = "【本地聊天不可用】" + reason + "。不要调用此工具。" + def.Description
				unavailablePluginNames = append(unavailablePluginNames, def.Name)
			}
			defs = append(defs, localizePrivateToolDef(def))
		}
	}

	if bot.extensionMgr != nil {
		for _, info := range bot.extensionMgr.ExtensionToolDefs() {
			if !extensionEntryAllowed(info, "local", "", message.SenderID) {
				continue
			}
			def := extensionToolToDefData(info)
			if privateToolAllowed(def.Name) {
				defs = append(defs, localizePrivateToolDef(def))
			}
		}
	}

	if bot.config.LocalChat.AllowMCPTools && bot.mcpManager != nil {
		if local, ok := bot.mcpManager.(interface {
			LocalToolDefs(bool) []config.ToolDefData
		}); ok {
			for _, def := range local.LocalToolDefs(false) {
				if privateToolAllowed(def.Name) {
					defs = append(defs, localizePrivateToolDef(def))
				}
			}
		}
	}

	forgetDef := config.ToolDefData{
		Name: "forget_memory",
		Description: "删除本地私聊的长期记忆（当前用户的人物事实与本地经历）。不会删除聊天记录；" +
			"必须显式传 confirm=true 才会执行，用户未明确要求忘记时不要调用。",
		Parameters: []config.ToolParamData{
			{Name: "confirm", Type: "boolean", Description: "必须显式传 true 表示用户已确认删除", Required: true},
		},
		Visibility: "visible",
		ToolType:   "core",
	}
	waitDef := config.ToolDefData{
		Name:        "wait",
		Description: "暂时等待一会儿再继续。用于需要等对方补充信息或等外部条件变化时；等待期间用户发来新消息会立即唤醒。",
		Parameters: []config.ToolParamData{
			{Name: "seconds", Type: "integer", Description: "等待秒数，默认 30，最长 120"},
			{Name: "reason", Type: "string", Description: "可选，说明为什么等待"},
		},
		Visibility: "visible",
		ToolType:   "core",
	}
	defs = append(defs, localizePrivateToolDef(forgetDef), localizePrivateToolDef(waitDef))
	defs = append(defs, privateLocalExtraDefs()...)
	// forum_agent 由内置工具表注册（群聊/私聊共用），这里不再单独拼一份定义。

	// 去重只走 agentcore.Registry：同名工具保留先出现的那份，
	// 与群聊入口共用同一条规则，不再各写一份 seen map。
	reg := agentcore.NewRegistry()
	specs := make([]agentcore.ToolSpec, 0, len(defs))
	for _, def := range defs {
		specs = append(specs, agentcore.ToolSpec{Definition: def})
	}
	reg.Add(specs...)
	defs = reg.AllDefinitions()

	visible := make([]config.ToolDefData, 0, len(privateCoreTools))
	deferred := make([]config.ToolDefData, 0, len(defs))
	for _, def := range defs {
		if privateCoreTools[def.Name] {
			visible = append(visible, def)
			continue
		}
		deferred = append(deferred, def)
	}
	visible = append(visible, privateToolSearchDef(deferred))

	bctx := &tool.BuiltinToolContext{
		SessionID:          sessionID,
		Platform:           "local",
		GroupID:            "",
		UserID:             message.SenderID,
		SenderName:         message.SenderName,
		OriginalMessage:    message.Content,
		MessageID:          message.ID,
		PlatformMessageID:  message.PlatformMessageID,
		IsGroupChat:        false,
		ImageURLs:          imageURLs,
		Ctx:                ctx,
		ReplyContextBuffer: &types.ReplyContextBuffer{},
		LocalEmojiSink:     emojiSink,
		OfficeWorkspace:    bot.privateOfficeWorkspace(),
		Voice:              &types.VoiceRequest{},
	}
	toolSet := privateToolSet{visible: visible, deferred: deferred, bctx: bctx}
	// 上一轮按需发现的工具继续可见，模型不用每轮重新 tool_search。
	if session != nil {
		for _, name := range session.DiscoveredTools() {
			toolSet.promote(name)
		}
	}
	logger.Sugar.Infow("[本地私聊] 工具投影",
		"visible", len(toolSet.visible),
		"visible_tools", privateToolNames(toolSet.visible),
		"deferred", len(toolSet.deferred),
		"deferred_tools", privateToolNames(toolSet.deferred),
		"groups", strings.Join(privateToolGroupNames(), ","),
		"office_workspace", bot.privateOfficeWorkspace(),
		"excluded_group_semantic", privateGroupOnlyNames(),
		"excluded_internal", privateInternalOnlyNames(),
		"excluded_plugins", strings.Join(excludedPluginNames, ","),
		"unavailable_plugins", strings.Join(unavailablePluginNames, ","))
	return toolSet
}

// privateToolSearchDef 构造本地的工具发现入口，并在描述里列出当前可发现的工具名。
func privateToolSearchDef(deferred []config.ToolDefData) config.ToolDefData {
	names := make([]string, 0, len(deferred))
	for _, def := range deferred {
		names = append(names, def.Name)
	}
	sort.Strings(names)
	hint := strings.Join(names, "、")
	if len(names) > 12 {
		hint = strings.Join(names[:12], "、") + " 等"
	}
	desc := "按关键词或场景组查找当前没展示的工具；命中后自动加入后续轮次。"
	if hint != "" {
		desc += "可查：" + hint + "。"
	}
	return config.ToolDefData{
		Name:        "tool_search",
		Description: desc,
		Parameters: []config.ToolParamData{
			{Name: "query", Type: "string", Description: "工具名或功能关键词；不填时可用 group 整组加入"},
			{Name: "group", Type: "string", Description: "场景组：life / office / psyche / memory", Enum: []string{"life", "office", "psyche", "memory"}},
			{Name: "limit", Type: "integer", Description: "最多返回几个，默认 5"},
		},
		Visibility: "visible",
		ToolType:   "core",
	}
}

// discover 按名称/关键词在 deferred 里找工具，命中后移入本轮可见集合。
func (s *privateToolSet) discover(query string, limit int) (matched []string, newly []string) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil, nil
	}
	if limit <= 0 || limit > privateToolSearchLimit {
		limit = privateToolSearchLimit
	}
	terms := strings.FieldsFunc(q, func(r rune) bool {
		return unicode.IsSpace(r) || r == ',' || r == '，' || r == '、' || r == '；' || r == ';'
	})
	// 中文没有空格，补二元片段，让"查事实"也能命中"查询……事实"这类描述。
	expanded := make([]string, 0, len(terms)*4)
	for _, term := range terms {
		runes := []rune(term)
		if len(runes) < 2 {
			continue
		}
		expanded = append(expanded, term)
		for i := 0; i+2 <= len(runes); i++ {
			expanded = append(expanded, string(runes[i:i+2]))
		}
	}
	terms = expanded
	type scored struct {
		index int
		score int
	}
	hits := make([]scored, 0, len(s.deferred))
	for i, def := range s.deferred {
		name := strings.ToLower(def.Name)
		score := 0
		if name == q || strings.Contains(name, q) {
			score = 3
		}
		for _, term := range terms {
			if term == "" || term == q {
				continue
			}
			// 名称只命中二元片段时降一档，避免 action 靠 "ct" 抢走同名工具的位次。
			if strings.Contains(name, term) {
				if score < 2 {
					score = 2
				}
				continue
			}
			if score < 1 && strings.Contains(strings.ToLower(def.Description), term) {
				score = 1
			}
		}
		if score > 0 {
			hits = append(hits, scored{index: i, score: score})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return s.deferred[hits[i].index].Name < s.deferred[hits[j].index].Name
	})
	hitNames := make([]string, 0, len(hits))
	for _, hit := range hits {
		hitNames = append(hitNames, fmt.Sprintf("%s:%d", s.deferred[hit.index].Name, hit.score))
	}
	logger.Sugar.Infow("[本地私聊] 工具检索", "query", q, "hits", strings.Join(hitNames, ","))
	picked := make([]int, 0, limit)
	for _, hit := range hits {
		if len(picked) >= limit {
			break
		}
		picked = append(picked, hit.index)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(picked)))
	pickedNames := make([]string, 0, len(picked))
	for _, index := range picked {
		pickedNames = append(pickedNames, s.deferred[index].Name)
	}
	for _, name := range pickedNames {
		matched = append(matched, name)
		if def, ok := s.promote(name); ok {
			newly = append(newly, def.Name)
		}
	}
	return matched, newly
}

// privateLocalExtraDefs 本地专属工具：办公区选择 + 心灵主动动作。
// 这些工具只进本地投影，不注册到群聊工具链。
func privateLocalExtraDefs() []config.ToolDefData {
	return []config.ToolDefData{
		{
			Name:        "office_workspace",
			Description: "查看或切换本地办公区：不传 workspace 就是查看，传绝对路径就是切换。白名单为空时不限制；只有配置了白名单才要求切换目标落在其中。",
			Parameters: []config.ToolParamData{
				{Name: "workspace", Type: "string", Description: "要切换到的绝对路径；留空=查看当前办公区"},
			},
			Visibility: "deferred",
			ToolType:   "core",
		},
		{
			Name:        "psyche_watch",
			Description: "看一个 B 站视频（传 BV 号或链接，留空=随机），返回观后摘要。",
			Parameters: []config.ToolParamData{
				{Name: "target", Type: "string", Description: "BV 号或视频链接；留空=随机"},
				{Name: "random", Type: "boolean", Description: "是否随机挑一个视频"},
			},
			Visibility: "deferred",
			ToolType:   "core",
		},
		{
			Name:        "psyche_listen",
			Description: "听一首歌（传歌名/关键词，留空=随机），返回听后感。",
			Parameters: []config.ToolParamData{
				{Name: "query", Type: "string", Description: "歌名或关键词；留空=随机"},
				{Name: "random", Type: "boolean", Description: "是否随机挑一首"},
			},
			Visibility: "deferred",
			ToolType:   "core",
		},
		{
			Name:        "psyche_think",
			Description: "现在想一次，返回刚冒出的念头和接下来想做什么。",
			Parameters:  []config.ToolParamData{},
			Visibility:  "deferred",
			ToolType:    "core",
		},
		{
			Name:        "psyche_diary",
			Description: "写一篇今天的日记，返回日记摘要。",
			Parameters:  []config.ToolParamData{},
			Visibility:  "deferred",
			ToolType:    "core",
		},
	}
}

func privateToolGroupNames() []string {
	names := make([]string, 0, len(privateToolGroups))
	for name := range privateToolGroups {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// switchGroup 整组切换：先清掉上一组按需发现的工具，再整组加入。
// 只加不清会在多轮对话后顶到可见上限，导致组内工具（例如 search_messages）被裁掉。
func (s *privateToolSet) switchGroup(group string) (matched []string, newly []string) {
	group = strings.ToLower(strings.TrimSpace(group))
	names, ok := privateToolGroups[group]
	if !ok {
		return nil, nil
	}
	kept := s.visible[:0]
	for _, def := range s.visible {
		if privateCoreTools[def.Name] {
			kept = append(kept, def)
			continue
		}
		// 上一组按需加进来的工具放回 deferred，本轮只看新组。
		s.deferred = append(s.deferred, def)
	}
	s.visible = kept
	for _, name := range names {
		if s.visibleTool(name) {
			continue
		}
		matched = append(matched, name)
		if def, ok := s.promote(name); ok {
			newly = append(newly, def.Name)
		}
	}
	return matched, newly
}

// visibleTool 判断某个工具是否已经在当前可见集合里。
func (s privateToolSet) visibleTool(name string) bool {
	for _, def := range s.visible {
		if def.Name == name {
			return true
		}
	}
	return false
}

// promote 模型直接点名了 deferred 工具时，把它加入本轮可见集合并返回定义。
// 可见集满时按 LRU 收起最早的非核心工具（放回 deferred），并记录到 evicted。
func (s *privateToolSet) promote(name string) (config.ToolDefData, bool) {
	for i, def := range s.deferred {
		if def.Name != name {
			continue
		}
		if len(s.visible) >= privateToolVisibleCap {
			evicted, ok := s.evictOldestVisible()
			if !ok {
				return config.ToolDefData{}, false
			}
			logger.Sugar.Warnw("[本地私聊] 可见工具已满，按 LRU 收起",
				"evicted", evicted, "promote", name, "cap", privateToolVisibleCap)
		}
		s.visible = append(s.visible, def)
		s.deferred = append(s.deferred[:i], s.deferred[i+1:]...)
		return def, true
	}
	return config.ToolDefData{}, false
}

// evictOldestVisible 收起最早加入的非核心工具（visible 末尾为最新）。
// 核心工具永不被淘汰；没有可淘汰项时返回 false。
func (s *privateToolSet) evictOldestVisible() (string, bool) {
	for i, def := range s.visible {
		if privateCoreTools[def.Name] {
			continue
		}
		s.visible = append(s.visible[:i], s.visible[i+1:]...)
		s.deferred = append(s.deferred, def)
		s.evicted = append(s.evicted, def.Name)
		return def.Name, true
	}
	return "", false
}

// takeEvicted 取出并清空本轮被淘汰的工具名，供 tool_search 结果展示。
func (s *privateToolSet) takeEvicted() []string {
	if len(s.evicted) == 0 {
		return nil
	}
	out := s.evicted
	s.evicted = nil
	return out
}

// localizePrivateToolDef 只重写本地投影里的工具描述与参数，不改群聊注册表。
func localizePrivateToolDef(def config.ToolDefData) config.ToolDefData {
	setRequired := func(name string, required bool) {
		for i := range def.Parameters {
			if def.Parameters[i].Name == name {
				def.Parameters[i].Required = required
			}
		}
	}

	switch def.Name {
	case "query_memory":
		for i := range def.Parameters {
			if def.Parameters[i].Name == "scope" {
				def.Parameters[i].Description = "范围：local（默认，只读当前本地会话）/ group（指定群，需配合 group_name）/ global（跨所有分身）"
			}
		}
		def.Description = "回想经历。默认只看本地会话；用户明确要查某个群或所有分身时，传 scope=group + group_name，或 scope=global。"
	case "query_facts":
		def.Description = "查长期事实。默认只看当前用户；用户明确要查其他作用域时传 scope=user_shared/global_shared。"
		def.Parameters = appendPrivateScopeParam(def.Parameters)
	case "query_profile":
		setRequired("name", false)
		def.Description = "查人物画像。默认查当前用户；传其他人的昵称/ID 可以显式查那个人。"
	case "search_messages":
		def.Description = "翻原始聊天记录。默认只看本地会话；用户要求查别处时传 scope=all（所有分身）或 group_name（群名/群 ID）。"
		def.Parameters = appendPrivateScopeParam(def.Parameters)
	case "work_task":
		def.Description = "在本地选定的办公区执行办公任务，完成后会把结果摘要和产物文件名带回当前本地会话（不会投递附件）。"
	case "life_status", "life_recent":
		def.Description = strings.ReplaceAll(def.Description, "群聊记录", "聊天记录")
	case "web_search":
		def.Description = strings.Replace(def.Description, "群里的旧聊天", "之前的聊天", 1)
	}

	def.Description = privateToolDescription(def.Name, def.Description)
	def.Parameters = privateToolParams(def.Name, def.Parameters)
	return def
}

// privateToolDescription 核心工具用固定的一句话；其余工具保留登记时的完整描述。
// 不再按"首句/90 字"截断：截断会把 USE WHEN 这类"什么时候该用"的信息切掉，
// 弱模型因此更容易选错工具。preset 只筛选工具，不改写 schema。
func privateToolDescription(name, raw string) string {
	if summary, ok := privateCoreToolSummaries[name]; ok {
		return summary
	}
	text := strings.TrimSpace(strings.ReplaceAll(raw, "\r", ""))
	if text == "" {
		return name
	}
	return text
}

// privateToolParams 核心工具只留必要参数；其余工具保留参数但压缩说明。
func privateToolParams(name string, params []config.ToolParamData) []config.ToolParamData {
	keep, restricted := privateCoreToolParams[name]
	out := make([]config.ToolParamData, 0, len(params))
	for _, p := range params {
		if restricted && !containsPrivateString(keep, p.Name) {
			continue
		}
		p.Description = strings.TrimSpace(p.Description)
		out = append(out, p)
	}
	return out
}

// appendPrivateScopeParam 给本地工具补一个显式 scope 参数；已有就不重复加。
func appendPrivateScopeParam(params []config.ToolParamData) []config.ToolParamData {
	for _, p := range params {
		if p.Name == "scope" {
			return params
		}
	}
	return append(params, config.ToolParamData{
		Name:        "scope",
		Type:        "string",
		Description: "范围：local（默认）/ all（所有分身）/ user_shared / global_shared",
	})
}

func containsPrivateString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func truncatePrivateRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

func privateToolAllowed(name string) bool {
	if privateGroupOnlyTools[name] || privateInternalOnlyTools[name] || privateSubagentOnlyTools[name] {
		return false
	}
	return true
}

// trimWishManageForChat 群聊/非本地私聊里，别人只能看她有哪些愿望，不能新增或改动。
// 直接把这个工具收成"只读"schema：action 只留 list，title/id 根本不出现，
// 模型不会去填一个注定被拒的参数（而不是先给全量 schema、调用后再拦一次）。
func trimWishManageForChat(defs []config.ToolDefData) []config.ToolDefData {
	out := make([]config.ToolDefData, 0, len(defs))
	for _, d := range defs {
		if d.Name != "wish_manage" {
			out = append(out, d)
			continue
		}
		d.Description = "查看你自己愿望池里长期想做成的事（只读）。别人临时托的事用 work_task 做一次，不要记成愿望。"
		d.Parameters = []config.ToolParamData{{
			Name: "action", Type: "string", Description: "固定填 list", Required: true, Enum: []string{"list"},
		}}
		out = append(out, d)
	}
	return out
}

// filterPrivateToolDefs 用本地私聊同一套工具边界过滤。
// 平台私聊（QQ 好友）和本地私聊都是一对一，不该暴露群管理类工具。
func filterPrivateToolDefs(defs []config.ToolDefData) []config.ToolDefData {
	out := make([]config.ToolDefData, 0, len(defs))
	for _, d := range defs {
		if privateToolAllowed(d.Name) {
			out = append(out, d)
		}
	}
	return out
}

func privateToolNames(defs []config.ToolDefData) string {
	names := make([]string, 0, len(defs))
	for _, def := range defs {
		names = append(names, def.Name)
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

func privateGroupOnlyNames() string {
	names := make([]string, 0, len(privateGroupOnlyTools))
	for name := range privateGroupOnlyTools {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

func privateInternalOnlyNames() string {
	names := make([]string, 0, len(privateInternalOnlyTools))
	for name := range privateInternalOnlyTools {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

func (s privateToolSet) llmDefinitions() []llm.ToolDefinition {
	// 转换只有 agentcore 一份：本地私聊可以改描述、裁参数，但不该再自己拼一遍 schema。
	return agentcore.ToLLMTools(s.visible)
}

func privateToolResultText(results []types.ToolResult, err error) string {
	if err != nil {
		return "工具执行失败: " + err.Error()
	}
	if len(results) == 0 {
		return "工具执行完成，无返回结果"
	}
	outcomes := make([]agentcore.ToolOutcome, 0, len(results))
	for _, result := range results {
		if result.Success {
			if strings.TrimSpace(result.Result) != "" {
				outcomes = append(outcomes, agentcore.ToolOutcome{OK: true, Content: result.Result})
			}
		} else {
			outcomes = append(outcomes, agentcore.ToolOutcome{OK: false, Content: result.Error})
		}
	}
	return agentcore.FormatToolOutcomes(outcomes)
}
