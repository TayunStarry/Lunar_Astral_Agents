package config

var (
	// SelenodeModelsPath 统一推理引擎的模型清单（与其它配置文件统一放在 config 目录）
	SelenodeModelsPath = LocalDir + "/config/models.yaml"
	// SelenodeEngineDir 统一推理引擎的 DLL 输出目录
	SelenodeEngineDir = LocalDir + "/engine"
	// SelenodeCoreDLL 统一推理引擎核心库文件名（LLM/VLM/ASR/嵌入/媒体转码）
	SelenodeCoreDLL = "selenode_runtime.dll"
)
