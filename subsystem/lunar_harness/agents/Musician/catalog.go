package Musician

// catalog.go 音乐创作智能体的能力目录（供控制台「工具列表」屏展示）。
//
// 它不向模型暴露 function calling 工具：由对话者的 creative_work（type=musician）
// 按次调度，内部走「曲式 → 歌词 → 人设 → 分镜 → 整曲」的分段流水；
// 只有完整 MV 才走到人设、分镜与 MV 页面。
// 因此这里只保留能力展示条目，不向 toolreg 登记「没有执行器」的假工具。
//
// 四段创作各有自己的智能体（曲式设计 / 歌词书写 / 人设设定 / 分镜设计），
// 在「工具列表」里单列出来，便于看清一次 MV 到底经过哪些模型调用。

import "LunarSubsystem/LunarHarness/protocol/agentinfo"

// ToolCatalog 返回音乐创作流水线的能力清单。
func ToolCatalog() []agentinfo.Agent {
	return []agentinfo.Agent{{
		ID: agentID, Name: roleLabel,
		Note: "音乐创作智能体：按需求产出纯演唱、纯音乐或完整 MV；先分段写满曲式与歌词，再合成整曲，MV 形态才额外绘制分镜并拼成可播放页面。",
		Tools: []agentinfo.Tool{
			{Name: toolMusicMV, Description: "按音乐描述、歌词与调参生成整曲；仅 MV 形态继续绘制分镜并按歌词时间轴拼成页面"},
		},
	}, {
		ID: agentIDArchitect, Name: agentinfo.NameMusicArchitect,
		Note: "曲式设计：判断形态、定曲式分段与每段行数、给出音乐描述与调参。",
	}, {
		ID: agentIDLyricist, Name: agentinfo.NameMusicLyricist,
		Note: "歌词书写：按曲式分段写满整曲歌词（长曲分两批续写，保持叙事与押韵连续）。",
	}, {
		ID: agentIDCast, Name: agentinfo.NameMusicCast,
		Note: "人设设定：为 MV 定下会露面的人物与固定外观，供每幅分镜复用。",
	}, {
		ID: agentIDShot, Name: agentinfo.NameMusicShot,
		Note: "分镜设计：把歌词拆成一组画面，每个镜头锚定在一句正文行上。",
	}}
}
