package Musician

// catalog.go 音乐创作智能体的能力目录（供控制台「工具列表」屏展示）。
//
// 它不向模型暴露 function calling 工具：由对话者的 creative_work（type=musician）
// 按次调度，内部走「蓝图 → 整曲」；只有完整 MV 才继续「分镜 → MV 页面」。
// 因此这里只保留能力展示条目，不向 toolreg 登记「没有执行器」的假工具。

import "LunarSubsystem/LunarHarness/protocol/agentinfo"

// ToolCatalog 返回音乐 MV 导演的能力清单。
func ToolCatalog() []agentinfo.Agent {
	return []agentinfo.Agent{{
		ID: agentID, Name: roleLabel,
		Note: "音乐创作智能体：按需求产出纯演唱、纯音乐或完整 MV；前两者只生成整曲，MV 才额外绘制分镜并拼成可播放页面。",
		Tools: []agentinfo.Tool{
			{Name: toolMusicMV, Description: "按音乐描述、歌词与调参生成整曲；仅 MV 形态继续绘制分镜并按歌词时间轴拼成页面"},
		},
	}}
}
