package assets_embed

// config_comments.go 配置文件的文件头与逐行注释。
//
// 注释不写死在模板里，而是在每次写盘时按「配置名 + 点分键路径」重新补齐：
// 启动补齐缺失键、前端保存、智能体改写都会经过 AnnotateConfig，因此注释不会丢。
// 新增配置项时在这里补一条注释即可，模板只保留默认值。

// configHeaderComments 各配置文件的文件头注释（写在文件第一行之前）。
var configHeaderComments = map[string]string{
	"models":   `# 月枢统一推理架构（Selenode Unified Inference Runtime）模型清单。`,
	"general":  `# 星月智能 · 通用配置`,
	"layout":   `# 星月智能 · 控制台桌面布局`,
	"labels":   `# 星月智能 · 配置项显示名`,
	"bilibili": `# 星月智能 · 哔哩观影配置`,
	"forum":    `# 星月智能 · 互助论坛配置`,
	"napcat":   `# 星月智能 · QQ 桥接配置`,
	"user":     `# 星月智能 · 用户配置`,
	"remote":   `# 星月智能 · 远程桥接配置`,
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

		"agent":                  "月华智能体：多模态输入默认值、追加设定与思考开关",
		"agent.append_settings":  "逐行追加到「月华 · 对话者」系统提示词末尾的设定；空数组表示不追加",
		"agent.disable_thinking": "禁用思考：true 时显式关闭人格回合的模型思考（月华与琉璃共用）",

		"web_search":                  "网络搜索智能体：检索词提炼、页面抓取与摘要预算",
		"web_search.max_pages":        "单次搜索的页面条目总数：首页恒占 1 条，其余为详情页",
		"web_search.max_results":      "结果页解析的检索结果条数",
		"web_search.max_run_seconds":  "单次检索总时长上限（秒）",
		"web_search.cache_enabled":    "近期访问标记开关：命中过的页面短期内不重复抓取",
		"web_search.cache_ttl_days":   "近期访问标记有效期（天）",
		"web_search.text_total_chars": "全部页面正文的总字符上限（由所有页面均分）",
		"web_search.scroll_settle_ms": "滚动走查每步之间的等待毫秒数",
		"web_search.scroll_max_steps": "单页滚动步数上限",

		"document_reader":                  "文献解析：大文件轻量扫描通道",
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
		"allow_publish":                  "发布开关：false（默认）时只允许观看——不发评论、不回评论、不发动态",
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
		"web_search": "分节标题：网络搜索配置",
		"client":     "分节标题：前端显示配置",
	},
}
