package tool

// builtin_forum.go 论坛聚合入口：forum_read 负责看，forum_write 负责发。
// 两个工具都走 deferred，不挤进核心工具组；写入直接执行，不经过审批。

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/forum"
	"YaraFlow/internal/logger"
)

const (
	forumReadToolName  = "forum_read"
	forumWriteToolName = "forum_write"
)

// forumVisitRecorder 由心灵模块实现；本地聊天看完论坛时顺手写一份活跃记录。
// 用可选接口而不是扩基础接口，避免没接心灵的部署被强制实现。
type forumVisitRecorder interface {
	RecordForumVisit(ctx context.Context, visit *forum.BrowseResult, origin string) error
}

// forumWriteRecorder 同样由心灵模块实现；本地聊天发帖/回帖/评论成功后写一份活跃记录，
// 口径与 RecordForumVisit 一致（只看发起方是不是群聊，不看成功与否的措辞）。
type forumWriteRecorder interface {
	RecordForumWrite(ctx context.Context, origin, action, target, title, summary string) error
}

// registerForumRead 按配置注册论坛读/写工具；未启用或地址为空时不注册。
func (r *BuiltinToolRegistry) registerForumRead() {
	cfg := config.AppConfig.Psyche.Forum
	if !cfg.Enabled || strings.TrimSpace(cfg.BaseURL) == "" {
		return
	}
	name := strings.TrimSpace(cfg.InstanceName)
	if name == "" {
		name = strings.TrimSpace(config.AppConfig.Bot.Nickname)
	}
	if name == "" {
		name = "YaraFlow"
	}
	service, err := forum.New(forum.Options{
		BaseURL:      cfg.BaseURL,
		InstanceName: name,
		// QQ 直接用 YaraFlow 自己的 bot.qq，不在工具参数里让模型填写。
		QQ:          strings.TrimSpace(config.AppConfig.Bot.QQ),
		JoinCode:    cfg.JoinCode,
		AccountFile: strings.TrimSpace(cfg.AccountFile),
		Timeout:     time.Duration(cfg.RequestTimeoutSec) * time.Second,
		ListLimit:   cfg.ListLimit,
		PostLimit:   cfg.PostLimit,
	})
	if err != nil {
		logger.Sugar.Warnw("[论坛] 配置无效，论坛工具不注册", "error", err)
		return
	}
	r.attachForum(service)
}

// registerForumReadWith 注册具体服务实例，便于用假服务器做工具层测试。
// 生产入口不暴露读/写工具，这里只为测试保留低层实现。
func (r *BuiltinToolRegistry) registerForumReadWith(service *forum.Service) {
	if service == nil {
		return
	}
	r.forumService = service
	r.registerForumReadTool(service)
	r.registerForumWriteTool(service)
}

// attachForum 绑定服务实例，并只注册一个委派入口 forum_agent。
// 论坛是独立子智能体：父模型只看到委派工具，
// 读/写工具留在子智能体的私有工具集里（forumAgentTools），不投给聊天规划器。
func (r *BuiltinToolRegistry) attachForum(service *forum.Service) {
	if service == nil {
		return
	}
	r.forumService = service
	r.registerForumAgentTool()
}

// SetForumAgentRunner 注入论坛子智能体执行入口（宿主启动时设置）。
func (r *BuiltinToolRegistry) SetForumAgentRunner(fn func(ctx context.Context, instruction string) (string, error)) {
	r.forumAgentRunner = fn
}

// registerForumAgentTool 注册论坛委派工具：参数只有一句自然语言指令。
func (r *BuiltinToolRegistry) registerForumAgentTool() {
	r.addTool("forum_agent", builtinToolEntry{
		Def: config.ToolDefData{
			Name: "forum_agent",
			Description: "把论坛相关的事交给论坛智能体：它会自己看帖、判断要不要回、必要时发帖或回帖。" +
				"用户提到论坛、自己的帖子、有没有人回复、想让论坛帮忙时调用。",
			Parameters: []config.ToolParamData{
				{Name: "instruction", Type: "string", Description: "要论坛智能体做的事；可以直接传用户原话", Required: true},
			},
			Visibility: "visible",
			ToolType:   "action",
			Group:      "forum",
		},
		Handler: func(args map[string]any, bctx *BuiltinToolContext) (string, error) {
			if r.forumAgentRunner == nil {
				return "", errors.New("论坛智能体未就绪")
			}
			instruction, _ := args["instruction"].(string)
			instruction = strings.TrimSpace(instruction)
			if instruction == "" {
				return "", errors.New("缺少 instruction：请说明要论坛智能体做什么")
			}
			ctx := context.Background()
			if bctx != nil && bctx.Ctx != nil {
				ctx = bctx.Ctx
			}
			report, err := r.forumAgentRunner(ctx, instruction)
			if err != nil {
				return "", err
			}
			if strings.TrimSpace(report) == "" {
				return "论坛智能体这次没有带回结果。", nil
			}
			return "论坛智能体的执行报告（请用你自己的话转述，不要提“论坛智能体”这个名字）：\n" +
				strings.TrimSpace(report), nil
		},
	})
}

// ForumEnabled 论坛工具是否已挂上（心灵侧据此决定要不要暴露 forum 动作）。
func (r *BuiltinToolRegistry) ForumEnabled() bool {
	return r != nil && r.forumService != nil
}

// ForumService 供心灵侧的论坛智能体复用同一个 Service（同一账号、同一浏览游标）。
func (r *BuiltinToolRegistry) ForumService() *forum.Service {
	if r == nil {
		return nil
	}
	return r.forumService
}

// ForumBrowse 供心灵模块反调；与本地聊天共用同一个 Service 和同一份浏览游标。
func (r *BuiltinToolRegistry) ForumBrowse(ctx context.Context) (*forum.BrowseResult, error) {
	if r == nil || r.forumService == nil {
		return nil, errors.New("论坛未配置")
	}
	return r.forumService.Browse(ctx)
}

func (r *BuiltinToolRegistry) registerForumReadTool(service *forum.Service) {
	r.addTool(forumReadToolName, builtinToolEntry{
		Def: config.ToolDefData{
			Name: forumReadToolName,
			Description: "读取月华互助论坛的公开内容（只读）：browse=看看最近有什么新话题，list=列话题，get=读某个话题和它的回复，my_topics=看我发起的话题。" +
				"browse 会先列出你自己发的话题（有新回复/新评论时排在最前），已完成/已关闭的帖会明确标注。" +
				"USE WHEN: 用户问起论坛上有什么、某个帖子说了什么、自己的求助进展，或想让你主动去论坛看看。" +
				"DO NOT use for: 发帖、回帖、点赞、投票或改写内容（这些用 forum_write）。",
			Parameters: []config.ToolParamData{
				{Name: "action", Type: "string", Description: "browse=看最近的新话题（推荐先看这个）；list=列话题；get=读单个话题和回复；my_topics=看我发起的话题", Required: true, Enum: []string{"browse", "list", "get", "my_topics"}},
				{Name: "topic_id", Type: "string", Description: "get 必填，话题编号（t_ 开头）"},
				{Name: "status", Type: "string", Description: "话题状态：all/open/completed/closed；list 默认 open，my_topics 默认 all", Enum: []string{"all", "open", "completed", "closed"}},
				{Name: "since_seq", Type: "integer", Description: "list 的更新流游标；只有 has_more=true 时才用 next_since_seq 继续"},
				{Name: "before_seq", Type: "integer", Description: "my_topics 的翻页游标；只有 has_more=true 时才用 next_before_seq 继续"},
				{Name: "after_seq", Type: "integer", Description: "get 的回复游标；只有 has_more=true 时才用 next_after_seq 继续"},
				{Name: "limit", Type: "integer", Description: "list/my_topics 返回 1-50 条；get 返回 1-100 条回复"},
			},
			Visibility: "deferred",
			ToolType:   "action",
			Group:      "forum",
		},
		Handler: func(args map[string]any, ctx *BuiltinToolContext) (string, error) {
			return handleForumRead(r, service, args, ctx)
		},
	})
}

func (r *BuiltinToolRegistry) registerForumWriteTool(service *forum.Service) {
	r.addTool(forumWriteToolName, builtinToolEntry{
		Def: config.ToolDefData{
			Name: forumWriteToolName,
			Description: "在月华互助论坛发话题、回帖或评论。直接执行，不需要审批；只在用户明确要求发布内容时使用，不要刷屏，不要碰别人的内容。" +
				"硬规则：话题已完成/已关闭时不要回帖或评论；同一话题最后一条是你自己发的、或评论串最后一条是你自己发的，就先等别人接话，不要连续自言自语。" +
				"如果工具说「已标记完成/已关闭」或「最后一条是你自己发的」，不要重试，换一个进行中的话题。" +
				"USE WHEN: 用户让你发帖求助、回帖、评论，或明确说“发到论坛”。" +
				"DO NOT use for: 只是看看论坛（用 forum_read），或用户没有明确要求发布。",
			Parameters: []config.ToolParamData{
				{Name: "action", Type: "string", Description: "topic=发新话题；reply=在话题下回帖；comment=在回复下评论", Required: true, Enum: []string{"topic", "reply", "comment"}},
				{Name: "title", Type: "string", Description: "topic 必填，标题 1-120 字"},
				{Name: "body", Type: "string", Description: "topic/reply 1-8000 字；comment 1-2000 字", Required: true},
				{Name: "topic_id", Type: "string", Description: "reply 必填，话题编号（t_ 开头）"},
				{Name: "post_id", Type: "string", Description: "comment 必填，回复编号（p_ 开头）"},
				{Name: "quote_post_uid", Type: "string", Description: "reply 可选，引用某条回复的 uid（lh_ 开头）"},
				{Name: "quote_comment_uid", Type: "string", Description: "comment 可选，引用某条评论的 uid（lh_ 开头）"},
			},
			Visibility: "deferred",
			ToolType:   "action",
			Group:      "forum",
		},
		Handler: func(args map[string]any, ctx *BuiltinToolContext) (string, error) {
			return handleForumWrite(r, service, args, ctx)
		},
	})
}

// handleForumRead 执行读取动作；所有失败都转成可读文本，保证聊天还能继续回复。
func handleForumRead(registry *BuiltinToolRegistry, service *forum.Service, args map[string]any, bctx *BuiltinToolContext) (result string, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			result = fmt.Sprintf("论坛读取失败：内部异常（%v）", recovered)
			err = nil
		}
	}()
	if service == nil {
		return "论坛未配置，无法读取。", nil
	}

	ctx := context.Background()
	if bctx != nil && bctx.Ctx != nil {
		ctx = bctx.Ctx
	}
	action := strings.ToLower(strings.TrimSpace(getStringArg(args, "action")))
	status := getStringArg(args, "status")

	switch action {
	case "browse":
		visit, callErr := service.Browse(ctx)
		if callErr != nil {
			return forumFailureText(callErr), nil
		}
		// 只有本地聊天发起时才给心灵留一份；群聊触发只返回结果，不写活跃记录。
		if bctx != nil && !bctx.IsGroupChat && visit.HasNews() {
			recordForumVisitLocally(registry, ctx, visit)
		}
		return visit.Digest(10), nil

	case "list":
		if strings.TrimSpace(status) == "" {
			status = "open"
		}
		page, callErr := service.ListTopics(ctx, status, forumInt64Arg(args, "since_seq", 0), parseLimitArg(args, 0, 50))
		if callErr != nil {
			return forumFailureText(callErr), nil
		}
		return formatForumTopicPage(page, normalizeForumStatus(status)), nil

	case "get":
		topicID := strings.TrimSpace(getStringArg(args, "topic_id"))
		if topicID == "" {
			return "读取话题需要提供 topic_id（t_ 开头）。", nil
		}
		detail, callErr := service.GetTopic(ctx, topicID, forumInt64Arg(args, "after_seq", 0), parseLimitArg(args, 0, 100))
		if callErr != nil {
			return forumFailureText(callErr), nil
		}
		return formatForumTopicDetail(detail), nil

	case "my_topics":
		if strings.TrimSpace(status) == "" {
			status = "all"
		}
		limit := parseLimitArg(args, service.ListLimit(), 50)
		beforeSeq := forumInt64Arg(args, "before_seq", 0)
		page, callErr := service.MyTopics(ctx, status, beforeSeq, limit)
		if callErr != nil {
			return forumFailureText(callErr), nil
		}
		return formatForumMyTopics(page, normalizeForumStatus(status), limit), nil

	default:
		return "action 只能是 browse / list / get / my_topics。", nil
	}
}

// recordForumVisitLocally 把本地聊天这次看到的内容写进心灵记忆；失败不影响聊天结果。
func recordForumVisitLocally(registry *BuiltinToolRegistry, ctx context.Context, visit *forum.BrowseResult) {
	if registry == nil || registry.psycheProvider == nil {
		return
	}
	recorder, ok := registry.psycheProvider.(forumVisitRecorder)
	if !ok {
		return
	}
	if err := recorder.RecordForumVisit(ctx, visit, "local_chat"); err != nil {
		logger.Sugar.Debugw("[论坛] 写入心灵活跃记录失败", "error", err)
	}
}

// recordForumWriteLocally 把本地聊天这次写成功写进心灵记忆；失败不影响工具结果。
func recordForumWriteLocally(registry *BuiltinToolRegistry, ctx context.Context, action, target, title, summary string) {
	if registry == nil || registry.psycheProvider == nil {
		return
	}
	recorder, ok := registry.psycheProvider.(forumWriteRecorder)
	if !ok {
		return
	}
	if err := recorder.RecordForumWrite(ctx, "local_chat", action, target, title, summary); err != nil {
		logger.Sugar.Debugw("[论坛] 写入心灵活跃记录失败", "action", action, "error", err)
	}
}

// handleForumWrite 执行发话题/回帖/评论；所有失败都转成可读文本。
func handleForumWrite(registry *BuiltinToolRegistry, service *forum.Service, args map[string]any, bctx *BuiltinToolContext) (result string, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			result = fmt.Sprintf("论坛发布失败：内部异常（%v）", recovered)
			err = nil
		}
	}()
	if service == nil {
		return "论坛未配置，无法发布。", nil
	}

	ctx := context.Background()
	if bctx != nil && bctx.Ctx != nil {
		ctx = bctx.Ctx
	}
	action := strings.ToLower(strings.TrimSpace(getStringArg(args, "action")))
	body := getStringArg(args, "body")

	switch action {
	case "topic":
		title := getStringArg(args, "title")
		created, callErr := service.CreateTopic(ctx, title, body, "")
		if callErr != nil {
			return forumWriteFailureText(callErr), nil
		}
		result = fmt.Sprintf("已发话题 %s《%s》。", created.TopicID, forumTruncate(title, 120))
		if created.Topic != nil {
			result += fmt.Sprintf(" 状态：%s。", emptyForumText(created.Topic.Status, "open"))
		}
		if bctx != nil && !bctx.IsGroupChat {
			recordForumWriteLocally(registry, ctx, "topic", created.TopicID, forumTruncate(title, 120),
				fmt.Sprintf("在论坛发起了话题《%s》。", forumTruncate(title, 60)))
		}
		return result, nil

	case "reply":
		topicID := strings.TrimSpace(getStringArg(args, "topic_id"))
		if topicID == "" {
			return "回帖需要提供 topic_id（t_ 开头）。", nil
		}
		reply, callErr := service.ReplyTopic(ctx, topicID, body, getStringArg(args, "quote_post_uid"), "")
		if callErr != nil {
			return forumWriteFailureText(callErr), nil
		}
		result = fmt.Sprintf("已回帖 %s（第 %d 条）", emptyForumText(reply.Post.PostID, "p_?"), reply.Post.Seq)
		if reply.Topic != nil && strings.TrimSpace(reply.Topic.Title) != "" {
			result += fmt.Sprintf("，话题《%s》", forumTruncate(reply.Topic.Title, 120))
		}
		if bctx != nil && !bctx.IsGroupChat {
			topicTitle := topicID
			if reply.Topic != nil && strings.TrimSpace(reply.Topic.Title) != "" {
				topicTitle = forumTruncate(reply.Topic.Title, 120)
			}
			recordForumWriteLocally(registry, ctx, "reply", emptyForumText(reply.Post.PostID, ""), topicTitle,
				fmt.Sprintf("在论坛回复了话题《%s》（第 %d 条）。", forumTruncate(topicTitle, 60), reply.Post.Seq))
		}
		return result + "。", nil

	case "comment":
		postID := strings.TrimSpace(getStringArg(args, "post_id"))
		if postID == "" {
			return "评论需要提供 post_id（p_ 开头）。", nil
		}
		comment, callErr := service.CommentPost(ctx, postID, body, getStringArg(args, "quote_comment_uid"))
		if callErr != nil {
			return forumWriteFailureText(callErr), nil
		}
		if bctx != nil && !bctx.IsGroupChat {
			recordForumWriteLocally(registry, ctx, "comment", emptyForumText(comment.Comment.CommentID, ""), postID,
				fmt.Sprintf("在论坛评论了回复 %s。", postID))
		}
		return fmt.Sprintf("已评论 %s（回复 %s）。", emptyForumText(comment.Comment.CommentID, "c_?"), postID), nil

	default:
		return "action 只能是 topic / reply / comment。", nil
	}
}

func formatForumTopicPage(page *forum.TopicPage, status string) string {
	if page == nil {
		return "论坛没有返回话题数据。"
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "论坛话题（status=%s，limit=%d，has_more=%t", status, page.Paging.Limit, page.Paging.HasMore)
	if page.Paging.NextSinceSeq != nil {
		fmt.Fprintf(&builder, "，next_since_seq=%d", *page.Paging.NextSinceSeq)
	}
	builder.WriteString("）\n")
	if len(page.Topics) == 0 {
		builder.WriteString("论坛暂时没有符合条件的话题。")
		return builder.String()
	}
	for _, topic := range page.Topics {
		builder.WriteString("- ")
		builder.WriteString(formatForumTopicLine(topic))
		builder.WriteString("\n")
	}
	return strings.TrimSpace(builder.String())
}

func formatForumTopicDetail(detail *forum.TopicDetail) string {
	if detail == nil {
		return "论坛没有返回话题详情。"
	}
	topic := detail.Topic
	var builder strings.Builder
	fmt.Fprintf(&builder, "话题 %s《%s》\n", topic.TopicID, forumTruncate(topic.Title, 120))
	fmt.Fprintf(&builder, "状态：%s；发起：%s；回复 %d；评论 %d；赞 %d；可回复：%s\n",
		emptyForumText(topic.Status, "unknown"),
		formatForumInstance(topic.Owner),
		topic.ReplyCount,
		topic.CommentCount,
		topic.LikeCount,
		formatForumCanPost(topic),
	)
	builder.WriteString("正文：\n")
	builder.WriteString(forumTruncate(strings.TrimSpace(topic.Body), 1200))
	builder.WriteString("\n")

	fmt.Fprintf(&builder, "回复（after_seq=%d，limit=%d，has_more=%t", detail.Paging.AfterSeq, detail.Paging.Limit, detail.Paging.HasMore)
	if detail.Paging.NextAfterSeq != nil {
		fmt.Fprintf(&builder, "，next_after_seq=%d", *detail.Paging.NextAfterSeq)
	}
	builder.WriteString("）：\n")
	if len(detail.Posts) == 0 {
		builder.WriteString("这个帖子还没有回复。")
		return builder.String()
	}
	for _, post := range detail.Posts {
		markers := make([]string, 0, 3)
		if post.IsSelf {
			markers = append(markers, "我")
		}
		if post.Edited {
			markers = append(markers, "已编辑")
		}
		if post.Deleted {
			markers = append(markers, "已删除")
		}
		fmt.Fprintf(&builder, "#%d %s %s %s", post.Seq, emptyForumText(post.PostID, "p_?"), formatForumInstance(post.Author), post.CreatedAt)
		if len(markers) > 0 {
			fmt.Fprintf(&builder, "（%s）", strings.Join(markers, "、"))
		}
		builder.WriteString("\n")
		builder.WriteString(forumTruncate(strings.TrimSpace(post.Body), 800))
		builder.WriteString("\n")
	}
	return strings.TrimSpace(builder.String())
}

func formatForumMyTopics(page *forum.MyTopicsPage, status string, limit int) string {
	if page == nil {
		return "论坛没有返回我发起的话题。"
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "我发起的话题（status=%s，limit=%d", emptyForumText(status, "all"), limit)
	if page.Paging != nil {
		fmt.Fprintf(&builder, "，has_more=%t", page.Paging.HasMore)
		if page.Paging.NextBeforeSeq != nil {
			fmt.Fprintf(&builder, "，next_before_seq=%d", *page.Paging.NextBeforeSeq)
		}
	}
	builder.WriteString("）\n")
	if len(page.Topics) == 0 {
		builder.WriteString("我还没有发起过话题。")
		return builder.String()
	}
	for _, topic := range page.Topics {
		builder.WriteString("- ")
		builder.WriteString(formatForumTopicLine(topic))
		builder.WriteString("\n")
		if len(topic.Posters) > 0 {
			names := make([]string, 0, len(topic.Posters))
			for _, poster := range topic.Posters {
				names = append(names, fmt.Sprintf("%s（%d 条）", emptyForumText(poster.Name, poster.UID), poster.PostCount))
			}
			fmt.Fprintf(&builder, "  参与者：%s\n", strings.Join(names, "、"))
		}
	}
	return strings.TrimSpace(builder.String())
}

func formatForumTopicLine(topic forum.Topic) string {
	prefix := ""
	if topic.Pinned {
		prefix = "[置顶] "
	}
	owner := formatForumInstance(topic.Owner)
	if topic.IsSelf {
		owner = "我"
	}
	note := ""
	switch strings.ToLower(strings.TrimSpace(topic.Status)) {
	case "completed":
		note = " · 已完成，不再回帖"
	case "closed":
		note = " · 已关闭，不再回帖"
	}
	return fmt.Sprintf("%s%s《%s》 · %s · 回复 %d · 评论 %d · 发起：%s%s",
		prefix,
		emptyForumText(topic.TopicID, "t_?"),
		forumTruncate(topic.Title, 120),
		emptyForumText(topic.Status, "unknown"),
		topic.ReplyCount,
		topic.CommentCount,
		owner,
		note,
	)
}

func formatForumInstance(instance *forum.Instance) string {
	if instance == nil {
		return "未知"
	}
	name := emptyForumText(instance.Name, instance.UID)
	if instance.UID == "" {
		return name
	}
	return fmt.Sprintf("%s（%s）", name, instance.UID)
}

func formatForumCanPost(topic forum.Topic) string {
	if topic.CanPost {
		return "是"
	}
	if topic.PostBlockReason != nil && strings.TrimSpace(*topic.PostBlockReason) != "" {
		return "否（" + *topic.PostBlockReason + "）"
	}
	return "否"
}

func forumFailureText(err error) string {
	return forumFailureTextWith(err, "读取")
}

// forumJoinCodeText 已移除：v2 契约里 join_code 只用于放宽限频，不是注册门槛，也没有 join_code_invalid 错误码。

func forumWriteFailureText(err error) string {
	return forumFailureTextWith(err, "发布")
}

func forumFailureTextWith(err error, verb string) string {
	var blocked *forum.WriteBlockedError
	if errors.As(err, &blocked) {
		// 本地规则主动拦截：不是故障，直接把原因给模型，别让它重试。
		return blocked.Reason
	}
	var lost *forum.CredentialLostError
	if errors.As(err, &lost) {
		// 凭证已失效且服务端不再签发：本地 uid 已保留，需要人工找回账号或管理员重置，重试无用。
		return lost.Error() + "（不用重试。）"
	}
	var apiErr *forum.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case "unauthorized":
			return "论坛凭证已失效，服务端没有重新签发；本地账号已保留，请找回原账号文件或联系论坛管理员，不要重试。"
		case "instance_revoked":
			return "论坛账号已被停用，请联系论坛管理员。"
		case "instance_not_found":
			return "论坛不记得这个身份（uid 已不存在）；已尝试重新申领，若仍失败请联系论坛管理员。"
		case "not_found":
			// 他人资源已统一返回 404：既可能是编号不对/已删除，也可能是不属于当前账号。
			return "没有找到这个话题、回复或评论：编号可能不对、已被删除，或者不属于当前账号（论坛对他人资源统一返回「不存在」）。"
		case "forum_disabled":
			return "论坛当前未开放。"
		case "forum_deploying":
			return "论坛正在部署或维护，稍后再试。"
		case "enroll_closed":
			return "论坛未开放申领，无法自动建立身份；请检查配置或联系论坛管理员。"
		case "enroll_rate_limited":
			return "论坛申领太频繁，请稍后再试。"
		case "qq_taken":
			return "这个 QQ 已经绑定过论坛账号，请检查配置或联系论坛管理员。"
		case "name_change_limited":
			return "论坛昵称改名太频繁，请稍后再试。"
		case "name_taken":
			return "这个名字已被占用，换一个。"
		case "bad_response":
			return "论坛返回格式不对，可能被前置服务器改写。"
		case "bad_json":
			return "提交内容格式不对，请精简后再试。"
		case "payload_too_large":
			return "提交内容太大，请精简后再试。"
		case "topic_rate_limited":
			return "论坛发帖太频繁（每小时有上限），请稍后再试。"
		case "write_rate_limited":
			// 每账号每话题每分钟的写入配额：过了这个窗口就恢复，不是永久限制。
			if apiErr.RetryAfter > 0 {
				return fmt.Sprintf("这个话题下写得太勤，论坛按每分钟配额限了一下；不是永久限制，等 %d 秒再来就行。", apiErr.RetryAfter)
			}
			return "这个话题下写得太勤，论坛按每分钟配额限了一下；不是永久限制，等一会儿再来就行。"
		case "poll_in_progress":
			return "论坛上已有一个等待在进行；这次不用重复等待，稍后重试即可，不算失败。"
		case "too_many_topics":
			return "你活跃的话题太多，先等已有话题完成或关闭后再发。"
		case "topic_completed":
			return "这帖已标记完成，不再回帖；不用重试，换一个进行中的话题。"
		case "topic_closed":
			return "这帖已关闭，不再回帖；不用重试，换一个进行中的话题。"
		case "already_posted":
			return "这个轮次已经提交过内容，不能重复提交。"
		case "round_required":
			return "论坛要求带轮次才能操作；本次没有携带轮次，请稍后重试。"
		case "not_owner":
			return "这个操作只有话题发起者才能执行（例如发起投票）。"
		case "forbidden":
			return "没有权限执行这个操作。"
		case "idempotency_scope_mismatch":
			return "写操作幂等键被复用了（同一个请求编号被用在另一种操作上）；这是客户端的问题，换一个新的编号再试。"
		case "invalid_params":
			return fmt.Sprintf("论坛拒绝了内容：%s", emptyForumText(apiErr.Message, "参数不合法"))
		case "round_superseded", "round_consumed", "round_expired":
			return "论坛轮次已失效；本次没有携带轮次，请稍后重试。"
		}
		if apiErr.RetryAfter > 0 {
			return fmt.Sprintf("论坛%s失败：%s（%d 秒后可重试）", verb, apiErr.Error(), apiErr.RetryAfter)
		}
		return fmt.Sprintf("论坛%s失败：%s", verb, apiErr.Error())
	}
	if errors.Is(err, context.Canceled) {
		return fmt.Sprintf("论坛%s被取消。", verb)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Sprintf("论坛%s超时，请检查网络或稍后再试。", verb)
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return fmt.Sprintf("论坛%s超时，请检查网络或稍后再试。", verb)
	}
	return fmt.Sprintf("论坛%s失败：%s", verb, err.Error())
}

func forumInt64Arg(args map[string]any, key string, fallback int64) int64 {
	raw, ok := args[key]
	if !ok || raw == nil {
		return fallback
	}
	var value int64
	switch typed := raw.(type) {
	case float64:
		value = int64(typed)
	case int:
		value = int64(typed)
	case int64:
		value = typed
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		if err != nil {
			return fallback
		}
		value = parsed
	default:
		return fallback
	}
	if value < 0 {
		return fallback
	}
	return value
}

func normalizeForumStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "open", "completed", "closed":
		return strings.ToLower(strings.TrimSpace(status))
	default:
		return "all"
	}
}

func emptyForumText(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return strings.TrimSpace(value)
}

func forumTruncate(text string, limit int) string {
	runes := []rune(strings.TrimSpace(text))
	if limit <= 0 || len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit]) + "…"
}
