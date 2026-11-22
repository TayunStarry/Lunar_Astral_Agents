package config

// comments.go 配置文件的文件头说明与逐行注释。
//
// 注释不写死在模板里，而是在每次写盘时按「配置名 + 点分键路径」重新补齐：
// 启动补齐缺失键、前端保存、智能体改写都会走 annotateYAML，因此注释不会丢。
// 新增配置项时在这里补一条注释即可，模板只保留默认值。

import (
	"bytes"

	"gopkg.in/yaml.v3"
)

// painterSchemeComment 绘图方案对象（painter.yaml 顶层非扩散参数对象）的注释。
const painterSchemeComment = "模型方案（键名即方案名，可自行增删）：扩散模型、变分模型与提示词分析模型必须成套匹配"

// configHeaderComments 各配置文件的文件头注释（写在文件第一行之前）。
var configHeaderComments = map[string]string{
	"general": `# 星月智能 · 通用配置
# 五节：system / agent / tts / web_search / document_reader；值为 null 表示未填写，程序按内建默认值运行。`,
	"painter": `# 星月智能 · 绘图配置（扁平结构）
# 顶层 sd_* 等为扩散参数；其余对象键均视为模型方案，方案名可直接增删。`,
	"archive": `# 星月智能 · 资源打包配置
# 供控制台「打包归档」读取：扫描 import 范围、按 exclude 过滤后分卷压缩。`,
	"layout": `# 星月智能 · 控制台桌面布局
# 数组下标即网格槽位，元素为页面 id；null 表示空槽位。
# 由琉璃桌面拖动图标自动维护，通常无需手工编辑。`,
	"labels": `# 星月智能 · 配置项显示名
# 键为配置项名、值为琉璃配置工具展示的中文名；models / server / agent / chat / diffusion / bridging / tts / web_search / client / release 显示为分节标题。`,
	"bilibili": `# 星月智能 · 哔哩观影配置
# 选片偏好词与待看列表补齐的时间预算；未写或 null 时使用机制默认值。`,
	"forum": `# 星月智能 · 互助论坛配置
# 月华申领论坛身份、自动查看与回应帖子所需的站点与超时参数。`,
	"napcat": `# 星月智能 · QQ 桥接配置
# 通过 NapCat WebSocket 接收与回应 QQ 消息；bridging_path 为空表示不启用。`,
	"user": `# 星月智能 · 用户配置
# 三节：profile（用户信息）/ avatars（用户名到头像地址）/ desktoppet（悬浮窗参数）。
# 用户称呼与头像由前端自动维护，悬浮窗尺寸也可在此手工调整。`,
	"release": `# 星月智能 · 更新器配置
# 含 Gitee 私人令牌，请勿提交到公开仓库；由 Lunar_Update_Applier 读取。`,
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

		"tts":                     "月华语音合成：引擎选择与统一效果参数",
		"tts.engine":              "语音引擎：Qwen（默认）/ Kokoro / OmniVoice",
		"tts.ref_text":            "参考音频转写文本（OmniVoice 声音克隆必填；参考音色固定用内嵌模板）",
		"tts.voice":               "音色名称（Kokoro；其余引擎忽略）",
		"tts.mix":                 "音色混合列表，元素为 {voice, weight}（Kokoro）",
		"tts.speed":               "语速倍率（Kokoro，0.5~2.0）",
		"tts.lang":                "语言提示（Kokoro：zh/en/auto；OmniVoice：语言提示；Qwen 忽略）",
		"tts.instruct":            "音色属性关键词（OmniVoice；其余引擎忽略）",
		"tts.seed":                "随机种子（OmniVoice；0 表示随机）",
		"tts.disable_postproc":    "关闭输出后处理（OmniVoice）",
		"tts.idle_unload_minutes": "引擎闲置卸载阈值（分钟），超时卸载模型释放占用",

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

	"painter": {
		"default_scheme":       "默认启用的方案键名；null 时取排序后的第一个方案",
		"image_vram_guard":     "画图前显存守卫开关",
		"image_vram_guard_mib": "画图显存守卫阈值（MiB）",
		"sd_offload_to_cpu":    "sd.cpp 权重内存卸载模式：auto / always / off",
		"sd_te_on_cpu":         "提示词编码模型放到 CPU 运行，省显存",
		"sd_vae_tiling":        "VAE 分片解码：off / always / auto",
		"sd_vae_tile_size":     "VAE 分片尺寸（如 64x64；null 用默认 32x32）",
		"sd_vae_tile_overlap":  "VAE 分片重叠比例（0 用默认 0.5）",
		"sd_vae_backend":       "VAE 解码后端：auto（放不进显存就转 CPU）/ gpu / cpu；null 用默认",
		"sd_vae_conv_direct":   "VAE 使用 GPU direct conv；null 用默认",
		"sd_max_vram":          "显存预算（GiB，字符串写法如 \"9\"；null 自动决策）",
		"sd_sampler":           "采样器；auto 由 sd.cpp 按模型选择",
		"sd_scheduler":         "调度器；auto 由 sd.cpp 按模型选择",
		"sd_flow_shift":        "Flow shift；0 表示自动",
		"sd_diffusion_fa":      "扩散模型启用 flash attention",
		"sd_steps":             "默认采样步数（方案内 steps 为 0 时使用）",
		"sd_image_size":        "默认图片边长（像素）",
		"pixel_budget_mp":      "图生图按参考图比例推导尺寸时的总像素预算上限（百万像素）",
		"img2img_cfg":          "图生图提示词引导系数覆盖值（≤0 表示不覆盖）",
	},

	"archive": {
		"import":            "打包包含的文件与目录（相对程序根目录）",
		"exclude":           "排除模式：支持 *.ext 与目录名/；目录项以 / 结尾",
		"exclude_dirs_with": "目录内直接子项含这些文件时整目录排除（LTPX 包由包管理分发）",
		"archive":           "7z.exe 候选路径，按顺序取第一个存在的",
		"output":            "压缩包输出目录及基础文件名",
		"size":              "分卷单包大小（MB）",
		"level":             "压缩等级（1~9）",
	},

	"release": {
		"gitee_owner":       "Gitee 仓库属主",
		"gitee_repo":        "Gitee 仓库名",
		"gitee_token":       "Gitee 私人令牌（需 Release 读写权限；留空则发布时输入）",
		"include":           "除 program_files 外还要随更新包分发的目录与文件（含 TTS 引擎 DLL）",
		"program_files":     "主程序文件清单（必填；更新前后按此判断进程是否在运行）",
		"exclude":           "更新包排除模式；空数组表示使用内建默认清单",
		"exclude_dirs_with": "目录内直接子项含这些文件时整目录排除",
		"backup_keep":       "覆盖前备份的保留次数",
		"restart_args":      "更新完成后重启主程序时附加的参数",
		"target_dir":        "程序根目录；相对路径以可执行文件目录为基准，. 表示同级",
		"package_dir":       "打包工作目录（分卷与清单的临时落点）",
		"pack_size_mb":      "分卷单包大小（MB，需在 Gitee 单文件上限内）",
		"pack_level":        "压缩等级（1~9）",
		"seven_zip":         "自定义 7z.exe 路径；null 使用内置或系统 7z",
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
		"release":    "分节标题：Gitee 发布配置",
	},
}

// configFieldComments 配置名 → 末级键名 → 注释；用于方案对象这类动态键下的固定字段。
var configFieldComments = map[string]map[string]string{
	"painter": {
		"label":                 "方案显示名；空则用方案键名",
		"diffusion_model":       "扩散模型文件路径",
		"variational_model":     "变分模型（VAE）文件路径",
		"prompt_analysis_model": "提示词精炼模型文件路径",
		"prompt_mmproj_model":   "多模态提示分析模型路径（可空）",
		"real_esrgan_model":     "4x 超分辨率模型路径（可空）",
		"steps":                 "方案推荐步数；0 沿用 sd_steps",
	},
}

// AnnotateYAML 为已生成的 YAML 文档补齐该配置的标准注释（供其他写盘方复用）。
func AnnotateYAML(name string, doc []byte) ([]byte, error) {
	return annotateYAML(trimConfigName(name), doc)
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
				case name == "painter" && path == "" && value.Kind == yaml.MappingNode &&
					key.Value != "default_scheme" && !painterDiffusionKeys[key.Value]:
					comment = painterSchemeComment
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
