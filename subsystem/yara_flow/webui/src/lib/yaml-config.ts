// YAML 配置解析与回写工具
// 从 BotConfig.tsx 提取，用于将 config.yaml 解析为可视化分组并支持回写

export interface YamlField {
  path: string
  label: string
  value: string
  isLong?: boolean
}

export interface YamlSection {
  title: string
  titleCN: string
  fields: YamlField[]
}

// Section 中文标签
export const SECTION_LABELS: Record<string, string> = {
  bot: '基本信息',
  personality: '人格设定',
  trigger: '聊天触发',
  decision: '决策配置',
  behavior_rules: '行为规则',
  emoji: '表情包配置',
  content_filter: '内容过滤',
  hook: 'Hook 配置',
  memory: '记忆系统',
  inject: '记忆注入预算',
  heuristic: '启发式印象',
  local_chat: '本地聊天',
  download: '下载',
  tts: '语音合成',
  web_search: '联网搜索',
  vision: '视觉分析',
  vision_rules: '视觉分析规则',
  voice: '语音处理',
  logger: '日志配置',
  bus: '事件总线',
  goja: '脚本配置',
  browser: '内嵌浏览器',
  browser_agent: '浏览器代理',
  webui: 'Web仪表盘',
  tong_shadow: '自画像',
  psyche: '心灵',
  dedupe: '消息去重',
  message_receive: '消息接收',
  timing_gate: '回复门控',
  rate_limit: '限流',
}

// 字段中文标签
export const FIELD_LABELS: Record<string, string> = {
  qq: 'QQ 号',
  nickname: '昵称',
  aliases: '别名',
  max_reply_len: '最大回复长度',
  max_concurrent_messages: '最大并发消息数',
  base_identity: '人设',
  default_style: '默认风格',
  extra_styles: '备选风格',
  style_probability: '风格概率',
  behavior_rules: '行为规则',
  vision_rules: '视觉分析规则',
  auto_reply: '自动回复',
  require_mention: '需要@',
  base_frequency: '基础回复频率',
  at_reply: '@时回复',
  mention_reply: '提及回复',
  reply_cooldown: '回复冷却(秒)',
  decision_timeout: '决策超时时间(秒)',
  steal_emoji: '自动收藏表情',
  auto_tag: '自动标签',
  max_reg_num: '最大表情数',
  check_interval: '检查间隔(秒)',
  do_replace: '自动替换表情',
  content_filtration: '表情内容过滤',
  ban_words: '屏蔽词',
  ban_regex: '正则过滤',
  mode: '模式',
  list: '名单',
  rate_limit: '限流',
  enabled: '启用',
  developer: 'F12 开发者工具',
  auth_token: '仪表盘访问令牌',
  max_per_min: '每分钟上限',
  max_per_hour: '每小时上限',
  top_k: '召回数量',
  embedding_dim: '嵌入维度',
  'memory.enabled': '记忆系统',
  'memory.embedding_dim': '嵌入维度',
  'memory.episode_decay_days': '经历衰减(天)',
  // 记忆注入/启发式这块是嵌套结构，配置页会把路径压平成 memory.inject.*，
  // 短键是实际命中的兜底标签；没有这些条目时会直接显示英文键名。
  'memory.inject.max_chars': '记忆注入-最大字符数',
  'memory.inject.max_facts': '记忆注入-最大事实数',
  'memory.inject.max_episodes': '记忆注入-最大情景数',
  'memory.inject.dedupe_turns': '记忆注入-去重轮数',
  max_chars: '最大字符数',
  max_facts: '最大事实数',
  max_episodes: '最大情景数',
  dedupe_turns: '去重轮数',
  cache_ttl_seconds: '缓存有效期(秒)',
  limit: '返回上限',
  min_interval_seconds: '最小间隔(秒)',
  min_new_messages: '最少新消息数',
  window_size: '窗口大小',
  'web_search.enabled': '启用联网搜索',
  'web_search.provider': '检索方式',
  'web_search.api_key': '接口密钥',
  'web_search.api_base': '接口地址',
  'web_search.browser_search': '浏览器搜索',
  'web_search.browser_profile': '浏览器用户目录',
  'web_search.allow_file_download': '允许下载文件',
  'web_search.download_dir': '下载目录',
  'browser_agent.enabled': '浏览器代理-启用',
  'browser_agent.max_steps': '浏览器代理-最大步数',
  'browser_agent.timeout_sec': '浏览器代理-超时(秒)',
  'browser_agent.max_page_len': '浏览器代理-页面长度上限',
  'psyche.enabled': '心灵-启用',
  'psyche.heartbeat_sec': '心灵-心跳间隔(秒)',
  'psyche.auto_watch': '心灵-允许自己看 B 站',
  'psyche.auto_watch_interval_sec': '心灵-两次思考唤醒的最小间隔(秒)',
  'psyche.drive_threshold': '心灵-驱力触发阈值',
  'psyche.think_interval_sec': '心灵-思考间隔(秒)',
  'psyche.think_max_per_hour': '心灵-每小时最多思考次数',
  'psyche.daily_token_budget': '心灵-每天 token 预算',
  'psyche.office_task_budget': '心灵-单个办公任务 token 预算',
  'psyche.office_max_segments': '心灵-手动续跑最多分几段',
  'psyche.wish_auto_advance': '心灵-闲下来自己推进愿望',
  'psyche.consecutive_failures': '心灵-连续失败几次后暂缓',
  'psyche.diary_min_importance': '心灵-写日记所需念头重要度',
  'psyche.sleep.enabled': '心灵-睡觉开关',
  'psyche.web.enabled': '心灵-允许自己读网页',
  'psyche.files.enabled': '心灵-允许处理文件链接',
  'psyche.files.home_dir': '心灵-她自己的家目录',
  'psyche.files.terminal': '心灵-允许调用本机下载/解压',
  'psyche.files.max_download_mb': '心灵-单文件下载上限(MB)',
  'psyche.music.enabled': '心灵-允许自己听歌',
  'psyche.media.enabled': '心灵-真听真看（全模态）',
  'psyche.media.video_seconds': '心灵-最多看多少秒视频（0=整段）',
  'psyche.media.video_frames': '心灵-整段视频抽多少帧',
  'psyche.media.audio_seconds': '心灵-每次听多少秒音频',
  'psyche.speak.enabled': '心灵-允许主动开口',
  'psyche.speak.per_group_daily': '心灵-每个群每天最多说几句',
  'psyche.speak.global_daily': '心灵-所有群每天最多说几句',
  'psyche.speak.min_interval_sec': '心灵-同群两次主动发言间隔(秒)',
  'psyche.speak.expression_threshold': '心灵-想说话的表达欲阈值',
  'psyche.speak.max_len': '心灵-主动发言单条字数上限',
  'psyche.speak.max_emoji': '心灵-主动发言最多几个 emoji',
  'psyche.speak.repeat_window': '心灵-复读比对最近几条发言',
  'psyche.speak.repeat_threshold': '心灵-复读重合阈值',
  'psyche.speak.banned_phrases': '心灵-禁用套话黑名单',
  'psyche.sleep.start': '心灵-睡眠开始时间',
  'psyche.sleep.end': '心灵-睡眠结束时间',
  'psyche.bilibili.max_danmaku': '心灵-每次抽样多少条弹幕',
  'psyche.bilibili.max_comments': '心灵-每次抽样多少条热评',
  'psyche.bilibili.cover_vision': '心灵-让视觉模型描述封面',
  'psyche.bilibili.subtitles': '心灵-读 B 站官方字幕',
  'psyche.bilibili.learn_notes': '心灵-允许评论区触发学习写笔记',
  'psyche.bilibili.request_timeout_sec': '心灵-单个请求超时(秒)',
  // mention_whitelist 这类数组里的子字段，没有单独标签时会直接显示 name / relation。
  mid: 'B站 UID',
  name: '名字',
  relation: '关系',
  // 嵌套 social.enabled 在配置页会被压成 psyche.bilibili.enabled，必须单独给标签，
  // 否则会落到通用字段名，显示成一个没有上下文的「启用」。
  'psyche.bilibili.enabled': '心灵-B站互动感知开关',
  'psyche.bilibili.account.sessdata': '心灵-B站账号 SESSDATA',
  'psyche.bilibili.account.bili_jct': '心灵-B站账号 bili_jct',
  'psyche.bilibili.account.buvid3': '心灵-B站账号 buvid3',
  'psyche.bilibili.account.dede_user_id': '心灵-B站账号 UID',
  'psyche.bilibili.account.cookie': '心灵-B站账号 Cookie（整段）',
  'psyche.bilibili.social.enabled': '心灵-B站互动感知开关',
  'psyche.bilibili.social.poll_min_sec': '心灵-B站通知轮询最短间隔(秒)',
  'psyche.bilibili.social.poll_max_sec': '心灵-B站通知轮询最长间隔(秒)',
  'psyche.bilibili.social.require_approval': '心灵-评论/@ 前先审批',
  'psyche.bilibili.social.top_level_comment': '心灵-看完视频后可发一级评论',
  'psyche.bilibili.social.test_mode': '心灵-B站测试模式',
  'psyche.bilibili.social.min_comment_interval_sec': '心灵-两次 B 站写操作最小间隔(秒)',
  'psyche.bilibili.social.mention_whitelist': '心灵-可以 @ 的白名单',
  // 嵌套 account/social 在配置页里会被压成 psyche.bilibili.<字段>，这些短键是实际命中的标签
  'sessdata': '心灵-B站账号 SESSDATA',
  'bili_jct': '心灵-B站账号 bili_jct',
  'buvid3': '心灵-B站账号 buvid3',
  'dede_user_id': '心灵-B站账号 UID',
  'poll_min_sec': '心灵-B站通知轮询最短间隔(秒)',
  'poll_max_sec': '心灵-B站通知轮询最长间隔(秒)',
  'require_approval': '心灵-评论/@ 前先审批',
  'test_mode': '心灵-B站测试模式',
  'min_comment_interval_sec': '心灵-两次 B 站写操作最小间隔(秒)',
  'mention_whitelist': '心灵-可以 @ 的白名单',
  'download.use_thunder': '优先使用迅雷下载',
  'download.thunder_min_file_size': '迅雷最小文件大小(MB)',
  'download.allow_file_download': '允许下载文件',
  'vision.enabled': '视觉分析',
  'voice.enabled': '语音处理',
  'hook.rate_limit.enabled': '限流',
  'dedupe.enabled': '消息去重',
  // 本地聊天（local_chat）段：重构后新增的一整块，之前没有标签，配置页会显示英文键名
  'local_chat.enabled': '本地聊天-启用',
  'local_chat.user_id': '本地聊天-用户标识',
  'local_chat.user_name': '本地聊天-用户称呼',
  'local_chat.context_messages': '本地聊天-上下文消息条数',
  'local_chat.context_max_chars': '本地聊天-上下文字符上限',
  'local_chat.max_rounds': '本地聊天-工具循环最大轮数',
  'local_chat.max_tool_calls': '本地聊天-单轮最多工具调用',
  'local_chat.turn_timeout_sec': '本地聊天-回合超时(秒)',
  'local_chat.tool_timeout_sec': '本地聊天-工具超时(秒)',
  'local_chat.tool_result_inline_chars': '本地聊天-工具结果进上下文上限(字)',
  'local_chat.tool_result_keep_rounds': '本地聊天-工具结果保留全文轮数',
  'local_chat.memory_scope': '本地聊天-记忆作用域',
  'local_chat.memory_top_k': '本地聊天-记忆召回条数',
  'local_chat.debounce_ms': '本地聊天-输入防抖(毫秒)',
  'local_chat.dispatch_mode': '本地聊天-并发消息处理方式',
  'local_chat.max_queue': '本地聊天-最多排队条数',
  'local_chat.max_steer_per_turn': '本地聊天-单回合最多插入 steer 次数',
  'local_chat.wait_default_seconds': '本地聊天-主动等待默认(秒)',
  'local_chat.wait_max_seconds': '本地聊天-主动等待上限(秒)',
  'local_chat.max_wait_count': '本地聊天-单回合最多等待次数',
  'local_chat.agent_pool': '本地聊天-工具循环模型池',
  'local_chat.finalizer_pool': '本地聊天-收尾模型池',
  'local_chat.office_workspace': '本地聊天-办公工作目录',
  'local_chat.office_whitelist': '本地聊天-允许的办公目录白名单',
  'local_chat.office_allow_any_workspace': '本地聊天-允许任意办公目录',
  'local_chat.office_allow_user_profile': '本地聊天-允许用户目录当办公区',
  'local_chat.voice_language': '本地聊天-语音回复语言',
  'local_chat.reply_prompt': '本地聊天-附加提示词',
  'local_chat.allow_mcp_tools': '本地聊天-允许 MCP 工具',
  'local_chat.show_tool_trace': '本地聊天-前端显示工具过程',
  // 语音合成（tts）段
  'tts.enabled': '语音合成-启用',
  'tts.provider': '语音合成-引擎类型',
  'tts.base_url': '语音合成-服务地址',
  'tts.timeout_sec': '语音合成-合成超时(秒)',
  'tts.probe_timeout_sec': '语音合成-就绪探测超时(秒)',
  'tts.cache_dir': '语音合成-缓存目录',
  'tts.ref_audio_path': '语音合成-参考音频路径',
  'tts.prompt_text': '语音合成-参考音频文本',
  'tts.prompt_lang': '语音合成-参考音频语言',
  'tts.speed': '语音合成-语速',
  'tts.streaming_mode': '语音合成-流式合成',
  'tts.translate_timeout_sec': '语音合成-翻译超时(秒)',
  'tts.default_language': '语音合成-默认语言',
  'tts.max_chars_zh': '语音合成-中文单条字数上限',
  'tts.max_chars_ja': '语音合成-日文单条字数上限',
  'tts.max_chars_en': '语音合成-英文单条字数上限',
  'tts.warmup_text': '语音合成-预热文本',
  'tts.warmup_language': '语音合成-预热语言',
  'tts.ready_wait_sec': '语音合成-等引擎就绪上限(秒)',
  'tts.startup_timeout_sec': '语音合成-引擎冷启动上限(秒)',
  'tts.engine_id': '语音合成-引擎标识',
  'tts.engine_dir': '语音合成-引擎目录',
  'tts.voices_dir': '语音合成-音色目录',
  'tts.translate_dir': '语音合成-翻译资产目录',
  'tts.translate_engine_path': '语音合成-翻译引擎路径',
  'tts.text_split_method': '语音合成-文本切分方式',
  'tts.voice_map.zh.voice': '语音合成-中文音色',
  'tts.voice_map.ja.voice': '语音合成-日文音色',
  'tts.voice_map.en.voice': '语音合成-英文音色',
  'tts.cloud_provider': '语音合成-云端引擎类型',
  'tts.cloud_vendor': '语音合成-云端服务商',
  'tts.cloud_base_url': '语音合成-云端接口地址',
  'tts.cloud_api_key': '语音合成-云端密钥',
  'tts.cloud_model': '语音合成-云端模型',
  'tts.cloud_voice_id': '语音合成-云端音色 ID',
  'tts.cloud_extra': '语音合成-云端附加参数',
  zh: '中文', ja: '日文', en: '英文',
  voice: '音色名',
  // 仪表盘
  'webui.allow_takeover': '仪表盘-端口被占用时终止旧实例',
  'webui.lunar_port': '仪表盘-适配器端口',
  // 心灵-文件下载与论坛
  'psyche.files.skip_download_hop_validation': '心灵-关闭下载逐跳校验',
  'psyche.forum.enabled': '心灵-论坛接入开关',
  'psyche.forum.base_url': '心灵-论坛站点地址',
  'psyche.forum.instance_name': '心灵-论坛实例名',
  'psyche.forum.join_code': '心灵-论坛加入码',
  'psyche.forum.account_file': '心灵-论坛账号凭证文件',
  'psyche.forum.request_timeout_sec': '心灵-论坛请求超时(秒)',
  'psyche.forum.list_limit': '心灵-论坛默认返回话题数',
  'psyche.forum.post_limit': '心灵-论坛默认返回回复数',
  console_level: '控制台级别',
  file_level: '文件级别',
  file_path: '日志文件路径',
  max_log_days: '最大日志天数',
  window_ms: '去重窗口(毫秒)',
  max_size: '最大记录数',
  forward_max_images: '转发最大图片数',
  max_observe_messages: '最多观望消息数',
  respond_cooldown_sec: '回应冷却(秒)',
  recent_window_size: '近期窗口大小(条)',
  max_recent_responds: '窗口最大回应数',
  max_consecutive_skips: '连续跳过阈值',
  urgency_threshold: '紧急度阈值(0-1)',
  buffer_size: '缓冲区大小',
  script_path: '脚本路径',
  developer_mode: '开发模式',
}

// 需要视觉缩进显示的子字段（如概率字段显示在对应栏目下一层）
export const CHILD_FIELDS = new Set([
  'personality.style_probability',
])

// 字段排序规则：某些 section 的字段需要固定顺序
const FIELD_ORDER: Record<string, string[]> = {
  bot: [
    'nickname',
    'aliases',
    'qq',
    'max_reply_len',
    'max_concurrent_messages',
  ],
  personality: [
    'base_identity',
    'default_style',
    'extra_styles',
    'style_probability',
  ],
  web_search: [
    'enabled',
    'provider',
    'api_key',
    'api_base',
    'browser_search',
    'browser_profile',
    'allow_file_download',
    'download_dir',
  ],
}

// 固定选项字段
export type OptionItem = string | { label: string; value: string }
export const FIELD_OPTIONS: Record<string, OptionItem[]> = {
  'logger.console_level': ['debug', 'info', 'warn', 'error'],
  'logger.file_level': ['debug', 'info', 'warn', 'error'],
  'hook.mode': ['blacklist', 'whitelist'],
  'web_search.provider': [
    { label: '本地抓取（默认）', value: 'scrape' },
    { label: '自动选择平台', value: 'auto' },
    { label: 'DeepSeek', value: 'deepseek' },
    { label: 'Kimi（月之暗面）', value: 'kimi' },
    { label: '智谱 GLM', value: 'zhipu' },
  ],
  'local_chat.memory_scope': [
    { label: '仅本地会话', value: 'isolated' },
    { label: '同一用户跨会话', value: 'user_shared' },
    { label: '允许跨群经历', value: 'global_shared' },
  ],
  'local_chat.dispatch_mode': [
    { label: 'steer：插入当前回合', value: 'steer' },
    { label: 'collect：攒起来一起处理', value: 'collect' },
    { label: 'followup：当前回合后处理', value: 'followup' },
    { label: 'interrupt：打断当前回合', value: 'interrupt' },
  ],
  'local_chat.voice_language': [
    { label: '中文', value: 'zh' },
    { label: '日文', value: 'ja' },
    { label: '英文', value: 'en' },
  ],
  'tts.provider': [
    { label: '本地 HTTP 引擎', value: 'local' },
    { label: 'OpenAI 兼容接口', value: 'openai' },
  ],
  'tts.default_language': [
    { label: '中文', value: 'zh' },
    { label: '日文', value: 'ja' },
    { label: '英文', value: 'en' },
  ],
  'tts.prompt_lang': [
    { label: '中文', value: 'zh' },
    { label: '日文', value: 'ja' },
    { label: '英文', value: 'en' },
  ],
  'tts.warmup_language': [
    { label: '中文', value: 'zh' },
    { label: '日文', value: 'ja' },
    { label: '英文', value: 'en' },
  ],
}

// 字段描述
export const FIELD_DESCRIPTIONS: Record<string, string> = {
  'web_search.enabled': '联网搜索总开关。搜索引擎/召回/语义相关门/深度研究等内部参数已硬编码默认值，无需配置',
  'web_search.provider': '检索方式：本地抓取（默认，不用填密钥）；DeepSeek / Kimi / 智谱 GLM 走平台搜索接口；自动选择会按 DeepSeek → Kimi → 智谱的顺序找可用密钥。',
  'web_search.api_key': '平台搜索接口的密钥。留空时会读取平台环境变量（DEEPSEEK_API_KEY / MOONSHOT_API_KEY / ZHIPU_API_KEY），或复用已配置的同平台 provider 密钥。',
  'web_search.api_base': '接口地址，只有走自定义网关时才需要填；留空会按所选平台使用官方地址。',
  'web_search.browser_search': '用本机真实浏览器打开搜索结果页再解析（默认开）。比纯 HTTP 更接近真人看到的结果，但首次搜索会慢几秒。',
  'web_search.browser_profile': '浏览器用户目录，用来保留 Cookie 和会话；留空则每次启动都用临时目录。',

  // 心灵
  'psyche.enabled': '心灵总开关的初始值：只在数据库第一次建记录时生效，之后以心灵页上的开关为准。',
  'psyche.heartbeat_sec': '本地心跳间隔。每跳只更新无聊/好奇/社交/表达/精力，不调用模型，所以可以很小（默认 10 秒）。改这个值需要重启程序。',
  'psyche.auto_watch': '是否允许她自己决定去看 B 站；关掉后只能手动让她看。具体看什么、什么时候看仍由思考决定。',
  'psyche.auto_watch_interval_sec': '两次"驱力唤醒思考"之间至少隔多久（秒），防止一分钟内反复思考。1800 = 30 分钟。',
  'psyche.drive_threshold': '无聊或好奇涨到多少（0~1）会唤醒一次思考；要不要看、看不看 B 站由那次思考自己决定。0.75 大概几小时；0.01 适合测试。',
  'psyche.think_interval_sec': '没人说话时，多久让她自己安静想一次（秒）。2700 = 45 分钟；只在醒着、没在忙、没在看视频时才会想。',
  'psyche.think_max_per_hour': '一小时内最多思考几次，防止频繁调用模型烧 token。',
  'psyche.daily_token_budget': '心灵自己每天最多花多少 token。到 80% 在心灵页提示，到 100% 只停自主行为（思考/看片/听歌/读网页/日记），聊天和手动触发不受影响，次日自动重置。',
  'psyche.office_task_budget': '单个办公任务最多花多少 token（默认 60000）。预算只是兜底：任务该在“不再欠工作”时收尾，不要为了用完预算反复绕圈。',
  'psyche.office_max_segments': '手动续跑同一件事时最多分几段（默认 6，上限 20）。办公任务本身只跑一轮就交报告，是否续跑由人决定。',
  'psyche.wish_auto_advance': '闲下来时，允不允许她自己把未完成的愿望往前推一轮（默认开）。同一愿望两轮之间至少隔 30 分钟，一天最多 3 轮；有任务在跑或预算不够时不开新一轮。',
  'psyche.consecutive_failures': '同一个动作连续失败几次后开始退避：1 小时 / 2 小时 / 4 小时封顶。避免一整天反复撞同一堵墙。',
  'psyche.diary_min_importance': '今天攒下的念头重要度加起来到这个数，就压成一篇日记（一条念头约 0.5）。4 大约等于 8 条念头；调成 0.1 方便立刻测试。',
  'psyche.web.enabled': '是否允许她自己上网：读群里发过的网页链接，或按自己的兴趣搜话题。只访问公开 http/https 页面，不读内网和二进制文件。不限次数；关掉后思考里不会出现这个动作。',
  'psyche.files.enabled': '是否允许她处理群里的文件链接：下载到自己的家目录、解压、翻目录、读文本。关掉后这类链接不会进待看，思考里也不会出现这个动作。',
  'psyche.files.home_dir': '她自己的家目录，下载/解压/读文件都只能在这里面发生。默认 YaraFlow/data/agent_home。',
  'psyche.files.terminal': '允许她用本机的 curl / 7z / tar 做下载和解压。命令是 argv 直调，不经过 shell；关掉后文件功能只剩翻目录和读已有文本。',
  'psyche.files.max_download_mb': '单个文件下载上限（MB）。超过会直接拒绝并删掉，防止她下一堆大文件把磁盘塞满。',
  'psyche.music.enabled': '是否允许她自己听歌：打开网易云音乐的公开歌单/歌词/热评，再去 B 站找同一首歌的 MV/翻唱和评论，写成"在哪听、听了什么、什么感受"。不使用本机音乐扩展，也不播放音频。可以自己按关键词搜歌、也可以随便听；不限次数，关掉后思考里不会出现这个动作。',
  'psyche.media.enabled': '真听真看：看 B 站时从整段视频均匀抽帧、听歌时从开头/中段/结尾各取一段音频，交给全模态（omni）模型。程序自带 ffmpeg，不需要另外安装；失败会自动退回纯文字总结。',
  'psyche.media.video_seconds': '最多"看"视频的前多少秒；0 = 看整段视频（超过 30 分钟才截断）。',
  'psyche.media.video_frames': '整段视频均匀抽多少帧。12 帧约 1.3k tokens，能覆盖开头到结尾；调大前先确认 8k 上下文和显存。',
  'psyche.media.audio_seconds': '每次"听"歌一共取多少秒真实音频，从开头/中段/结尾各取三分之一拼接，60 秒约 1.9MB。',
  'psyche.speak.enabled': '是否允许她自己开口（没人问她也会说）。关掉后只有被叫到才说话。',
  'psyche.speak.per_group_daily': '每个群每天最多主动说几次，防止在一个群里刷屏。',
  'psyche.speak.global_daily': '所有群加起来每天最多主动说几次，是最后一道总闸。',
  'psyche.speak.min_interval_sec': '同一个群两次主动发言至少隔多久（秒），1800 = 30 分钟。',
  'psyche.speak.expression_threshold': '表达欲涨到多少（0~1）她才会想主动开口。0.75 需要攒几个小时；调成 0.05 方便测试。',
  'psyche.speak.max_len': '主动发言单条最多多少字。默认 60；允许平淡，短一点比硬凑热闹好。',
  'psyche.speak.max_emoji': '单条最多几个 emoji。默认 1；0 也按默认 1 处理，-1 表示不限。',
  'psyche.speak.repeat_window': '拿最近几条自己说过的话做 3-gram/LCS 复读比对。默认 5。',
  'psyche.speak.repeat_threshold': '复读重合比例超过多少就重写（0~1，默认 0.25）。调低更严格，调高更宽松。',
  'psyche.speak.banned_phrases': '套话黑名单，命中就重写。留空使用内置默认（这波属于是/哈哈哈/笑死/真的是/绷不住 等）。',
  'psyche.sleep.enabled': '睡觉开关。关掉后半夜也保持清醒，驱力照常累积；开着才按下面的睡眠时间冻结驱力。',
  'psyche.sleep.start': '睡眠开始时间（24 小时制，如 23:30）。睡眠期间不自主看视频、不思考，只会慢慢恢复精力。',
  'psyche.sleep.end': '睡眠结束时间（如 07:30），到点醒来。',
  'psyche.bilibili.max_danmaku': '看一个视频时最多抽取多少条弹幕当参考。这不是阈值，不影响要不要看，只是写总结时的样本量。',
  'psyche.bilibili.max_comments': '看一个视频时最多抽取多少条热门评论当参考。',
  'psyche.bilibili.cover_vision': '是否下载视频封面交给视觉模型描述一句话。关掉可以省一次视觉调用，总结仍照常做。',
  'psyche.bilibili.subtitles': '看视频时优先读 B 站官方字幕（有登录 cookie 更容易拿到 AI 字幕）。有字幕最准也最省；没有字幕轨会自动退回弹幕/热评/抽帧。',
  'psyche.bilibili.learn_notes': '允许白名单成员在 B 站评论区/@ 里明确要求“学习/总结/整理成笔记”时，深度看片并写一份 life/notes 下的学习笔记。自主刷视频、普通回复都不会写；白名单没配或这里关掉时，评论区说“学习”也不会触发。',
  'psyche.bilibili.request_timeout_sec': '单个 B 站接口请求的超时时间（秒）。网络慢时可以调大，调小会更容易失败。',
  'psyche.bilibili.enabled': '别人在 B 站 @ 她、或回复她的评论时，让她知道。关掉后不轮询 B 站消息，也不会出现回复/评论动作；这个字段来自 psyche.bilibili.social.enabled。',
  'psyche.bilibili.account.sessdata': 'B 站账号的 SESSDATA，从浏览器 F12 → Application → Cookies → bilibili.com 复制。没有它就不能感知 @/回复。',
  'psyche.bilibili.account.bili_jct': 'B 站账号的 bili_jct（CSRF token），发评论和删除评论都要用。',
  'psyche.bilibili.account.buvid3': 'B 站的风控指纹 buvid3；留空程序会自己取匿名指纹，填账号的更稳。',
  'psyche.bilibili.account.dede_user_id': 'B 站账号的 uid（DedeUserID），填了更容易判断哪条评论是她自己发的。',
  'psyche.bilibili.account.cookie': '可选：把浏览器 F12 → Network 里任意 api.bilibili.com 请求的整段 Cookie 粘到这里，会覆盖上面的单项并带上完整指纹。WebUI 的「扫码登录」成功后会自动写入。',
  'psyche.bilibili.social.enabled': '别人在 B 站 @ 她、或回复她的评论时，让她知道。关掉后不轮询，也不会注册回复/评论动作。',
  'psyche.bilibili.social.poll_min_sec': '通知轮询的最短间隔。每轮会在最短和最长之间随机等一次，避免固定节奏被风控。',
  'psyche.bilibili.social.poll_max_sec': '通知轮询的最长间隔。默认 3600 = 1 小时。',
  'psyche.bilibili.social.require_approval': '主动评论 / @ 人之前先放进待确认队列，等你点头再发；回复别人不受这条限制。',
  'psyche.bilibili.social.test_mode': '测试模式：所有发出的评论/回复都打上测试标记，心灵页可以一键删除清理。',
  'psyche.bilibili.social.min_comment_interval_sec': '两次 B 站写操作之间至少隔多少秒，防止连续刷评论。',
  'psyche.bilibili.social.mention_whitelist': '允许她主动 @ 的人，每项写 mid、name、relation。平时在心灵页「B站互动」里直接编辑更方便；mid 可以留空，只写名字也能按名字 @。',
  // 配置页实际生成的字段路径（嵌套结构会被压平）
  'psyche.bilibili.sessdata': 'B 站账号的 SESSDATA，从浏览器 F12 → Application → Cookies → bilibili.com 复制。没有它就不能感知 @/回复。',
  'psyche.bilibili.bili_jct': 'B 站账号的 bili_jct（CSRF token），发评论和删除评论都要用。',
  'psyche.bilibili.buvid3': 'B 站的风控指纹 buvid3；留空程序会自己取匿名指纹，填账号的更稳。',
  'psyche.bilibili.dede_user_id': 'B 站账号的 uid（DedeUserID），填了更容易判断哪条评论是她自己发的。',
  'psyche.bilibili.poll_min_sec': '通知轮询的最短间隔。每轮会在最短和最长之间随机等一次，避免固定节奏被风控。',
  'psyche.bilibili.poll_max_sec': '通知轮询的最长间隔。默认 3600 = 1 小时。',
  'psyche.bilibili.require_approval': '主动评论 / @ 人之前先放进待确认队列，等你点头再发；回复别人不受这条限制。',
  'psyche.bilibili.test_mode': '测试模式：所有发出的评论/回复都打上测试标记，心灵页可以一键删除清理。',
  'psyche.bilibili.min_comment_interval_sec': '两次 B 站写操作之间至少隔多少秒，防止连续刷评论。',
  'psyche.bilibili.mention_whitelist': '允许她主动 @ 的人。建议直接到心灵页「B站互动」里编辑；这里保留了原始 YAML 形式。',
}

// 记忆系统里偏内部/性能的参数：默认折叠隐藏，放进"更多内部参数"里，减轻普通用户视觉负担
export const MEMORY_ADVANCED_PREFIXES = [
  'memory.embedding_dim',
  'memory.episode_decay_days',
]

export function isMemoryAdvancedPath(path: string): boolean {
  return MEMORY_ADVANCED_PREFIXES.some((p) => path === p || path.startsWith(p + '.'))
}

// 回复门控里偏内部/节流的参数：并入"聊天"标签页后折叠进更多内部参数，
// 显眼处只保留回应冷却、沉默唤醒这两项。
export const GATE_ADVANCED_PATHS = new Set([
  'timing_gate.max_observe_messages',
  'timing_gate.recent_window_size',
  'timing_gate.max_recent_responds',
  'timing_gate.urgency_threshold',
])
export function isGateAdvancedPath(path: string): boolean {
  return GATE_ADVANCED_PATHS.has(path)
}

// 计算行缩进
function getIndent(line: string): number {
  let n = 0
  while (n < line.length && (line[n] === ' ' || line[n] === '\t')) n++
  return n
}

// 解析 YAML 为分组可视化配置
export function parseYamlToSections(yaml: string): YamlSection[] {
  const sections: YamlSection[] = []
  const lines = yaml.split('\n')
  let currentSection: YamlSection | null = null

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]
    const trimmed = line.trim()
    if (!trimmed || trimmed.startsWith('#')) continue

    let indent = getIndent(line)

    // 顶层 section 或多行文本字段
    if (indent === 0 && (trimmed.endsWith(':') || /^\w[\w_]*:\s*\|/.test(trimmed))) {
      const topMatch = line.match(/^(\w[\w_]*):\s*(.*)$/)
      if (!topMatch) continue
      const sectionName = topMatch[1]
      const sectionVal = topMatch[2].trim()

      // 多行文本顶层字段
      if (sectionVal === '|') {
        const titleCN = SECTION_LABELS[sectionName] || sectionName
        currentSection = { title: sectionName, titleCN, fields: [] }
        sections.push(currentSection)

        let j = i + 1
        let multiVal = ''
        while (j < lines.length) {
          const nextLine = lines[j]
          let nextIndent = getIndent(nextLine)
          if (nextIndent === 0 && nextLine.trim() && !nextLine.trim().startsWith('#')) break
          multiVal += (multiVal ? '\n' : '') + nextLine.trim()
          j++
        }
        const fieldPath = sectionName
        const label = FIELD_LABELS[fieldPath] || SECTION_LABELS[sectionName] || sectionName.replace(/_/g, ' ')
        currentSection.fields.push({ path: fieldPath, label, value: multiVal, isLong: true })
        i = j - 1
        continue
      }

      // 普通 section
      const titleCN = SECTION_LABELS[sectionName] || sectionName
      currentSection = { title: sectionName, titleCN, fields: [] }
      sections.push(currentSection)
      continue
    }

    if (currentSection) {
      // 检测子节标题
      const isSubsection =
        trimmed.endsWith(':') &&
        !trimmed.includes(' ', trimmed.indexOf(':') + 1) &&
        i + 1 < lines.length &&
        (() => {
          const nextLine = lines[i + 1]
          let nextIndent = getIndent(nextLine)
          return nextIndent > indent && nextLine.trim() !== '' && !nextLine.trim().startsWith('#')
        })()

      if (isSubsection) {
        const subName = trimmed.slice(0, -1)
        let j = i + 1
        while (j < lines.length) {
          const childLine = lines[j]
          let childIndent = getIndent(childLine)
          if (childIndent <= indent) break
          const childTrimmed = childLine.trim()
          if (childTrimmed && !childTrimmed.startsWith('#')) {
            const childMatch = childLine.match(/^\s*(\w[\w_]*):\s*(.*)$/)
            if (childMatch) {
              if (childTrimmed.endsWith(':') && !childMatch[2]?.trim()) {
                const nextLine = lines[j + 1]
                if (nextLine) {
                  let nextIndent = getIndent(nextLine)
                  if (nextIndent > childIndent) {
                    // 子键下还有更深缩进的嵌套结构（如数组），跳过该行并继续推进，
                    // 否则 continue 会跳过循环末尾的 j++ 导致死循环
                    j++
                    continue
                  }
                }
              }
              let childVal = childMatch[2]?.trim() || ''
              const childKey = childMatch[1]
              const childPath = currentSection.title + '.' + subName + '.' + childKey
              const childLabel = FIELD_LABELS[childPath] || FIELD_LABELS[childKey] || childKey.replace(/_/g, ' ')
              const childIsLong =
                childKey === 'base_identity' ||
                childKey === 'default_style' ||
                childKey === 'behavior_rules' ||
                childKey === 'vision_rules'
              if (
                (childVal.startsWith('"') && childVal.endsWith('"')) ||
                (childVal.startsWith("'") && childVal.endsWith("'"))
              ) {
                childVal = childVal.slice(1, -1)
              }
              currentSection.fields.push({ path: childPath, label: childLabel, value: childVal, isLong: childIsLong })
            }
          }
          j++
        }
        i = j - 1
      } else {
        // 普通字段
        const match = line.match(/^\s*(\w[\w_]*):\s*(.*)$/)
        if (match) {
          const fieldKey = match[1]
          let val = match[2].trim()
          if (
            val === '' &&
            trimmed.endsWith(':') &&
            (i + 1 >= lines.length || lines[i + 1].trim() === '' || lines[i + 1].trim().startsWith('#'))
          ) {
            i++
            continue
          }
          const fieldPath = currentSection.title + '.' + fieldKey
          const label = FIELD_LABELS[fieldPath] || FIELD_LABELS[fieldKey] || fieldKey.replace(/_/g, ' ')
          const isLong =
            val.length > 60 ||
            fieldKey === 'base_identity' ||
            fieldKey === 'default_style' ||
            fieldKey === 'behavior_rules' ||
            fieldKey === 'vision_rules' ||
            fieldKey === 'describe_prompt'
          if ((val.startsWith('"') && val.endsWith('"')) || (val.startsWith("'") && val.endsWith("'"))) {
            val = val.slice(1, -1)
          }
          // 多行字符串
          if (val === '|') {
            let j = i + 1
            let multiVal = ''
            const baseIndent = indent + 2
            while (j < lines.length) {
              const nextLine = lines[j]
              let nextIndent = getIndent(nextLine)
              if (nextIndent < baseIndent && nextLine.trim()) break
              multiVal += (multiVal ? '\n' : '') + nextLine.slice(nextIndent)
              j++
            }
            i = j - 1
            val = multiVal
          }
          currentSection.fields.push({ path: fieldPath, label, value: val, isLong })
        }
      }
    }
  }

  // 应用字段排序规则
  for (const section of sections) {
    const order = FIELD_ORDER[section.title]
    if (order) {
      const orderMap: Record<string, number> = {}
      for (let i = 0; i < order.length; i++) {
        orderMap[order[i]] = i
      }
      section.fields.sort((a, b) => {
        // 取 section 名之后的子路径第一段（如 web_search.download_dir → download_dir）
        const aKey = a.path.replace(section.title + '.', '').split('.')[0] || ''
        const bKey = b.path.replace(section.title + '.', '').split('.')[0] || ''
        const aOrder = orderMap[aKey] ?? order.length
        const bOrder = orderMap[bKey] ?? order.length
        return aOrder - bOrder
      })
    }
  }

  return sections
}

// 根据路径设置值（支持任意深度嵌套和顶层字段）
export function setValueInYAML(rawContent: string, path: string, value: string): string {
  const lines = rawContent.split('\n')
  const parts = path.split('.')
  let found = false

  // 顶层字段
  if (parts.length === 1) {
    for (let i = 0; i < lines.length; i++) {
      const trimmed = lines[i].trim()
      if (getIndent(lines[i]) === 0 && trimmed.startsWith(parts[0] + ':')) {
        if (value.includes('\n')) {
          lines[i] = `${parts[0]}: |`
          let j = i + 1
          while (j < lines.length) {
            const nextIndent = getIndent(lines[j])
            if (nextIndent === 0 && lines[j].trim()) break
            j++
          }
          lines.splice(i + 1, j - i - 1, ...value.split('\n').map((v) => `  ${v}`))
        } else {
          const formattedVal =
            value.includes(' ') || value.includes('#') || value.includes(':') ? `"${value}"` : value
          lines[i] = `${parts[0]}: ${formattedVal}`
          let k = i + 1
          while (k < lines.length) {
            const nextIndent = getIndent(lines[k])
            if (nextIndent === 0 && lines[k].trim()) break
            k++
          }
          if (k > i + 1) {
            lines.splice(i + 1, k - i - 1)
          }
        }
        found = true
        break
      }
    }
    if (!found) {
      if (value.includes('\n')) {
        lines.push('', `${parts[0]}: |`, ...value.split('\n').map((v) => `  ${v}`))
      } else {
        const formattedVal =
          value.includes(' ') || value.includes('#') || value.includes(':') ? `"${value}"` : value
        lines.push('', `${parts[0]}: ${formattedVal}`)
      }
    }
    return lines.join('\n')
  }

  // 嵌套字段
  let depth = 0
  let expectedIndent = 0
  let targetLine = -1

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]
    const trimmed = line.trim()
    if (!trimmed || trimmed.startsWith('#')) continue
    const indent = getIndent(line)

    if (depth > 0 && indent < expectedIndent && trimmed) {
      break
    }

    if (depth === 0) {
      if (indent === 0 && trimmed === parts[0] + ':') {
        depth = 1
        expectedIndent = 2
      }
      continue
    }

    const fieldMatch = line.match(/^\s*(\w[\w_]*):\s*(.*)$/)
    if (!fieldMatch || fieldMatch[1] !== parts[depth]) continue

    const fieldVal = fieldMatch[2].trim()

    if (depth === parts.length - 1) {
      targetLine = i
      found = true
      break
    }

    if (fieldVal === '' && i + 1 < lines.length) {
      const nextIndent = getIndent(lines[i + 1])
      if (nextIndent > indent && lines[i + 1].trim() && !lines[i + 1].trim().startsWith('#')) {
        depth++
        expectedIndent = indent + 2
        continue
      }
    }
  }

  // 写回修改
  if (found && targetLine >= 0) {
    const targetIndent = getIndent(lines[targetLine])
    const fieldName = parts[parts.length - 1]

    if (value.includes('\n')) {
      lines[targetLine] = ' '.repeat(targetIndent) + `${fieldName}: |`
      let j = targetLine + 1
      while (j < lines.length) {
        const nextIndent = getIndent(lines[j])
        if (nextIndent <= targetIndent && lines[j].trim()) break
        j++
      }
      lines.splice(
        targetLine + 1,
        j - targetLine - 1,
        ...value.split('\n').map((v) => ' '.repeat(targetIndent + 2) + v),
      )
    } else {
      let formattedVal = value
      if (value === 'true' || value === 'false' || (!isNaN(Number(value)) && value !== '')) {
        // 布尔/数字保持原样
      } else if (value.includes(' ') || value.includes('#') || value.includes(':')) {
        formattedVal = `"${value}"`
      }
      lines[targetLine] = ' '.repeat(targetIndent) + `${fieldName}: ${formattedVal}`
      let k = targetLine + 1
      while (k < lines.length) {
        const nextIndent = getIndent(lines[k])
        if (nextIndent <= targetIndent && lines[k].trim()) break
        k++
      }
      if (k > targetLine + 1) {
        lines.splice(targetLine + 1, k - targetLine - 1)
      }
    }
  }

  // 字段不存在则追加
  if (!found) {
    const fieldName = parts[parts.length - 1]
    let sectionEnd = lines.length
    let inSection = false
    for (let i = 0; i < lines.length; i++) {
      const trimmed = lines[i].trim()
      const indent = getIndent(lines[i])
      if (indent === 0 && trimmed === parts[0] + ':') {
        inSection = true
        continue
      }
      if (inSection && indent === 0 && trimmed) {
        sectionEnd = i
        break
      }
    }

    if (value.includes('\n')) {
      const insertLines = [`  ${fieldName}: |`, ...value.split('\n').map((v) => `    ${v}`)]
      lines.splice(sectionEnd, 0, ...insertLines)
    } else {
      let formattedVal = value
      if (value === 'true' || value === 'false' || (!isNaN(Number(value)) && value !== '')) {
        // 保持原样
      } else if (value.includes(' ') || value.includes('#') || value.includes(':')) {
        formattedVal = `"${value}"`
      }
      lines.splice(sectionEnd, 0, `  ${fieldName}: ${formattedVal}`)
    }
  }

  return lines.join('\n')
}
