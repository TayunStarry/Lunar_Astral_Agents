package Musician

// variable.go 音乐创作智能体的提示词、角色标签、创作形态、产物路径与调参缺省值。

import (
	"LunarSubsystem/LunarHarness/protocol/agentbase"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

const (
	// module 日志模块名
	module = "Musician"
	// roleLabel 推理实况与请求头角色标签
	roleLabel = agentinfo.NameMusician
	// systemPromptPath 音乐 MV 导演提示词（相对 prompts/）；分段创作不可用时的单次兜底
	systemPromptPath = "musicianRole.md"
	// architectPromptPath 曲式设计提示词：形态、曲式分段、音乐描述与调参
	architectPromptPath = "songArchitect.md"
	// lyricistPromptPath 歌词书写提示词：按曲式分段写满整曲歌词
	lyricistPromptPath = "musicLyricist.md"
	// castPromptPath 人设设定提示词：MV 全片人物设定
	castPromptPath = "musicCastDesigner.md"
	// shotPromptPath 分镜设计提示词：按歌词行号锚定分镜
	shotPromptPath = "musicShotDirector.md"
	// retryAttempts 输出陷入重复时的总尝试次数（含首次）
	retryAttempts = 2
	// toolMusicMV 音乐生成能力名（控制台工具目录展示用）
	toolMusicMV = "minimax_music3"

	// agentIDArchitect 曲式设计智能体标识（独立 KV 快照的 cache_key）
	agentIDArchitect = "music_architect"
	// agentIDLyricist 歌词书写智能体标识
	agentIDLyricist = "music_lyricist"
	// agentIDCast 人设设定智能体标识
	agentIDCast = "music_cast"
	// agentIDShot 分镜设计智能体标识
	agentIDShot = "music_shot"

	// modeMV 完整音乐 MV：整曲 + 分镜 + HTML 页面
	modeMV = "mv"
	// modeSong 纯演唱：整曲 + 歌词，不绘制分镜
	modeSong = "song"
	// modeInstrumental 纯音乐：无人声整曲，不绘制分镜
	modeInstrumental = "instrumental"
	// instrumentalLyrics 纯音乐交给 Music 3 的结构标签（原生要求歌词非空）
	instrumentalLyrics = "[intro]\n[instrumental]\n[outro]"
	// defaultInstrumentalCaption 纯音乐兜底英文音乐描述（不含人声）
	defaultInstrumentalCaption = "A cinematic instrumental piece with warm piano, airy strings, soft synth pads and gentle percussion, slow luminous build, polished production, no vocals."

	// imageOutputRoot 分镜图片输出根目录（相对 local_data）
	imageOutputRoot = "multimedia/generated"
	// docRootRel MV 页面相对 local_data 的根目录
	docRootRel = "documents/lens"
	// docDisplayRoot MV 页面写入时的根（FileEditor 自动落到 documents 下）
	docDisplayRoot = "lens"
	// docFileExt MV 页面扩展名
	docFileExt = ".html"
	// audioFileExt 单曲产物扩展名（整曲固定 WAV）
	audioFileExt = ".wav"

	// maxShots 单次 MV 最多绘制的分镜数（控制耗时与显存占用）。
	// 300 秒的曲子按每幅 25 秒计需要 12 幅，少于这个数就只能靠一幅画面硬撑一整段。
	maxShots = 12
	// shotSeconds 每幅分镜覆盖的目标秒数（据此推算分镜数量）
	shotSeconds = 25.0
	// minShots / fallbackShotCount 分镜数量上下限
	minShots = 4
	// lyricSecondsPerLine 一行歌词的演唱时长基准（用于反推整曲需要多少行）
	lyricSecondsPerLine = 5.5
	// minLyricLines / maxLyricLines 歌词行数的上下限
	minLyricLines = 12
	maxLyricLines = 64
	// lyricHalfSplit 歌词分两次写：前半 / 后半按行数对半切
	lyricHalfSplit = 2
	// defaultDuration 缺省整曲时长（秒）。需求未点明时长时一律按 300 秒；
	// 模型自己写的更短数值不采纳，非必要不缩短。
	defaultDuration = 300.0
	// minDuration 需求明确要求时的下限（再短就唱不完一段完整歌词）
	minDuration = 30.0
	// maxDuration Music 3 的原生上限（秒）
	maxDuration = 360.0
	// defaultSteps 缺省扩散步数
	defaultSteps = 30
	// defaultLMCfg 缺省语言模型引导强度
	defaultLMCfg = 1.5
	// defaultLMTopK 缺省语言模型采样范围
	defaultLMTopK = 50
	// defaultDitCfg 缺省 DiT 引导强度
	defaultDitCfg = 1.7
	// defaultPeakClip 缺省峰值裁剪
	defaultPeakClip = 10
	// defaultStyle 缺省风格
	defaultStyle = "电影流行"
	// defaultMood 缺省情绪
	defaultMood = "克制"
	// defaultVocal 缺省人声
	defaultVocal = "女声"
)

// agent 音乐创作智能体的统一基座（流式调用、实况登记与重试）。
var agent = agentbase.NewAgent(agentbase.AgentConfig{
	ID:    agentID,
	Label: roleLabel,
})

// 分段创作各自的智能体基座：一段一件事，各自持独立标识，
// 让「系统提示词 + 工具」这段前缀在引擎里能单独命中一份 KV 快照。
var (
	architectAgent = agentbase.NewAgent(agentbase.AgentConfig{
		ID:    agentIDArchitect,
		Label: agentinfo.NameMusicArchitect,
	})
	lyricistAgent = agentbase.NewAgent(agentbase.AgentConfig{
		ID:    agentIDLyricist,
		Label: agentinfo.NameMusicLyricist,
	})
	castAgent = agentbase.NewAgent(agentbase.AgentConfig{
		ID:    agentIDCast,
		Label: agentinfo.NameMusicCast,
	})
	shotAgent = agentbase.NewAgent(agentbase.AgentConfig{
		ID:    agentIDShot,
		Label: agentinfo.NameMusicShot,
	})
)
