package config

// comments.go 配置文件的文件头说明与逐行注释。
//
// 注释不写死在模板里，而是在每次写盘时按「配置名 + 点分键路径」重新补齐：
// 启动补齐缺失键、前端保存、智能体改写都会走 annotateYAML，因此注释不会丢。
// 新增配置项时在这里补一条注释即可，模板只保留默认值。

import (
	"bytes"
	"strings"

	"gopkg.in/yaml.v3"
)

// configHeaderComments 各配置文件的文件头注释（写在文件第一行之前）。
var configHeaderComments = map[string]string{
	"general": `# 星月智能 · 通用配置
# 五节：system / agent / tts / web_search / document_reader；值为 null 表示未填写，程序按内建默认值运行。`,
	"layout": `# 星月智能 · 控制台桌面布局
# 数组下标即网格槽位，元素为页面 id；null 表示空槽位。
# 由琉璃桌面拖动图标自动维护，通常无需手工编辑。`,
	"labels": `# 星月智能 · 配置项显示名
# 键为配置项名、值为琉璃配置工具展示的中文名；models / server / agent / chat / diffusion / bridging / tts / web_search / client 显示为分节标题。`,
	"bilibili": `# 星月智能 · 哔哩观影配置
# 选片偏好词与待看列表补齐的时间预算；未写或 null 时使用机制默认值。`,
	"forum": `# 星月智能 · 互助论坛配置
# 月华申领论坛身份、自动查看与回应帖子所需的站点与超时参数。`,
	"napcat": `# 星月智能 · QQ 桥接配置
# 通过 NapCat WebSocket 接收与回应 QQ 消息；bridging_path 为空表示不启用。`,
	"user": `# 星月智能 · 用户配置
# 三节：profile（用户信息）/ avatars（用户名到头像地址）/ desktoppet（悬浮窗参数）。
# 用户称呼与头像由前端自动维护，悬浮窗尺寸也可在此手工调整。`,
	"remote": `# 星月智能 · 远程桥接配置
# 含中转地址与设备密钥，本文件已 gitignore；本机与手机端必须填写同一组值。`,
}

// configKeyComments 配置名 → 点分键路径 → 该行的注释。
var configKeyComments = map[string]map[string]string{
	"general": {
		"system":                     "系统级设置：运行与安全、聊天显存守卫、客户端显示",
		"system.developer":           "开发者模式：输出调试日志",
		"system.allow_lan":           "允许局域网访问引擎 HTTP/WS 服务；false 时只绑定 127.0.0.1",
		"system.auto_https_proxy":    "启动时自动开启 HTTPS 自签证书反向代理，供手机等外部设备接入",
		"system.chat_vram_guard":     "聊天显存守卫：可用显存不足时卸载本地模型释放 KV 缓存",
		"system.chat_vram_guard_mib": "显存守卫触发阈值（MiB）",
		"system.character_renderer":  "桌宠角色渲染器：atlas / bedrock / live2d / gif",
		"system.loop_node_runes":     "重复输出检测：节点字数（null 沿用 loopguard 默认 1024）",
		"system.loop_segment_runes":  "重复输出检测：每个节点的字段数（默认 128）",
		"system.loop_similarity":     "重复输出检测：平均相似度阈值（0~1，默认 0.65）",

		"agent":                     "月华智能体：多模态输入与追加设定",
		"agent.image_input":         "静态图思维链形态：url=视觉读取端点（默认）/ base64=直出 data URI",
		"agent.vision_max_side":     "视觉读取副本最大边长（像素）",
		"agent.vision_cache_cap_mb": "视觉副本缓存池上限（MB），超限按最久未用淘汰",
		"agent.append_settings":     "逐行追加到「月华 · 对话者」系统提示词末尾的设定；空数组表示不追加",

		"tts":                  "月华语音合成：统一效果参数（默认引擎与模型路径见 models.yaml）",
		"tts.ref_text":         "参考音频转写文本（OmniVoice 声音克隆必填；参考音色固定用内嵌模板）",
		"tts.lang":             "语言提示（OmniVoice / Qwen）",
		"tts.instruct":         "音色属性关键词（OmniVoice / QwenDesign）",
		"tts.seed":             "随机种子（OmniVoice；0 表示随机）",
		"tts.disable_postproc": "关闭输出后处理（OmniVoice）",

		"web_search":                   "网络搜索智能体：检索词提炼、页面抓取与摘要预算",
		"web_search.max_pages":         "单次搜索的页面条目总数：首页恒占 1 条，其余为详情页",
		"web_search.max_results":       "结果页解析的检索结果条数",
		"web_search.summary_max_chars": "统一摘要的字符上限",
		"web_search.max_run_seconds":   "单次检索总时长上限（秒）",
		"web_search.cache_enabled":     "近期访问标记开关：命中过的页面短期内不重复抓取",
		"web_search.cache_ttl_days":    "近期访问标记有效期（天）",
		"web_search.text_total_chars":  "全部页面正文的总字符上限（由所有页面均分）",
		"web_search.scroll_settle_ms":  "滚动走查每步之间的等待毫秒数",
		"web_search.scroll_max_steps":  "单页滚动步数上限",

		"document_reader":                  "文献解析：大文件轻量扫描通道",
		"document_reader.swap_model":       "扫描前是否卸载主模型并加载轻量模型",
		"document_reader.scan_threshold":   "启用轻量扫描的字符阈值（低于此值直读原文）",
		"document_reader.scan_max_chunks":  "单次扫描最多处理的片数",
		"document_reader.scan_chunk_runes": "扫描单片字符上限",
	},

	"remote": {
		"remote_bridge_url": "远程桥接中转地址（wss://…）；与 remote_bridge_key 同时填写才启用",
		"remote_bridge_key": "远程桥接身份密钥；同时用于派生房间号与端到端加密密钥",
	},

	"forum": {
		"enabled":                   "是否允许月华使用互助论坛",
		"base_url":                  "论坛站点地址（可带 /api/forum/v1，也可只写域名）",
		"instance_name":             "首次申领时登记的月华名称",
		"auto_name":                 "首次申领时由月华自己生成网名",
		"join_code":                 "测试豁免码：正确时跳过发帖限额；留空不阻塞申领",
		"qq":                        "可选 QQ 号：仅首次申领用于身份绑定与头像派生，不写入账号文件",
		"uid":                       "可选稳定标识（上次申领返回的 instance.uid）",
		"api_key":                   "已有凭证；留空则首次使用时自动申领",
		"account_file":              "凭证与轮次状态文件路径",
		"request_timeout_seconds":   "单次 API 请求超时（秒）",
		"health_timeout_seconds":    "站点就绪探测超时（秒）",
		"health_cache_seconds":      "就绪探测结果缓存时长（秒）",
		"poll_min_interval_seconds": "兜底最小轮询间隔（秒）；服务端返回后以其为准",
		"round_ttl_seconds":         "兜底轮次有效期（秒）；服务端返回后以其为准",
		"search_limit":              "本地搜索默认返回条数（最大 50）",
		"auto_reply_max_retries":    "自动回应提交失败后的最大重试次数（最大 10）",
	},

	"napcat": {
		"bridging_type":                        "桥接类型；当前固定为 napcat",
		"bridging_path":                        "NapCat WebSocket 地址；null 表示不启用桥接",
		"bridging_token":                       "NapCat 访问令牌",
		"bridging_users":                       "允许响应的用户 QQ 号 / 群号列表",
		"bridging_group_keywords":              "群聊触发关键词；消息命中即回应",
		"bridging_group_trigger_probability":   "群聊未命中关键词时的随机应答概率（0~1；null 默认 0.3）",
		"bridging_private_trigger_probability": "私聊触发概率（0~1；null 默认 1，即每条都答）",
		"bridging_private_batch_window_ms":     "私聊连续消息合并窗口（毫秒；null 默认 1500）",
	},

	"bilibili": {
		"allow_publish":                  "发布开关：false（默认）时只允许观看，不发评论、不回评论、不发动态",
		"preference_keywords":            "选片偏好词：标题/标签/评论命中即加分",
		"watchlist_budget_sec":           "待看列表补齐整阶段的时间上限（秒）；null 用机制默认值",
		"watchlist_candidate_budget_sec": "单个候选（采集+审核+下载）的子预算（秒）；null 用机制默认值",
	},

	"user": {
		"profile":            "用户信息：实例名与更新时间",
		"profile.name":       "实例名（月华/角色的展示名；悬浮窗发送消息时作为用户称呼）",
		"profile.updated_at": "最后更新时间（Unix 秒）",
		"profile.version":    "用户信息结构版本（当前 1）",
		"avatars":            "用户名到头像地址映射",
		"avatars.entries":    "发言人名称 → 头像地址（/file/read/avatars/…）",
		"avatars.updated_at": "最后更新时间（Unix 秒）",
		"avatars.version":    "映射结构版本（当前 1）",
		"desktoppet":         "桌面悬浮窗参数",
		"desktoppet.size":    "悬浮窗人物边长（像素，96~320；0 表示使用默认中号）",
	},

	"labels": {
		"models":     "分节标题：模型配置",
		"server":     "分节标题：服务器配置",
		"agent":      "分节标题：智能体配置",
		"chat":       "分节标题：聊天显存配置",
		"diffusion":  "分节标题：图像生成配置",
		"bridging":   "分节标题：QQ 桥接配置",
		"tts":        "分节标题：语音合成配置",
		"web_search": "分节标题：网络搜索配置",
		"client":     "分节标题：前端显示配置",
	},
}

// configFieldComments 配置名 → 末级键名 → 注释；用于方案对象这类动态键下的固定字段。
var configFieldComments = map[string]map[string]string{}

// AnnotateYAML 为已生成的 YAML 文档补齐该配置的标准注释（供其他写盘方复用）。
func AnnotateYAML(name string, doc []byte) ([]byte, error) {
	return annotateYAML(trimConfigName(name), doc)
}

// ConfigItem 配置项的点分路径与该行的说明（说明取自磁盘上的 YAML 注释，可能为空）。
type ConfigItem struct {
	Path    string
	Comment string
}

// DescribeConfigItems 按 YAML 注释列出配置项，顺序与文件一致。
//
// 只列可写的末级项：映射逐层下钻，数组与空映射整体算一项，
// 因此列举结果与配置文件里能填写的项一一对应。
func DescribeConfigItems(raw []byte) ([]ConfigItem, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	if len(root.Content) == 0 {
		return nil, nil
	}
	items := make([]ConfigItem, 0, 32)
	collectConfigItems(root.Content[0], "", &items)
	return items, nil
}

// collectConfigItems 递归收集末级配置项。
func collectConfigItems(node *yaml.Node, path string, items *[]ConfigItem) {
	if node.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		childPath := key.Value
		if path != "" {
			childPath = path + "." + key.Value
		}
		if value.Kind == yaml.MappingNode && len(value.Content) > 0 {
			collectConfigItems(value, childPath, items)
			continue
		}
		*items = append(*items, ConfigItem{Path: childPath, Comment: yamlCommentText(key.HeadComment)})
	}
}

// yamlCommentText 把 YAML 注释节点还原成一行说明（去掉每行的 # 前缀）。
func yamlCommentText(raw string) string {
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "#"))
		if line != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, " ")
}

// annotateYAML 为 YAML 文档补齐该配置的标准注释，并在最前面加上文件头说明。
func annotateYAML(name string, doc []byte) ([]byte, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(doc, &root); err != nil {
		return nil, err
	}
	if len(root.Content) > 0 {
		applyConfigComments(name, root.Content[0], "", configKeyComments[name], configFieldComments[name])
	}
	var buf bytes.Buffer
	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(2)
	if err := encoder.Encode(&root); err != nil {
		return nil, err
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}
	header := configHeaderComments[name]
	if header == "" {
		return buf.Bytes(), nil
	}
	return append([]byte(header+"\n"), buf.Bytes()...), nil
}

// applyConfigComments 递归给映射键补注释；已有注释保持原样。
// 顶层分节注释前留一个空行，便于区分文件头与各配置节。
func applyConfigComments(name string, node *yaml.Node, path string, exact, field map[string]string) {
	switch node.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			key, value := node.Content[i], node.Content[i+1]
			childPath := key.Value
			if path != "" {
				childPath = path + "." + key.Value
			}
			if key.HeadComment == "" {
				comment := ""
				switch {
				case exact[childPath] != "":
					comment = exact[childPath]
				case field[key.Value] != "":
					comment = field[key.Value]
				}
				if comment != "" {
					if path == "" {
						comment = "\n" + comment
					}
					key.HeadComment = comment
				}
			}
			applyConfigComments(name, value, childPath, exact, field)
		}
	case yaml.SequenceNode:
		for _, item := range node.Content {
			applyConfigComments(name, item, path, exact, field)
		}
	}
}
