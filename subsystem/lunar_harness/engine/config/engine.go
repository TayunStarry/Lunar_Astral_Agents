package config

var (
	// HolisticModelsPath 统一推理引擎的模型清单（与其它配置文件统一放在 config 目录）
	HolisticModelsPath = LocalDir + "/config/models.yaml"
	// HolisticEngineDir 统一推理引擎的 DLL 输出目录
	HolisticEngineDir = LocalDir + "/engine"
	// HolisticCoreDLL 统一推理引擎核心库文件名（LLM/VLM/ASR/嵌入）
	HolisticCoreDLL = "holistic_thinking_1.dll"
)
