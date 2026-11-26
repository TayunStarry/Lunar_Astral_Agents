package config

var (
	// AgentEmbeddingModel 核心智能体嵌入模型名称（本地部署固定值，不开放配置）
	AgentEmbeddingModel = "text_embedding"
	// AgentMultimodalModel 核心智能体多模态模型名称（本地部署固定值，不开放配置）
	AgentMultimodalModel = "primary_reasoning"
	// AgentMultimodalURL 旧 HTTP 模型服务端点；进程内推理为唯一后端，保留空值供测试注入。
	AgentMultimodalURL = ""
	// AgentASRModel 核心智能体语音识别模型名称
	AgentASRModel = "audio_transcriber"
	// AgentAlignerModel 歌词强制对齐模型名称（cpu_align 槽）
	AgentAlignerModel = "lyrics_aligner"
	// AgentSeparatorModel 人声分离模型名称（cpu_separate 槽）
	AgentSeparatorModel = "vocal_separator"
)
