package Painter

// cast.go 分镜角色表与角色库的对接：库里已有的角色以库为准。

import "strings"

// CastMember 分镜给出的单个人物设定。
type CastMember struct {
	// Name 角色名
	Name string
	// Role 身份与在故事中的作用
	Role string
	// Look 分镜给出的外观兜底；角色库里已有该名字时不使用
	Look string
}

// canonicalCharacterName 把内置角色的别名归一到正式名。
func canonicalCharacterName(name string) string {
	switch strings.TrimSpace(name) {
	case "瞳瞳", "语瞳":
		return "语瞳"
	default:
		return strings.TrimSpace(name)
	}
}

// ResolveCast 把分镜角色表整理成绘制上下文。
//
// 角色库（内置或自定义）中已有的名字优先使用库中档案，避免同一角色在不同帧
// 被模型写成不同长相；库中没有的名字才采用分镜给出的外观。
func ResolveCast(cast []CastMember) string {
	if len(cast) == 0 {
		return ""
	}
	library := newPromptLibrary()
	profiles := mergeProfiles(library.Builtin, CustomCharacters())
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
		canonical := canonicalCharacterName(name)
		if profile, ok := profiles[canonical]; ok {
			if profile.Builtin {
				builder.WriteString("使用内置角色「")
			} else {
				builder.WriteString("使用角色库中的自定义角色「")
			}
			builder.WriteString(canonical)
			builder.WriteString("」的形象：")
			builder.WriteString(profile.Appearance)
			builder.WriteString("。默认服装：")
			builder.WriteString(characterOutfit(profile.CustomCharacterProfile, false))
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
