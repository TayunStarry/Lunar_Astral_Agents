package Painter

// cast.go 分镜角色表与统一人设库的对接：库里已有的角色以库为准。

import (
	"strings"

	"LunarSubsystem/LunarHarness/engine/persona"
)

// CastMember 分镜给出的单个人物设定。
type CastMember struct {
	// Name 角色名
	Name string
	// Role 身份与在故事中的作用
	Role string
	// Look 分镜给出的外观兜底；人设库里已有该名字时不使用
	Look string
}

// canonicalCharacterName 把内置角色的别名归一到正式名。
func canonicalCharacterName(name string) string {
	trimmed := strings.TrimSpace(name)
	if profile, ok := persona.Default().Find(trimmed); ok {
		return profile.Name
	}
	return trimmed
}

// ResolveCast 把分镜角色表整理成绘制上下文。
//
// 统一人设库（内置 / 通用基础 / 自定义）中已有的名字优先使用库中档案，避免同一角色在不同帧
// 被模型写成不同长相；库里没有的名字才采用分镜给出的外观。
func ResolveCast(cast []CastMember) string {
	if len(cast) == 0 {
		return ""
	}
	library := persona.Default()
	var builder strings.Builder
	for _, member := range cast {
		name := strings.TrimSpace(member.Name)
		if name == "" {
			continue
		}
		builder.WriteString("- ")
		builder.WriteString(name)
		if role := strings.TrimSpace(member.Role); role != "" {
			builder.WriteString("（")
			builder.WriteString(role)
			builder.WriteString("）")
		}
		builder.WriteString("：")
		if profile, ok := library.Find(name); ok {
			switch profile.Source {
			case persona.SourceBuiltin:
				builder.WriteString("使用内置角色「")
			case persona.SourceGeneric:
				builder.WriteString("使用通用基础人设「")
			default:
				builder.WriteString("使用角色库中的自定义角色「")
			}
			builder.WriteString(profile.Name)
			builder.WriteString("」的形象：")
			builder.WriteString(profile.Appearance)
			builder.WriteString("。默认服装：")
			builder.WriteString(outfitText(profile, false))
			builder.WriteString("；本帧画面另有服装描述时以本帧为准")
		} else if look := strings.TrimSpace(member.Look); look != "" {
			builder.WriteString(look)
		} else {
			builder.WriteString("没有登记外观，按本帧画面补全，并与同帧其他人物保持同一画风")
		}
		builder.WriteString("\n")
	}
	return strings.TrimSpace(builder.String())
}