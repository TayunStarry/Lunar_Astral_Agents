package config

import "time"

var (
	// AgentEmbeddingModel 核心智能体嵌入模型名称（本地部署固定值，不开放配置）
	AgentEmbeddingModel = "text_embedding"
	// AgentMultimodalModel 核心智能体多模态模型名称（本地部署固定值，不开放配置）
	AgentMultimodalModel = "primary_reasoning"
	// AgentMultimodalURL 旧 HTTP 模型服务端点；进程内推理为唯一后端，保留空值供测试注入。
	AgentMultimodalURL = ""
	// AgentASRModel 核心智能体语音识别模型名称
	AgentASRModel = "audio_transcriber"

	// MusicGenerationModel 音乐生成模型名称（对应 models.yaml 的 music_generation）
	MusicGenerationModel = "music_generation"
	// MusicGenerationTimeout 音乐模型单次旋律生成超时
	MusicGenerationTimeout = 3 * time.Minute
	// MusicRenderTimeout 单次 fluidsynth 渲染超时（秒）
	MusicRenderTimeout = 90
	// MusicFluidSynth fluidsynth 可执行文件路径
	MusicFluidSynth = LocalDir + "/models/music_generation/fluidsynth/fluidsynth.exe"
	// MusicSoundFont 演奏音色库路径
	MusicSoundFont = LocalDir + "/models/music_generation/soundfonts/general.sf2"
	// MusicOutputDir 演奏音频输出目录（约定 local_data/audios）
	MusicOutputDir = LocalDir + "/audios"
)
