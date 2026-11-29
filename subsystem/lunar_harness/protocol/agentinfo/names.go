package agentinfo

// names.go 全部 Go 智能体显示名的唯一来源。
//
// 工具目录、数据导出与推理实况都从这里取名字，禁止在业务包内
// 再写中文显示名。多数名字为四个汉字；「记忆整理」为三字，「分镜规划-*」
// 为同一智能体家族的分阶段角色名，统一使用「家族-阶段」格式。

const (
	// NameVision 视觉理解
	NameVision = "视觉理解"
	// NameArchiveOps 归档操作
	NameArchiveOps = "归档操作"
	// NameDocumentReader 文献解析
	NameDocumentReader = "文献解析"
	// NameFileEditor 文件编辑
	NameFileEditor = "文件编辑"
	// NameWishManager 愿望管理
	NameWishManager = "愿望管理"
	// NameDialogueBridging 通讯桥接
	NameDialogueBridging = "通讯桥接"
	// NameMutualForum 互助论坛
	NameMutualForum = "互助论坛"
	// DirectName 引擎直驱名称：外部调用方借用引擎推理时的默认直驱身份，不是智能体
	DirectName = "通用智能"
	// NameScreenshoter 屏幕截图
	NameScreenshoter = "屏幕截图"
	// NamePainter 图像绘制
	NamePainter = "图像绘制"
	// NameMusician 音乐创作
	NameMusician = "音乐创作"
	// NameMusicArchitect 曲式设计
	NameMusicArchitect = "曲式设计"
	// NameMusicLyricist 歌词书写
	NameMusicLyricist = "歌词书写"
	// NameMusicCast 人设设定
	NameMusicCast = "人设设定"
	// NameMusicShot 分镜设计
	NameMusicShot = "分镜设计"
	// NameSearchPlanner 搜索规划
	NameSearchPlanner = "搜索规划"
	// NameSearchSummarizer 搜索摘要
	NameSearchSummarizer = "搜索摘要"
	// NameViewerScreening 观影阅片
	NameViewerScreening = "观影阅片"
	// NameWatchSelect 观影选片
	NameWatchSelect = "观影选片"
	// NameDialogue 月华人格
	NameDialogue = "月华人格"
	// NameCrystal 琉璃人格
	NameCrystal = "琉璃人格"
	// NameLifePlanner 生活规划
	NameLifePlanner = "生活规划"
	// NameMemoryOrganizer 记忆整理（相似条目归类 / 超长精简与拆分）
	NameMemoryOrganizer = "记忆整理"
	// NameDesktopOperator 桌面操作
	NameDesktopOperator = "桌面操作"
	// NameDesktopPerceive 桌面感知
	NameDesktopPerceive = "桌面感知"
	// NameDesktopPlan 桌面规划
	NameDesktopPlan = "桌面规划"
	// NameDesktopExecute 桌面执行
	NameDesktopExecute = "桌面执行"
	// NameStoryboardResearch 分镜检索
	NameStoryboardResearch = "分镜检索"
	// NameStoryboardPlan 分镜拆解
	NameStoryboardPlan = "分镜拆解"
	// NameManipulateFiles 文件操纵
	NameManipulateFiles = "文件操纵"
	// NameManipulateArchive 归档操纵
	NameManipulateArchive = "归档操纵"
	// NameCodeExecution 代码执行
	NameCodeExecution = "代码执行"
	// NameContentRollback 内容回滚
	NameContentRollback = "内容回滚"
	// NameFileOperations 文件编辑
	NameFileOperations = "文件编辑"
	// NameStoryWriter 故事创作
	NameStoryWriter = "故事创作"
	// NameMemoryTagger 记忆标签
	NameMemoryTagger = "记忆标签"
	// NameAudioTranscriber 语音转写
	NameAudioTranscriber = "语音转写"
	// NameAudioAligner 音频对齐
	NameAudioAligner = "音频对齐"
	// NameDiaryWriter 日记书写
	NameDiaryWriter = "日记书写"
)

// 人格说话人名：用于正式发言前缀与前端 Sender，区别于上面的实况显示名。
const (
	SpeakerLunar   = "月华"
	SpeakerCrystal = "琉璃"
)

// 人格标识：批次路由、工具体系与心情存储都以它为准。
const (
	// PersonaLunar 月华人格（多媒体艺术创作）
	PersonaLunar = "lunar"
	// PersonaCrystal 琉璃人格（文件与配置的编辑与操作）
	PersonaCrystal = "crystal"
)

// DisplayNames 智能体 ID → 显示名。
var DisplayNames = map[string]string{
	"vision":            NameVision,
	"archive_ops":       NameArchiveOps,
	"document_reader":   NameDocumentReader,
	"wish_manager":      NameWishManager,
	"dialogue_bridging": NameDialogueBridging,
	"mutual_forum":      NameMutualForum,
	"screenshoter":      NameScreenshoter,
	"painter":           NamePainter,
	"musician":          NameMusician,
	"music_architect":   NameMusicArchitect,
	"music_lyricist":    NameMusicLyricist,
	"music_cast":        NameMusicCast,
	"music_shot":        NameMusicShot,
	"search_planner":    NameSearchPlanner,
	"search_summarizer": NameSearchSummarizer,
	"viewer_screening":  NameViewerScreening,
	"watch_select":      NameWatchSelect,
	"dialogue":          NameDialogue,
	"crystal":           NameCrystal,
	"memory_organizer":  NameMemoryOrganizer,
	"desktop_operator":  NameDesktopOperator,
	"desktop_perceive":  NameDesktopPerceive,
	"desktop_plan":      NameDesktopPlan,
	"desktop_execute":   NameDesktopExecute,

	"storyboard_research": NameStoryboardResearch,
	"storyboard_planner":  NameStoryboardPlan,

	"manipulate_files":   NameManipulateFiles,
	"manipulate_archive": NameManipulateArchive,
	"code_execution":     NameCodeExecution,
	"content_rollback":   NameContentRollback,
	"file_operations":    NameFileOperations,
	"story_writer":       NameStoryWriter,

	"memory_tagger":     NameMemoryTagger,
	"audio_transcriber": NameAudioTranscriber,
	"audio_aligner":     NameAudioAligner,
	"diary_writer":      NameDiaryWriter,
	"life_planner":      NameLifePlanner,
}

// Name 返回智能体显示名；未登记的 ID 原样返回，便于调用方暴露真实 ID 排查。
func Name(id string) string {
	if name, ok := DisplayNames[id]; ok {
		return name
	}
	return id
}

// PersonaAgentIDs 两位人格智能体的标识 → 所属人格。
//
// 与 agents/Dialogue.AgentID（月华）和 agents/Crystal.AgentID（琉璃）保持一致：
// 两人格各持一份独立的 KV 上下文快照，标识就是引擎的 cache_key。
var PersonaAgentIDs = map[string]string{
	"dialogue": PersonaLunar,
	"crystal":  PersonaCrystal,
}

// IsPersonaAgent 判断标识是否属于两位人格智能体。
func IsPersonaAgent(id string) bool {
	_, ok := PersonaAgentIDs[id]
	return ok
}
