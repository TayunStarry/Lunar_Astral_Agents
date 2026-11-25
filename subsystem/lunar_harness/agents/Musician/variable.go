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
	// systemPromptPath 音乐 MV 导演提示词（相对 prompts/）
	systemPromptPath = "musicianRole.md"
	// retryAttempts 输出陷入重复时的总尝试次数（含首次）
	retryAttempts = 2
	// toolMusicMV 音乐生成能力名（控制台工具目录展示用）
	toolMusicMV = "minimax_music3"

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

	// maxShots 单次 MV 最多绘制的分镜数（控制耗时与显存占用）
	maxShots = 8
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
