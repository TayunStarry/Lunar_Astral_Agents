package assets_embed

// config_comments.go 配置文件的文件头与逐行注释。
//
// 注释不写死在模板里，而是在每次写盘时按「配置名 + 点分键路径」重新补齐：
// 启动补齐缺失键、前端保存、智能体改写都会经过 AnnotateConfig，因此注释不会丢。
// 新增配置项时在这里补一条注释即可，模板只保留默认值。

// configHeaderComments 各配置文件的文件头注释（写在文件第一行之前）。
var configHeaderComments = map[string]string{
	"models":     `# 月枢统一推理架构（Selenode Unified Inference Runtime）模型清单。`,
	"general":    `# 星月智能 · 通用配置`,
	"layout":     `# 星月智能 · 控制台桌面布局`,
	"napcat":     `# 星月智能 · QQ 桥接配置`,
	"user":       `# 星月智能 · 用户配置`,
	"remote":     `# 星月智能 · 远程桥接配置`,
	"appearance": `# 星月智能 · 外观配置（主控端选择、全端共用的背景壁纸）`,
}

// configKeyComments 配置名 → 点分键路径 → 该行的注释。
var configKeyComments = map[string]map[string]string{
	"models": {
		"tts":                       "TTS 长文本合成策略（Unicode 字符数；修改后下一次合成自动生效）",
		"tts.split_threshold_runes": "达到该字符数时触发切片，触发后作为期望段长；实际段长不超过 max_chunk_runes",
		"tts.max_chunk_runes":       "单个合成片段的安全字符上限，无可用标点时按此长度硬切",
		"tts.chunk_timeout_seconds": "等待单个片段合成结果的超时秒数",
	},

	"general": {
		"system":                    "系统级设置：运行与安全、重复输出检测",
		"system.developer":          "开发诊断模式：告警自动写调试快照、开放 WebView 开发者工具、启动时不自动弹出前端（不控制日志输出）",
		"system.allow_lan":          "允许局域网访问引擎 HTTP/WS 服务；false 时只绑定 127.0.0.1",
		"system.auto_https_proxy":   "启动时自动开启 HTTPS 自签证书反向代理，供手机等外部设备接入（重启生效）",
		"system.pure_server_mode":   "纯服务器模式：暂停人格思维 Tick、前端/桌宠窗口与人格消息交互，仅保留模型/任务/资源库等核心能力（控制台总览可按 m 实时切换）",
		"system.loop_node_runes":    "重复输出检测：节点字数（null 沿用 loopguard 默认 1024）",
		"system.loop_segment_runes": "重复输出检测：每个节点的字段数（默认 128）",
		"system.loop_similarity":    "重复输出检测：平均相似度阈值（0~1，默认 0.65）",

		"agent":                  "月华与琉璃：追加设定与思考开关（共用）",
		"agent.append_settings":  "逐行追加到月华与琉璃系统提示词末尾的设定；空数组表示不追加",
		"agent.disable_thinking": "禁用思考：true 时显式关闭人格回合的模型思考（月华与琉璃共用）",

		"web_search":                  "网络搜索智能体：检索词提炼、页面抓取与摘要预算",
		"web_search.max_pages":        "单次搜索的页面条目总数：首页恒占 1 条，其余为详情页（1~10）",
		"web_search.max_results":      "结果页解析的检索结果条数",
		"web_search.max_run_seconds":  "单次检索总时长上限（秒）",
		"web_search.cache_enabled":    "近期访问标记开关：命中过的页面短期内不重复抓取",
		"web_search.cache_ttl_days":   "近期访问标记有效期（天）",
		"web_search.text_total_chars": "全部页面正文的总字符上限（6000~48000，由所有页面均分）",
		"web_search.scroll_settle_ms": "滚动走查每步之间的等待毫秒数（100~2000）",
		"web_search.scroll_max_steps": "单页滚动步数上限（5~120）",

		"document_reader":                   "文献解析：大文件段落号读取阈值",
		"document_reader.section_threshold": "启用强制资源句柄段落号读取的字符阈值（低于此值按常规方式读取）",
	},

	"remote": {
		"remote_bridge_url": "远程桥接中转地址（wss://…）；与 remote_bridge_key 同时填写才启用",
		"remote_bridge_key": "远程桥接身份密钥；同时用于派生房间号与端到端加密密钥",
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

	"appearance": {
		"background": "统一背景壁纸：preset:<预设 id> / custom:<导入文件名> / none",
	},
}
