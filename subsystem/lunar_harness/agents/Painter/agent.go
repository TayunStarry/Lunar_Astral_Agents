package Painter

// agent.go 绘制者对外入口与参考图 / 运行时画作编排。

import (
	"context"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/agentstatus"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/persona"
	"LunarSubsystem/LunarHarness/engine/resource"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// Perform 执行一次绘制任务。
//
// 跨任务保留运行时画作、最近作品路径与对话上下文，与原绘制者角色的行为一致；
// 串行执行避免并发任务互相覆盖参考图基座。
// opts.Silent 为 true 时只登记资源并返回句柄，不推送前端、不写近期记忆、不发 QQ，
// 且使用独立的上下文与运行时画作，不污染人格对话的跨任务状态。
func Perform(ctx context.Context, instruction string, ref *Reference, env Env, opts Options) (Result, error) {
	if opts.Silent {
		if _, ok := env.(SilentEnv); !ok {
			return Result{}, fmt.Errorf("静默产出需要支持静默推送的执行环境")
		}
	}
	// 静默产出不在受理时抢状态：逐镜合成要保留「分镜中 / 演奏中」；
	// 真正开始采样时由 console 的绘制进度在没有上层状态时补报「绘画中」。
	if !opts.Silent {
		agentstatus.Push(agentstatus.Drawing)
	}
	library := persona.Default()
	system := systemPrompt()

	stateMu.Lock()
	defer stateMu.Unlock()

	s := &session{
		ctx:          ctx,
		env:          env,
		library:      library,
		silent:       opts.Silent,
		outputFolder: opts.OutputFolder,
	}
	history := &state.history
	if opts.Silent {
		// 静默任务的上下文与运行时画作独立：音乐 MV 分镜逐镜产出不应成为
		// 人格对话里「把刚才那张图改成…」的基座。
		local := make([]chatMessage, 0, 4)
		history = &local
	} else {
		s.resultPath = state.path
		s.artwork = state.artwork
	}
	if err := s.bindReference(ref); err != nil {
		return Result{}, err
	}
	s.task = s.buildTaskContent(instruction)
	*history = append(*history, chatMessage{Role: "user", Content: s.task})
	if len(*history) > contextLimit {
		*history = (*history)[len(*history)-contextLimit:]
	}
	summary := s.run(system, s.tools(), history)
	if len(s.produced) == 0 && opts.Direct != nil {
		// 模型没有调用任何绘图工具（常见于把「画面描述」当成需求在确认），
		// 按调用方给定的画面描述直接出图，句柄仍由出图接口直接返回。
		logger.Warn(module, "["+roleLabel+"] 未调用绘图工具，按画面描述直接出图")
		tool := "diffusion_generation"
		if strings.TrimSpace(opts.Direct.InitImg) != "" {
			tool = "image_to_image"
		}
		summary = s.paint(*opts.Direct, "兜底图像生成", tool)
	}
	if !opts.Silent {
		state.artwork = s.artwork
		state.path = s.resultPath
	}

	// 只回传本次任务真正产出的句柄：沿用旧画作会让「这轮什么都没画」
	// 也看起来成功，正是静默分镜偶发「假成功」的来源。
	handles := append([]string{}, s.produced...)
	if !opts.Silent {
		recordRun(summary, handles)
	}
	return Result{Summary: summary, Handles: handles}, nil
}

// Render 按给定参数直接出图，不启动画家推理会话。
//
// 音乐 MV 的画面描述已在推理阶段定稿：绘制阶段只需要把同一份描述
// 连续交给绘图模型执行。若每一镜都再跑一轮画家推理，模型会在文本与图像之间
// 反复切换，整批分镜的时间几乎全花在推理与模型装载上。
func Render(ctx context.Context, params GenerateImageParams, env Env, opts Options) (Result, error) {
	if strings.TrimSpace(params.Prompt) == "" {
		return Result{}, fmt.Errorf("画面描述不能为空")
	}
	if opts.Silent {
		if _, ok := env.(SilentEnv); !ok {
			return Result{}, fmt.Errorf("静默产出需要支持静默推送的执行环境")
		}
	}
	if !opts.Silent {
		agentstatus.Push(agentstatus.Drawing)
	}

	stateMu.Lock()
	defer stateMu.Unlock()

	s := &session{
		ctx:          ctx,
		env:          env,
		library:      persona.Default(),
		silent:       opts.Silent,
		outputFolder: opts.OutputFolder,
	}
	if opts.Silent {
		// 静默任务与人格对话的运行时画作互不影响。
	} else {
		s.resultPath = state.path
		s.artwork = state.artwork
	}
	summary := s.paint(params, "画面生成", "diffusion_generation")
	if !opts.Silent {
		state.artwork = s.artwork
		state.path = s.resultPath
	}

	handles := append([]string{}, s.produced...)
	if len(handles) == 0 {
		return Result{Summary: summary}, fmt.Errorf("图像生成未产出资源句柄：%s", summary)
	}
	if !opts.Silent {
		recordRun(summary, handles)
	}
	return Result{Summary: summary, Handles: handles}, nil
}

// pushImages 按调用选项交付图片：静默任务只登记资源，不广播、不写记忆。
func (s *session) pushImages(images []string) []string {
	if s.silent {
		return s.env.(SilentEnv).PushImagesSilently(images)
	}
	return s.env.PushImages(images)
}

// bindReference 绑定本次任务的参考图。
//
// 显式请求（创作链）没有参考图时保持纯文生图，不再沿用最近画作；
// 未显式声明的调用（人格对话）仍附带最近产出画作作为视觉上下文，
// 但它不会自动成为图生图基座——要用作基座必须在 image_tag 中显式指定句柄。
func (s *session) bindReference(reference *Reference) error {
	s.reference = ReferenceState{}
	s.extras = nil
	s.textOnly = false
	s.forceImg2Img = false
	s.fromRuntime = false
	explicit := reference != nil && reference.Explicit
	if reference == nil || (!explicit && reference.Source == "") {
		if s.artwork.Image != "" {
			s.reference = s.artwork
			s.fromRuntime = true
			logger.Info(module, "["+roleLabel+"] 本次任务未指定参考图，自动附带最近产出画作作为上下文: %s", s.artwork.Image)
		}
		return nil
	}
	if reference.Source == "" {
		s.textOnly = true
		logger.Info(module, "["+roleLabel+"] 本次任务明确要求纯文生图，不沿用最近画作")
		return nil
	}
	primary, err := s.prepareReference(*reference, "本次参考图")
	if err != nil {
		return err
	}
	extras := make([]ReferenceState, 0, len(reference.Extras))
	for _, extra := range reference.Extras {
		state, err := s.prepareReference(extra, "附加参考图")
		if err != nil {
			return err
		}
		extras = append(extras, state)
	}
	s.reference = primary
	s.extras = extras
	// 创作链显式参考图必须作为图生图基座使用，禁止退化成纯文生图重画；
	// 人格对话保留「参考图只作视觉对照」的弹性。模型必须通过 image_tag 指定实际基座。
	s.forceImg2Img = explicit
	// 本次任务指定了参考图：运行时画作先刷新为这些图，直到产出新作品。
	s.setRuntimeImages(primary, extras, "本次参考图")
	return nil
}

// prepareReference 解析参考图的原始地址与像素尺寸；失败直接报错，禁止静默降级。
//
// 画幅尺寸优先取资源登记值，缺失时读取原图；模型侧缩放与叠印由原生媒体层完成。
func (s *session) prepareReference(reference Reference, note string) (ReferenceState, error) {
	label := referenceLabel(reference)
	width, height := s.sourceSize(reference.Source)
	visionWidth, visionHeight, err := s.env.VisionCopy(reference.Source, reference.Handle)
	if err != nil {
		return ReferenceState{}, fmt.Errorf("%s %s 参考图尺寸读取失败：%w", note, label, err)
	}
	if width <= 0 || height <= 0 {
		width, height = visionWidth, visionHeight
	}
	vision := s.env.VisionReference(reference.Handle, reference.Source)
	if vision == "" {
		return ReferenceState{}, fmt.Errorf("%s %s 没有生成可用的视觉引用", note, label)
	}
	return ReferenceState{
		Image:  reference.Source,
		Handle: reference.Handle,
		Vision: vision,
		Width:  width,
		Height: height,
	}, nil
}

// referenceLabel 参考图的展示名。
func referenceLabel(reference Reference) string {
	if label := strings.TrimSpace(reference.Handle); label != "" {
		return label
	}
	if label := strings.TrimSpace(reference.Source); label != "" {
		return label
	}
	return "（未命名参考图）"
}

// rememberRuntimeArtwork 把最新产出登记为运行时画作（句柄缩影版）。
// 它只更新视觉上下文；后续图生图仍须由模型通过 image_tag 显式指定句柄。
// handle 由出图接口直接返回；只有调用方拿不到句柄时才按路径补登记一次，
// 「生成完成后再侦测句柄」不再作为常规路径。
func (s *session) rememberRuntimeArtwork(source, handle, note string) {
	rel := localPathToRel(source)
	if rel == "" {
		return
	}
	if handle == "" {
		if canonical, got, err := resource.RegisterPath(rel); err == nil {
			if got != "" {
				handle = got
			}
			if canonical != "" {
				rel = canonical
			}
		} else {
			logger.Warn(module, "["+roleLabel+"] 运行时画作补登记句柄失败: %v", err)
		}
	}
	visionWidth, visionHeight, err := s.env.VisionCopy(rel, handle)
	if err != nil {
		logger.Warn(module, "["+roleLabel+"] 运行时画作缩影生成失败: %v", err)
		return
	}
	width, height := s.sourceSize(rel)
	if width <= 0 || height <= 0 {
		width, height = visionWidth, visionHeight
	}
	if handle == "" {
		if entry, ok := resource.ForPath(rel); ok {
			handle = entry.Handle
		}
	}
	vision := s.env.VisionReference(handle, rel)
	s.artwork = ReferenceState{
		Image:  rel,
		Handle: handle,
		Vision: vision,
		Width:  width,
		Height: height,
	}
	s.reference = s.artwork
	s.extras = nil
	s.fromRuntime = false
	s.setRuntimeImages(s.artwork, nil, note)
}

// setRuntimeImages 刷新绘制者的运行时画作消息；第一张是画面基准，其余为视觉对照。
//
// 参考图只携带原始地址与缩略图档位（detail=low），不携带句柄：句柄在文字标签里
// 已经逐张列明，而原生媒体层会把句柄文字叠印进像素。绘制者的参考图是创作输入，
// 叠印出来的白标签会混进画面判断，因此这条路径保持干净；同时模型只看缩略图，
// 控制视觉塔内存与视觉 token 数。图生图/放大取的是 image_tag 对应的原图字节，
// 本来就不经过媒体层。
func (s *session) setRuntimeImages(primary ReferenceState, extras []ReferenceState, note string) {
	refs := make([]ReferenceState, 0, 1+len(extras))
	refs = append(refs, primary)
	refs = append(refs, extras...)
	labels := make([]string, 0, len(refs))
	parts := make([]agentbase.ContentPart, 0, len(refs)+1)
	for index, ref := range refs {
		if ref.Vision == "" {
			continue
		}
		label := "主参考图"
		if index > 0 {
			label = "附加参考图"
		}
		if ref.Handle != "" {
			label += "（" + ref.Handle + "）"
		}
		labels = append(labels, label)
		parts = append(parts, agentbase.ContentPart{
			Type:     "image_url",
			ImageURL: &agentbase.ImageURL{URL: ref.Vision, Detail: referenceImageDetail},
		})
	}
	if len(parts) == 0 {
		return
	}
	text := "【运行时画作】" + note + "：" + strings.Join(labels, "；") +
		"。第一张是画面基准；局部修改、延续风格或调整细节时以这些图作为画面基准，不要凭记忆重画。" +
		"它们不会自动成为图生图基座，需要时请在 image_tag 中显式指定句柄。"
	content := make([]agentbase.ContentPart, 0, len(parts)+1)
	content = append(content, agentbase.ContentPart{Type: "text", Text: text})
	content = append(content, parts...)
	s.runtime = []chatMessage{{Role: "user", Content: content}}
}

func (s *session) buildTaskContent(taskDescription string) any {
	// 参考图已由运行时消息挂载时，正文不再重复附图
	if len(s.runtime) > 0 || s.fromRuntime || s.reference.Vision == "" {
		return taskDescription
	}
	parts := make([]agentbase.ContentPart, 0, 2+len(s.extras))
	parts = append(parts, agentbase.ContentPart{Type: "text", Text: taskDescription})
	parts = append(parts, agentbase.ContentPart{Type: "image_url", ImageURL: &agentbase.ImageURL{URL: s.reference.Vision, Detail: referenceImageDetail}})
	for _, extra := range s.extras {
		if extra.Vision == "" {
			continue
		}
		parts = append(parts, agentbase.ContentPart{Type: "image_url", ImageURL: &agentbase.ImageURL{URL: extra.Vision, Detail: referenceImageDetail}})
	}
	return parts
}

func (s *session) planFor(ratio string) DimensionPlan {
	var reference *DimensionPlan
	if s.reference.Image != "" && s.reference.Width > 0 && s.reference.Height > 0 {
		reference = &DimensionPlan{Width: s.reference.Width, Height: s.reference.Height}
	}
	return resolveDimensionPlan(ratio, reference)
}

func (s *session) referenceStatus() string {
	if s.textOnly {
		return "本次任务明确要求纯文生图，没有参考图"
	}
	if s.reference.Image == "" {
		return "本次任务尚未附带参考图"
	}
	plan := s.planFor("")
	size := ""
	if s.reference.Width > 0 && s.reference.Height > 0 {
		size = fmt.Sprintf("（%dx%d）", s.reference.Width, s.reference.Height)
	}
	label := s.reference.Handle
	if label == "" {
		label = s.reference.Image
	}
	source := ""
	if s.fromRuntime {
		source = "（上一次生成的画作，仅作视觉上下文）"
	}
	extra := ""
	if len(s.extras) > 0 {
		extra = fmt.Sprintf("，另有 %d 张附加参考图", len(s.extras))
	}
	return fmt.Sprintf("本次任务参考图：%s%s%s%s；它们只作视觉对照，要作为图生图基座请在 image_tag 中显式指定句柄（用它出图时尺寸按该图比例取 %dx%d）", label, size, source, extra, plan.Width, plan.Height)
}
