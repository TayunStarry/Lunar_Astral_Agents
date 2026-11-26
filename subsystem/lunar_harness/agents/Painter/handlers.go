package Painter

// handlers.go 绘制者的工具执行与作品汇总。

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"strings"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	multimodal "LunarSubsystem/LunarHarness/engine/multimodal"
	"LunarSubsystem/LunarHarness/engine/resource"
	"LunarSubsystem/LunarHarness/internal/textutil"
)

// executeTool 执行绘画工具调用。
func (s *session) executeTool(call chatCall) string {
	args := parseToolArgs(call.Arguments)
	switch call.Name {
	case "diffusion_generation":
		return s.handleDiffusionGeneration(args)
	case "image_to_image":
		return s.handleImageToImage(args)
	case "portrait":
		return s.handlePortrait(args)
	case "create_character":
		return s.handleCreateCharacter(args)
	case "group_photo":
		return s.handleGroupPhoto(args)
	case "list_images":
		return s.handleListImages()
	case "upscale_image":
		return s.handleUpscaleImage(args)
	default:
		return "未知工具: " + call.Name + "，可用工具为 diffusion_generation、image_to_image、portrait、create_character、group_photo、list_images、upscale_image"
	}
}

// referenceAllowed 判断工具是否允许把参考图作为图生图基座。
// 只有 image_to_image 可以；其余绘图工具一律禁止。
func referenceAllowed(toolName string) bool {
	return toolName == "image_to_image"
}

// applyReferencePolicy 执行参考图准入：非图生图工具清空参考图与强度。
func applyReferencePolicy(params GenerateImageParams, toolName string) GenerateImageParams {
	if params.InitImg == "" || referenceAllowed(toolName) {
		return params
	}
	params.InitImg = ""
	params.Strength = 0
	return params
}

// paint 执行图像生成并推送至前端。
//
// 参考图（InitImg）只属于 image_to_image：其他工具即使误带参考图，
// 也会在这里被拦截，绝不把图生图数据发给绘图模型。
func (s *session) paint(params GenerateImageParams, label, toolName string) string {
	if params.InitImg != "" && !referenceAllowed(toolName) {
		logger.Warn(module, "["+roleLabel+"] %s 试图携带参考图，已拦截（仅 image_to_image 允许图生图）", toolName)
	}
	params = applyReferencePolicy(params, toolName)
	result, err := multimodal.GenerateImage(
		params.Prompt, params.NegativePrompt, 1, params.Width, params.Height,
		params.Steps, params.Strength, params.CfgScale, params.Seed, params.InitImg, params.SuperResolution,
		s.outputFolder,
	)
	if err != nil {
		logger.Error(module, "["+roleLabel+"] %s失败: %v", label, err)
		return label + "失败: " + err.Error()
	}
	base64Data, _ := result["base64"].(string)
	if base64Data == "" {
		return label + "失败：引擎返回空结果"
	}
	// 先交付图片，再认句柄：句柄缺失只是「后续引用编号没拿到」，
	// 不能因此把已经画好的图挡在对话之外。
	s.deliverOutput(result, label)
	width := toIntValue(result["width"])
	height := toIntValue(result["height"])
	seed := toInt64Value(result["seed"])
	stepsNote := ""
	if params.Steps > 0 {
		stepsNote = fmt.Sprintf("，%d 步", params.Steps)
	}
	extra := ""
	if params.SuperResolution {
		extra = "，已附带超分辨率重建"
	}
	return fmt.Sprintf("%s成功。图片尺寸: %dx%d，seed: %d%s%s", label, width, height, seed, stepsNote, extra)
}

// deliverOutput 交付一张已经生成的图：先推送/登记到对话，再取句柄。
//
// 顺序是硬要求：图片推送本身会写入消息记录（普通对话）或资源库（静默通道），
// 用户能不能在对话里看到这张图，取决于这一步；而句柄只是后续 image_tag /
// 超分引用的编号。把句柄当成交付前置条件，会让一次成功的绘制在对话里彻底消失。
func (s *session) deliverOutput(result map[string]any, label string) (display, handle string) {
	path, _ := result["path"].(string)
	handle, _ = result["handle"].(string)
	display = path
	if url := readURLOf(path); url != "" {
		if urls := s.pushImages([]string{url}); len(urls) > 0 {
			display = urls[0]
		} else {
			display = url
		}
	}
	s.resultPath = display
	if handle == "" {
		// 引擎登记偶发失败（数据库忙等）时，用推送后的可读地址补登记一次；
		// 与推送通道内的登记幂等，不会产生第二个句柄。
		if canonical, got, err := resource.RegisterPath(localPathToRel(display)); err == nil && got != "" {
			handle = got
			if canonical != "" {
				display = fileReadPath + canonical
				s.resultPath = display
			}
		} else if err != nil {
			logger.Warn(module, "["+roleLabel+"] %s 句柄补登记失败: %v", label, err)
		}
	}
	if handle == "" {
		logger.Warn(module, "["+roleLabel+"] %s 已出图但未取得资源句柄，图片仍已交付", label)
	} else {
		s.produced = append(s.produced, handle)
	}
	s.rememberRuntimeArtwork(display, handle, "最新作品")
	return display, handle
}

func (s *session) handleDiffusionGeneration(args map[string]any) string {
	if s.forceImg2Img {
		return "扩散生成失败：本次任务带参考图，必须使用 image_to_image 以参考图为基座；不能改成纯文生图重画"
	}
	prompt := stringArg(args, "prompt")
	if strings.TrimSpace(prompt) == "" {
		return "扩散生成失败：正向提示词不能为空"
	}
	plan := resolveDimensionPlan(stringArg(args, "ratio"), nil)
	steps := normalizeSteps(numberArg(args, "steps"))
	cfg := numberArg(args, "cfg_scale")
	return s.paint(GenerateImageParams{
		Prompt:          prompt,
		NegativePrompt:  stringArg(args, "negative_prompt"),
		Width:           plan.Width,
		Height:          plan.Height,
		Steps:           steps,
		CfgScale:        cfg,
		SuperResolution: boolArg(args, "super_resolution"),
	}, "扩散图像生成", "diffusion_generation")
}

func (s *session) handleImageToImage(args map[string]any) string {
	prompt := stringArg(args, "prompt")
	if strings.TrimSpace(prompt) == "" {
		return "图生图失败：正向提示词不能为空"
	}
	if s.textOnly {
		return "图生图失败：本次任务明确要求纯文生图，没有参考图；请改用 diffusion_generation 进行文生图"
	}
	raw := strings.TrimSpace(stringArg(args, "image_tag"))
	if raw == "" {
		return "图生图失败：必须通过 image_tag 显式指定图片句柄（例如 @I.003）；可先调用 list_images 查看可用句柄。" + s.referenceStatus()
	}
	handle, source, _, ok := resolveImageRef(raw)
	if !ok {
		return "图生图失败：image_tag 句柄不存在或已失效，请先调用 list_images 查看可用图片"
	}
	if source == "" {
		return "图生图失败：" + handle + " 的本体不可用（只剩视觉副本或已回收），不能作为图生图基座"
	}
	steps := normalizeSteps(numberArg(args, "steps"))
	cfg := normalizeCfg(numberArg(args, "cfg_scale"))
	plan := s.planForSource(source)
	return s.paint(GenerateImageParams{
		Prompt:          prompt,
		NegativePrompt:  stringArg(args, "negative_prompt"),
		Width:           plan.Width,
		Height:          plan.Height,
		Steps:           steps,
		CfgScale:        cfg,
		InitImg:         source,
		SuperResolution: boolArg(args, "super_resolution"),
	}, "图生图生成", "image_to_image")
}

// planForSource 按模型显式指定的图片推导图生图输出尺寸。
// 读不到图片尺寸时退回默认画幅，不读取任何隐式参考图。
func (s *session) planForSource(source string) DimensionPlan {
	if width, height := s.sourceSize(source); width > 0 && height > 0 {
		return resolveDimensionPlan("", &DimensionPlan{Width: width, Height: height})
	}
	return resolveDimensionPlan("", nil)
}

// sourceSize 读取原图的像素尺寸。
// 图生图与超分只认句柄对应的原图；视觉副本（缩影）仅喂模型对照，不参与出图参数。
func (s *session) sourceSize(source string) (int, int) {
	data, err := s.env.ReadImageBytes(source)
	if err != nil {
		return 0, 0
	}
	cfg, _, decodeErr := image.DecodeConfig(bytes.NewReader(data))
	if decodeErr != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

// normalizeCfg 归一化提示词引导系数：未指定（<=0）时返回 0，由统一引擎按模型配置补齐；
// 显式指定时夹紧到常用区间，避免异常值破坏画面。
func normalizeCfg(value float64) float64 {
	if value <= 0 {
		return 0
	}
	return math.Min(math.Max(value, 0.5), 8)
}

func (s *session) handlePortrait(args map[string]any) string {
	if s.forceImg2Img {
		return "立绘生成失败：本次任务带参考图，请改用 image_to_image 以参考图为基座进行修改"
	}
	preset := s.portraitPreset(args)
	plan := resolveDimensionPlan(defaultString(stringArg(args, "ratio"), preset.DefaultRatio), nil)
	steps := normalizeSteps(numberArg(args, "steps"))
	cfg := normalizeCfg(numberArg(args, "cfg_scale"))
	fullPrompt := s.prompts.renderAppearance(preset.Template, AppearanceParts{
		Expression:  stringArg(args, "expression"),
		Posture:     stringArg(args, "posture"),
		Outfit:      stringArg(args, "outfit"),
		Environment: stringArg(args, "environment"),
	}, preset.Outfit, preset.Base, preset.Gender)
	negative := stringArg(args, "negative_prompt")
	if negative == "" {
		negative = s.prompts.Templates["defaultNegative"]
	}
	return s.paint(GenerateImageParams{
		Prompt:          fullPrompt,
		NegativePrompt:  negative,
		Width:           plan.Width,
		Height:          plan.Height,
		Steps:           steps,
		CfgScale:        cfg,
		SuperResolution: boolArg(args, "super_resolution"),
	}, preset.Label+"生成", "portrait")
}

func (s *session) portraitPreset(args map[string]any) PortraitPreset {
	raw := canonicalCharacterName(stringArg(args, "character"))
	chibi := boolArg(args, "chibi")
	defaultRatioValue := defaultRatio
	if !chibi {
		defaultRatioValue = "2:3"
	}
	templates := s.prompts.Templates
	if profile, ok := s.prompts.Builtin[raw]; ok {
		template := pick(chibi, templates["crystalChibi"], templates["crystalFull"])
		label := raw + map[bool]string{true: "Q版", false: "全尺寸"}[chibi] + "立绘"
		if raw == "月华" {
			template = pick(chibi, templates["chibiSelf"], templates["fullSelf"])
			label = "月华" + map[bool]string{true: "Q版", false: "全尺寸"}[chibi] + "自画像"
		}
		if raw == "语瞳" {
			template = pick(chibi, templates["yutongChibi"], templates["yutongFull"])
		}
		return PortraitPreset{Kind: raw, Chibi: chibi, Label: label, Template: template, Base: profile.Appearance, Outfit: characterOutfit(profile.CustomCharacterProfile, chibi), Gender: "女孩", DefaultRatio: defaultRatioValue}
	}
	if custom, ok := s.custom[raw]; ok {
		return PortraitPreset{Kind: raw, Chibi: chibi, Label: raw + map[bool]string{true: "Q版", false: "全尺寸"}[chibi] + "立绘", Template: pick(chibi, templates["genericChibi"], templates["genericFull"]), Base: custom.Appearance, Outfit: characterOutfit(custom, chibi), Gender: map[bool]string{true: "男孩", false: "女孩"}[custom.Gender == "男"], DefaultRatio: defaultRatioValue}
	}
	male := raw == "通用-男"
	named := ""
	if raw != "" && raw != "通用-女" && raw != "通用-男" && raw != "其他" {
		named = "名为「" + raw + "」的角色"
	}
	appearance := strings.TrimSpace(stringArg(args, "appearance"))
	descParts := make([]string, 0, 2)
	if named != "" {
		descParts = append(descParts, named)
	}
	if appearance != "" {
		descParts = append(descParts, appearance)
	}
	desc := strings.Join(descParts, "，")
	base := templates["femaleBase"]
	if male {
		base = templates["maleBase"]
	}
	if desc != "" {
		base += "，" + desc
	}
	outfit := ""
	if desc == "" {
		outfit = "穿着简洁得体的日常服装"
	}
	label := pick(chibi, "Q版", "全尺寸") + pick(male, "男性", "女性") + "角色立绘"
	return PortraitPreset{Kind: pick(male, "通用-男", "通用-女"), Chibi: chibi, Label: label, Template: pick(chibi, templates["genericChibi"], templates["genericFull"]), Base: base, Outfit: outfit, Gender: pick(male, "男孩", "女孩"), DefaultRatio: defaultRatioValue}
}

func (s *session) handleGroupPhoto(args map[string]any) string {
	if s.forceImg2Img {
		return "合照生成失败：本次任务带参考图，请改用 image_to_image 以参考图为基座进行修改；合照工具不会接收参考图"
	}
	roles := normalizeGroupRoles(stringListArg(args, "roles"))
	if len(roles) == 0 {
		return "合照生成失败：roles 至少需要一位参与者"
	}
	chibi := boolArg(args, "chibi")
	profiles := mergeProfiles(s.prompts.Builtin, s.custom)
	planningProvided := strings.TrimSpace(stringArg(args, "planning")) != ""
	planning := strings.TrimSpace(stringArg(args, "planning"))
	if planning == "" {
		planning = defaultGroupPlanning(roles, chibi, profiles, s.prompts)
	}
	environment := strings.TrimSpace(stringArg(args, "environment"))
	if environment == "" {
		environment = s.prompts.randomGroupEnvironment()
	}
	members := make([]string, 0, len(roles))
	for _, item := range roles {
		members = append(members, groupMemberAppearance(profiles, item, chibi, !planningProvided))
	}
	proportion := ""
	if chibi {
		proportion = "Q版二头身，头身比约1:2，"
	}
	planningLine := ""
	if planning != "" {
		planningLine = "人物安排：" + planning + "。"
	}
	fullPrompt := s.prompts.renderTemplate(s.prompts.Templates["groupPhoto"], map[string]string{
		"proportion":  proportion,
		"count":       fmt.Sprintf("%d", len(roles)),
		"members":     strings.Join(members, "；"),
		"planning":    planningLine,
		"environment": environment,
	})
	// 合照始终是纯文生图：参考图只允许由图生图工具使用，这里不读取 s.reference。
	plan := resolveDimensionPlan(stringArg(args, "ratio"), nil)
	params := GenerateImageParams{
		Prompt:          fullPrompt,
		NegativePrompt:  defaultString(stringArg(args, "negative_prompt"), s.prompts.Templates["defaultNegative"]),
		Width:           plan.Width,
		Height:          plan.Height,
		Steps:           normalizeSteps(numberArg(args, "steps")),
		CfgScale:        normalizeCfg(numberArg(args, "cfg_scale")),
		SuperResolution: boolArg(args, "super_resolution"),
	}
	return s.paint(params, "合照生成", "group_photo")
}

func (s *session) handleCreateCharacter(args map[string]any) string {
	name := strings.TrimSpace(stringArg(args, "name"))
	appearance := strings.TrimSpace(stringArg(args, "appearance"))
	if name == "" {
		return "创建角色失败：角色名不能为空"
	}
	if appearance == "" {
		return "创建角色失败：appearance 不能为空"
	}
	if name == "月华" || name == "琉璃" || name == "语瞳" || name == "瞳瞳" || name == "通用-女" || name == "通用-男" {
		return "创建角色失败：「" + name + "」是内置角色名，请换一个名字"
	}
	existed := false
	if _, ok := s.custom[name]; ok {
		existed = true
	}
	profile := CustomCharacterProfile{
		Name:        name,
		Gender:      defaultString(stringArg(args, "gender"), "女"),
		Appearance:  appearance,
		OutfitFull:  strings.TrimSpace(stringArg(args, "outfit_full")),
		OutfitChibi: strings.TrimSpace(stringArg(args, "outfit_chibi")),
	}
	if !saveCustomCharacter(profile) {
		return "创建角色失败：角色库写入失败，请稍后重试"
	}
	s.custom[name] = profile
	action := "已创建"
	if existed {
		action = "已更新"
	}
	return action + "自定义角色「" + name + "」（" + profile.Gender + "）。之后绘制立绘或合照时可直接用该名字引用。"
}

func (s *session) handleListImages() string {
	entries := listImages()
	if len(entries) == 0 {
		return "资源目录中还没有任何图片：当前没有可引用的图片句柄"
	}
	lines := make([]string, 0, len(entries))
	for _, entry := range entries {
		desc := "（暂无描述）"
		if entry.Summary != "" {
			desc = sanitizeImageDesc(entry.Summary, 40)
		}
		lost := ""
		if entry.State != "active" {
			lost = " [本体已回收]"
		}
		lines = append(lines, entry.Handle+" "+desc+lost)
	}
	return "资源目录中最近的图片（句柄越新越靠前）：\n" + strings.Join(lines, "\n") + "\n超分与图生图都必须通过 image_tag 显式指定这里的句柄；其他绘图工具不会使用图片。" + s.referenceStatus()
}

func (s *session) handleUpscaleImage(args map[string]any) string {
	tag := strings.TrimSpace(stringArg(args, "image_tag"))
	if tag == "" {
		return "超分失败：必须通过 image_tag 显式指定图片句柄（例如 @I.003）；可先调用 list_images 查看可用句柄"
	}
	handle, source, _, ok := resolveImageRef(tag)
	if !ok {
		return "超分失败：句柄不存在或已失效，请先调用 list_images 查看可用图片"
	}
	if source == "" {
		return "超分失败：" + handle + " 的本体不可用（只剩视觉副本或已回收），无法超分"
	}
	label := handle
	data, err := s.env.ReadImageBytes(source)
	if err != nil {
		return "超分失败: " + err.Error()
	}
	result, err := multimodal.UpscaleImage(data)
	if err != nil {
		return "超分失败: " + err.Error()
	}
	path, _ := result["path"].(string)
	upscaledHandle, _ := result["handle"].(string)
	width := toIntValue(result["width"])
	height := toIntValue(result["height"])

	display := path
	if url := readURLOf(path); url != "" {
		// 与出图一致：成功就交付，句柄缺失不阻断推送与消息记录。
		if urls := s.pushImages([]string{url}); len(urls) > 0 {
			display = urls[0]
		} else {
			display = url
		}
	}
	s.resultPath = display
	if upscaledHandle == "" {
		if canonical, got, err := resource.RegisterPath(localPathToRel(display)); err == nil && got != "" {
			upscaledHandle = got
			if canonical != "" {
				display = fileReadPath + canonical
				s.resultPath = display
			}
		}
	}
	if upscaledHandle == "" {
		logger.Warn(module, "["+roleLabel+"] 超分已出图但未取得资源句柄，图片仍已交付")
	} else {
		s.produced = append(s.produced, upscaledHandle)
	}
	s.rememberRuntimeArtwork(display, upscaledHandle, "最新超分作品")
	return fmt.Sprintf("超分成功。图片尺寸: %dx%d（%s），已推送给用户", width, height, label)
}

func collectPaintingDetail(call chatCall, paintings *[]PaintingDetail) {
	args := parseToolArgs(call.Arguments)
	name := call.Name
	switch name {
	case "portrait":
		character := defaultString(stringArg(args, "character"), "通用-女")
		*paintings = append(*paintings, PaintingDetail{
			ToolName: name, PromptSummary: characterLabel(character) + pick(boolArg(args, "chibi"), "Q版", "全尺寸") + "立绘",
			Character: character, Chibi: boolArg(args, "chibi"), Expression: stringArg(args, "expression"),
			Posture: stringArg(args, "posture"), Environment: stringArg(args, "environment"),
		})
	case "group_photo":
		roles := normalizeGroupRoles(stringListArg(args, "roles"))
		*paintings = append(*paintings, PaintingDetail{
			ToolName: name, PromptSummary: pick(boolArg(args, "chibi"), "Q版", "") + "与" + defaultString(strings.Join(roles, "、"), "他人") + "的合照",
			Roles: roles, Chibi: boolArg(args, "chibi"), Planning: stringArg(args, "planning"), Environment: stringArg(args, "environment"),
		})
	case "diffusion_generation", "image_to_image":
		prompt := stringArg(args, "prompt")
		*paintings = append(*paintings, PaintingDetail{ToolName: name, PromptSummary: textutil.TruncateRunes(prompt, 512)})
	case "upscale_image":
		label := "图片超分重建"
		if tag := stringArg(args, "image_tag"); tag != "" {
			if handle, _, _, ok := resolveImageRef(tag); ok {
				label = handle + " 超分重建"
			} else {
				label = strings.TrimSpace(tag) + " 超分重建"
			}
		}
		*paintings = append(*paintings, PaintingDetail{ToolName: name, PromptSummary: label})
	}
}

func buildPaintingSummary(paintings []PaintingDetail) string {
	if len(paintings) == 0 {
		return ""
	}
	parts := make([]string, 0, len(paintings)+1)
	for _, painting := range paintings {
		switch painting.ToolName {
		case "portrait":
			desc := ""
			switch painting.Character {
			case "月华":
				desc = "月华绘制了一幅" + pick(painting.Chibi, "Q版", "全尺寸") + "自画像"
			case "琉璃":
				desc = "月华为琉璃绘制了一幅" + pick(painting.Chibi, "Q版", "全尺寸") + "立绘"
			default:
				desc = "月华绘制了一幅" + pick(painting.Chibi, "Q版", "全尺寸") + characterLabel(painting.Character) + "立绘"
			}
			if painting.Expression != "" {
				desc += "，展现了" + painting.Expression
			}
			if painting.Environment != "" {
				desc += "，背景是" + painting.Environment
			}
			parts = append(parts, desc+"。")
		case "group_photo":
			desc := "月华绘制了一幅" + pick(painting.Chibi, "Q版", "") + "与" + defaultString(strings.Join(painting.Roles, "、"), "他人") + "的合照"
			if painting.Planning != "" {
				desc += "，" + painting.Planning
			}
			if painting.Environment != "" {
				desc += "，背景是" + painting.Environment
			}
			parts = append(parts, desc+"。")
		case "image_to_image":
			parts = append(parts, "月华参照参考图绘制了一幅图像："+painting.PromptSummary+"。")
		case "upscale_image":
			parts = append(parts, "月华为"+painting.PromptSummary+"提升了清晰度，图像已变得更精细。")
		default:
			parts = append(parts, "月华绘制了一幅图像："+painting.PromptSummary+"。")
		}
	}
	parts = append(parts, "图像已通过前端推送给用户。")
	return strings.Join(parts, "\n")
}

func normalizeGroupRoles(roles []string) []string {
	result := make([]string, 0, len(roles))
	seen := map[string]bool{}
	for _, role := range roles {
		value := canonicalCharacterName(role)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	return result
}

func characterLabel(character string) string {
	switch character {
	case "月华":
		return "月华"
	case "琉璃":
		return "琉璃"
	case "通用-男":
		return "男性角色"
	case "通用-女":
		return "女性角色"
	}
	if character == "" {
		return "角色"
	}
	return character
}

func groupMemberAppearance(profiles map[string]CharacterProfile, role string, chibi, withOutfit bool) string {
	profile, ok := profiles[role]
	if !ok {
		return role
	}
	if withOutfit {
		return profile.Name + "，" + profile.Look(chibi)
	}
	return profile.Name + "，" + profile.Appearance
}

func defaultGroupPlanning(roles []string, chibi bool, profiles map[string]CharacterProfile, library *PromptLibrary) string {
	entries := make([]string, 0)
	for _, role := range roles {
		profile, ok := profiles[role]
		if !ok {
			continue
		}
		entries = append(entries, profile.Name+"："+library.randomExpression()+"，"+library.randomPosture()+"，"+characterOutfit(profile.CustomCharacterProfile, chibi))
	}
	return strings.Join(entries, "；")
}
