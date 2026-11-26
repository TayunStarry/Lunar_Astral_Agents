package Painter

// instruction.go 把结构化绘图需求整理成绘制智能体可直接执行的指令。

import "strings"

// InstructionRequest 交给绘制智能体的结构化绘图需求。
type InstructionRequest struct {
	Prompt string
	Ratio  string
	Style  string
	// Cast 全片人物设定：整部作品共用的角色外观，逐帧绘制都必须沿用
	Cast string
	// Previous 上一帧的画面规划：用于承接构图、光色与人物状态
	Previous   string
	References []string
	Change     string
	Output     string
	Task       string
}

// BuildInstruction 把结构化需求整理成自然语言指令。
func BuildInstruction(req InstructionRequest) string {
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		// 空描述不能让模型停下来反问：给一句可执行的兜底画面，先出图再谈别的。
		prompt = "没有更具体的画面描述；生成一幅与画幅、风格约束一致的空镜氛围画面。"
	}
	var b strings.Builder
	b.WriteString("有一个绘图任务交给你，必须立即调用绘图工具产出图片。\n\n")
	b.WriteString("执行纪律：不要询问、不要确认、不要复述画面描述，也不要只回复文字；" +
		"先调用工具，拿到图片后再用一句话说明结果。禁止把同一段文字重复输出多次。\n\n")
	if cast := strings.TrimSpace(req.Cast); cast != "" {
		b.WriteString("全片人物设定（本帧出场的人物必须严格沿用以下外观，禁止改变发型、瞳色、服装、体态与标志物）：\n")
		b.WriteString(cast)
		b.WriteString("\n\n")
	}
	if previous := strings.TrimSpace(req.Previous); previous != "" {
		b.WriteString("上一帧画面（只用于承接构图、光色与人物状态，不要照抄）：\n")
		b.WriteString(previous)
		b.WriteString("\n\n")
	}
	b.WriteString("本帧画面描述：")
	b.WriteString(prompt)
	b.WriteString("\n")
	if ratio := strings.TrimSpace(req.Ratio); ratio != "" {
		b.WriteString("画幅/尺寸：")
		b.WriteString(ratio)
		b.WriteString("\n")
	}
	if style := strings.TrimSpace(req.Style); style != "" {
		b.WriteString("风格约束：")
		b.WriteString(style)
		b.WriteString("\n")
	}
	references := cleanReferences(req.References)
	if len(references) > 0 {
		b.WriteString("参考资源：\n")
		for index, reference := range references {
			label := "附加参考图"
			if index == 0 {
				label = "主参考图（视觉基准）"
			}
			b.WriteString("- ")
			b.WriteString(label)
			b.WriteString("：")
			b.WriteString(reference)
			b.WriteString("\n")
		}
		b.WriteString("任务类型：图生图。参考图只以视觉副本随任务附上；" +
			"必须调用 image_to_image，并把主参考图的句柄填入 image_tag，后端会按句柄读取原图作为基座；" +
			"参考图只能由该工具使用，不要改用 diffusion_generation 从零重画，也不要用 group_photo 代替。\n")
		if change := strings.TrimSpace(req.Change); change != "" {
			b.WriteString("修改要求：")
			b.WriteString(change)
			b.WriteString("\n")
		} else {
			b.WriteString("修改要求：按画面描述执行\n")
		}
	} else {
		b.WriteString("参考资源：无\n")
		b.WriteString("任务类型：纯文生图。没有参考图，不得把上一次生成的画作当作基座；" +
			"请调用 diffusion_generation（人物立绘 / 合照按对应工具）从零生成。\n")
	}
	if output := strings.TrimSpace(req.Output); output != "" {
		b.WriteString("输出去向：")
		b.WriteString(output)
		b.WriteString("\n")
	}
	if task := strings.TrimSpace(req.Task); task != "" {
		b.WriteString("补充说明：")
		b.WriteString(task)
		b.WriteString("\n")
	}
	b.WriteString("\n要求：先调用绘图工具，再写回复；不要用文字、SVG、Canvas 或代码绘图替代图片产出；" +
		"完成后在回复中给出资源句柄；无法按描述绘制时，也必须先尝试调用工具，失败后再说明原因。")
	return b.String()
}

// cleanReferences 去空、去重。
func cleanReferences(raw []string) []string {
	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for _, item := range raw {
		item = strings.TrimSpace(item)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}
