package Musician

// type.go 音乐 MV 的对外结果、创作蓝图与分镜绘制接口。

import (
	"context"

	"LunarSubsystem/LunarHarness/engine/lyricsync"
)

// Result 一次音乐创作的产物。
type Result struct {
	// Title 作品标题
	Title string
	// Mode 创作形态：mv / song / instrumental
	Mode string
	// Description 推送卡片上的一行描述
	Description string
	// Duration 整曲时长（秒）
	Duration float64
	// AudioURL 前端可直接播放的音频地址
	AudioURL string
	// MVURL MV 页面的 /file/read 地址
	MVURL string
	// MVPath MV 页面相对 local_data 的路径
	MVPath string
	// MVHandle MV 页面的资源句柄（登记失败时为空）
	MVHandle string
	// Handles 回传给对话者的文件句柄（仅 MV 页面）
	Handles []string
	// Lyrics 歌词正文行（不含结构标签）
	Lyrics []string
	// LyricTimeline 带演唱时间轴的歌词行：前端据此做同步高亮与滚动。
	// 纯音乐为空；纯演唱与 MV 都会先强制对齐，对齐失败时退回估算时间轴。
	LyricTimeline []lyricsync.Line
	// ShotCount 实际绘制的分镜数量
	ShotCount int
	// Summary 回传给对话者的作品介绍
	Summary string
}

// mvPlan 一次音乐创作的蓝图：形态、歌词、音乐描述、调参与分镜脚本。
type mvPlan struct {
	// Mode 创作形态：mv（完整 MV）/ song（纯演唱）/ instrumental（纯音乐）
	Mode string `json:"mode"`
	// Title 中文曲名
	Title string `json:"title"`
	// Caption 英文音乐描述
	Caption string `json:"caption"`
	// Lyrics 带结构标签的歌词
	Lyrics string `json:"lyrics"`
	// Style 中文风格短语
	Style string `json:"style"`
	// Mood 中文情绪词
	Mood string `json:"mood"`
	// Vocal 人声类型
	Vocal string `json:"vocal"`
	// Summary 一句话作品介绍
	Summary string `json:"summary"`
	// Duration 目标时长（秒）
	Duration float64 `json:"duration"`
	// Steps 扩散步数
	Steps int `json:"steps"`
	// LMCfg 语言模型引导强度
	LMCfg float64 `json:"lm_cfg"`
	// LMTopK 语言模型采样范围
	LMTopK int `json:"lm_top_k"`
	// DitCfg DiT 引导强度
	DitCfg float64 `json:"dit_cfg"`
	// PeakClip 峰值裁剪
	PeakClip int `json:"peak_clip"`
	// Seed -1 表示随机
	Seed int64 `json:"seed"`
	// Cast 全片人物设定：先定人设再写分镜，逐帧绘制都以它为准
	Cast []CastMember `json:"cast"`
	// Shots 分镜脚本
	Shots []shotPlan `json:"shots"`

	// Lines 解析后的歌词正文行与时间轴（不参与 JSON）
	Lines []lyricLine `json:"-"`
	// Tail 最后一行之后的器乐段权重（不参与 JSON）
	Tail float64 `json:"-"`
}

// CastMember 全片人物设定中的一位角色。
type CastMember struct {
	// Name 角色名（歌词与分镜中使用）
	Name string `json:"name"`
	// Role 身份与在故事中的作用
	Role string `json:"role"`
	// Look 固定外观：性别、年龄感、发型发色、瞳色、服装、体态、标志物与主色；
	// 月华与琉璃留空，由绘制模块套用内置形象。
	Look string `json:"look"`
}

// shotPlan LLM 给出的单幅分镜脚本。
type shotPlan struct {
	// Line 该分镜从第几句歌词正文开始（1 起算）
	Line int `json:"line"`
	// Prompt 英文画面描述
	Prompt string `json:"prompt"`
	// Style 中文画风短语
	Style string `json:"style"`
}

// lyricLine 解析后的一行歌词及其在整曲中的时间位置。
type lyricLine struct {
	// Index 正文行号（1 起算）
	Index int
	// Text 歌词正文
	Text string
	// Section 所属结构段（如 verse / chorus）
	Section string
	// SectionLabel 结构段的中文标签
	SectionLabel string
	// ShowSection 是否为本段第一行（用于展示段名）
	ShowSection bool
	// Lead 本行之前的器乐段权重
	Lead float64
	// Weight 本行演唱权重
	Weight float64
	// Start 本行开始时间（秒）
	Start float64
	// End 本行结束时间（秒）
	End float64
}

// ShotImageRequest 向绘制链请求一幅 MV 分镜。
type ShotImageRequest struct {
	// Prompt 英文画面描述
	Prompt string
	// Style 中文画风短语
	Style string
	// Cast 全片人物设定：绘制层按角色库解析成统一外观
	Cast []CastMember
	// Previous 上一帧画面：用于承接构图、光色与人物状态
	Previous string
	// Folder 作品输出文件夹（图片落在 multimedia/generated/<Folder>）
	Folder string
	// Index 分镜序号（从 0 开始）
	Index int
}

// ShotImageResult 绘制链返回的单幅分镜。
type ShotImageResult struct {
	// Handle 图片资源句柄
	Handle string
	// Summary 绘制链的可读小结
	Summary string
}

// ImageHook 分镜绘制出口：由宿主注入，复用演绎链的静默绘制通道。
// 未注入时音乐 MV 无法产出分镜，Perform 会直接报错。
var ImageHook func(ctx context.Context, req ShotImageRequest) (ShotImageResult, error)
