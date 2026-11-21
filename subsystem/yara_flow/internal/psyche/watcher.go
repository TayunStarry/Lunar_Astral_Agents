package psyche

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/clock"
	"YaraFlow/internal/config"
	"YaraFlow/internal/forum"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/memory"
	"YaraFlow/internal/personality"
	"YaraFlow/internal/platform"
)

// StatusProvider 供聊天链路读取"她现在在干嘛"。
type StatusProvider interface {
	StatusContext() string
}

// Watcher 负责一次完整的"看 B 站视频"活动：解析、采集、总结、落库。
type Watcher struct {
	store  *Store
	client *BiliClient
	sum    *Summarizer
	vision llm.VisionProvider
	cfg    config.PsycheBilibiliConfig

	mu   sync.Mutex
	busy bool

	// 办公任务队列：单 worker，独立于 life 前台的 busy。
	taskOnce sync.Once
	taskCh   chan int64
	// 心跳 / B 站社交轮询只允许注册一次，重复调用 Start* 不会多开 goroutine。
	heartbeatOnce  sync.Once
	biliSocialOnce sync.Once
	// 心跳邮箱：clock 只投递，Tick 在独立 goroutine 里串行执行，
	// 避免一个慢心跳拖住统一时钟的其他调度。
	tickOnce   sync.Once
	tickCh     chan struct{}
	taskWaitMu sync.Mutex
	taskWait   map[int64]chan taskOutcome
	// taskWaited 记录已经通过 WaitTask 当场拿到结果的任务，避免做完再重复通知一次。
	taskWaited        map[int64]bool
	taskNotifyFn      func(groupID, text string)
	localTaskNotifyFn func(text string)
	// 正在跑的任务的取消入口：放弃/停止时中断当前任务，不必等整段跑完。
	taskCancelMu sync.Mutex
	taskCancel   map[int64]context.CancelCauseFunc

	// 心跳/驱力
	stateMu      sync.Mutex
	heartbeatSec int
	// 统一时钟：非 nil 时心跳由 clock 驱动，不再自己起 ticker。
	clockHub         *clock.Hub
	clockDispatcher  clock.Dispatcher
	autoIntervalSec  int
	driveThreshold   float64
	thinkIntervalSec int
	thinkMaxPerHour  int
	sleepEnabled     bool
	sleepStart       string
	sleepEnd         string

	// 预算与熔断：每日 token 上限 + 连续失败退避
	dailyTokenBudget    int
	consecutiveFailures int
	usageMu             sync.Mutex
	usageDay            string
	usageTokens         int
	usageFetchedAt      int64
	lastDormantLogAt    int64

	// 低频思考
	thinker    *Thinker
	thinkMu    sync.Mutex
	thinking   bool
	thinkTimes []int64
	// 自主行为的统一收件箱：触发源只投递，调度器串行执行。
	intentQueue     *IntentQueue
	intentWake      chan struct{}
	intentQueueOnce sync.Once
	intentLoopOnce  sync.Once
	intentMu        sync.Mutex
	intentResults   []IntentResult
	// memModule 记忆模块：思考召回与日记/活动写入都走它，nil 表示未装配。
	memModule *memory.Memory

	// 日记
	diarist            *Diarist
	diaryMu            sync.Mutex
	diarying           bool
	lastDiaryCheck     int64
	diaryMinImportance float64

	// 自我卡
	selfWriter    *SelfWriter
	selfMu        sync.Mutex
	selfing       bool
	lastSelfCheck int64

	// 主动发言
	speaker           *Speaker
	speakFn           func(groupID, text string) error
	selfSpeakObserver func(groupID, text string)
	speakMu           sync.Mutex
	speaking          bool
	lastSpeakAttempt  int64
	lastChatAt        int64
	lastChatByGroup   map[string]int64
	// 群聊满足量按小时封顶，避免活跃群把驱力压到 0。
	satHour       int64
	satSocial     float64
	satBoredom    float64
	satExpression float64
	recentMu      sync.Mutex
	recentByGroup map[string]*groupChat

	// 发言配置（ApplyConfig 热更新）
	speakEnabled         bool
	speakPerGroupDaily   int
	speakGlobalDaily     int
	speakMinIntervalSec  int
	speakExpressionLimit float64
	speakMaxLen          int
	speakMaxEmoji        int
	speakRepeatWindow    int
	speakRepeatThreshold float64
	speakBanned          []string

	// 闲下来时，允不允许她自己把未完成的愿望往前推一步
	wishAutoAdvance bool
	// 自动派活失败后的冷却：同一个愿望刚派失败，先别每十秒重试一次
	wishAdvanceFail map[int64]int64
	// 上一轮想做但被拦住的原因：只用于下一次思考的"别再重复"提示，不进长期念头。
	// 被拦原因以前只写念头、又被召回过滤掉，模型永远学不到"这个愿望是停着的"。
	lastBlocked   string
	lastBlockedAt int64

	// 网页阅读 / 自主搜索
	webReader   func(rawURL string) (string, error)
	webSearcher func(ctx context.Context, query string) (string, error)
	webEnabled  bool

	// 论坛：与聊天工具共用同一个 Service（同一账号和同一浏览游标）
	forumReader func(ctx context.Context) (*forum.BrowseResult, error)
	forumAgent  *ForumAgent

	// 音乐生活：只读公开的歌单/歌词/热评，不依赖本机音乐扩展
	music   *MusicClient
	musicOn bool

	// 看视频时是否读官方字幕、是否把值得学的视频写成 life/notes 下的笔记。
	biliSubtitles bool
	learnNotes    bool

	// B 站互动感知：别人 @ 她/回复她时轮询通知（只读，不调模型）
	biliSocialEnabled    bool
	biliPollMinSec       int
	biliPollMaxSec       int
	biliRequireApproval  bool
	biliTestMode         bool
	biliTopLevelComment  bool
	biliMinCommentSec    int
	biliMentionWhitelist []config.PsycheBiliMentionTarget
	biliSelfMid          int64
	biliResponder        *BiliResponder

	// 办公循环：发群用的文本/文件发送与跨群最近消息（都由宿主注入）。
	fileSendFn       func(groupID, filePath, fileName string) error
	recentMessagesFn RecentMessagesProvider

	// 群聊在场感：别人说话时先攒着，下一次心跳统一结算，避免每条消息都写库
	presenceSocial       float64
	presenceBoredom      float64
	presenceMinute       int64
	presenceMinuteSocial float64
	lastStimulusExpire   int64

	// 群聊六维情绪（快乐/精力/平静/兴奋/好奇/无聊）：只读，用来给自主思考/发言定底色。
	emotion *personality.EmotionalState

	// 回看聊天、判断她自己感不感兴趣（独立模型调用，由 Planner 主动调用）
	interestReviewer *InterestReviewer
	interestMu       sync.Mutex

	// 文件生活：家目录沙箱 + 原生工具循环（下载/解压/翻文件/读文本）
	workRunner      *WorkRunner
	lifeSandbox     *Sandbox
	filesEnabled    bool
	fileURLResolver func(groupID, fileID, fileName string) (string, error)

	// 真听真看：从整段视频抽帧、从歌曲多处采样，交给全模态模型（omni）；失败自动退回文字总结。
	mediaEnabled     bool
	mediaVideoSec    int
	mediaVideoFrames int
	mediaAudioSec    int

	observeCh chan platform.Message
}

const (
	maxPendingStimuli       = 20
	maxPendingStimuliPerGrp = 5
	maxRecentMsgsPerGroup   = 12
	maxTrackedGroups        = 50
)

func NewWatcher(store *Store, cfg config.PsycheBilibiliConfig, provider llm.LLMProvider, vision llm.VisionProvider) *Watcher {
	client := NewBiliClient(cfg.RequestTimeoutSec)
	client.SetAccount(cfg.Account)
	w := &Watcher{
		store:                store,
		client:               client,
		music:                NewMusicClient(cfg.RequestTimeoutSec),
		sum:                  NewSummarizer(provider),
		vision:               vision,
		cfg:                  cfg,
		observeCh:            make(chan platform.Message, 128),
		taskCh:               make(chan int64, 256),
		recentByGroup:        make(map[string]*groupChat),
		biliSubtitles:        cfg.Subtitles,
		learnNotes:           cfg.LearnNotes,
		biliSocialEnabled:    cfg.Social.Enabled,
		biliPollMinSec:       cfg.Social.PollMinSec,
		biliPollMaxSec:       cfg.Social.PollMaxSec,
		biliRequireApproval:  cfg.Social.RequireApproval,
		biliTestMode:         cfg.Social.TestMode,
		biliTopLevelComment:  cfg.Social.TopLevelComment,
		biliMinCommentSec:    cfg.Social.MinCommentInterval,
		biliMentionWhitelist: append([]config.PsycheBiliMentionTarget(nil), cfg.Social.MentionWhitelist...),
		biliResponder:        NewBiliResponder(provider),
	}
	go w.observeLoop()
	return w
}

// SetTaskNotifier 注入"任务完成"回传回调（由主程序接到 GroupProcessor.InjectDirectReply）。
func (w *Watcher) SetTaskNotifier(fn func(groupID, text string)) {
	w.stateMu.Lock()
	w.taskNotifyFn = fn
	w.stateMu.Unlock()
}

// SetLocalTaskNotifier 注入本地私聊任务完成通知回调。
func (w *Watcher) SetLocalTaskNotifier(fn func(text string)) {
	w.stateMu.Lock()
	w.localTaskNotifyFn = fn
	w.stateMu.Unlock()
}

// ObserveGroupMessage 是 GroupProcessor 的入站观察者：只做正则和入队，不调 LLM、不阻塞消息处理。
func (w *Watcher) ObserveGroupMessage(msg platform.Message) {
	if msg.IsSystemEvent || strings.TrimSpace(msg.Content) == "" {
		return
	}
	if !w.Enabled() {
		return
	}
	botQQ := strings.TrimSpace(config.AppConfig.Bot.QQ)
	if msg.FromBot || (botQQ != "" && msg.SenderID == botQQ) {
		// 把自己刚说过的话也留在最近聊天里：主动发言时要能看到"你：..."，
		// 否则她会把自己的回复忘掉，隔一分钟再问一遍自己刚说过的事。
		w.recordRecent(msg)
		return
	}
	w.recordRecent(msg)
	// 群里有别人说话这件事本身就是社交接触：就算这次没轮到她回，
	// 社交/无聊也应该被部分满足，不能只跟"她有没有开口"挂钩。
	w.notePresence()
	select {
	case w.observeCh <- msg:
	default:
		// 队列满时直接丢弃，绝不阻塞聊天主链路；但要留下可追溯的 Warn，不能静默丢。
		logger.Sugar.Warnw("[心灵] 观察队列已满，丢弃消息",
			"group", msg.GroupID, "sender", msg.SenderName,
			"message_id", msg.ID, "content", truncateRunes(msg.Content, 60))
	}
}

func (w *Watcher) observeLoop() {
	for msg := range w.observeCh {
		w.ingestStimulus(msg)
	}
}

func (w *Watcher) ingestStimulus(msg platform.Message) {
	// 群文件分享：NapCat 给的是会过期的链接，这里先记住 file_id，下载前再换新鲜直链。
	if msg.HasFileShare {
		w.stateMu.Lock()
		filesEnabled := w.filesEnabled && w.workRunner != nil
		w.stateMu.Unlock()
		if !filesEnabled {
			return
		}
		name := strings.TrimSpace(msg.FileShareName)
		// 可执行文件不能跑，图片在聊天预处理里已经有描述；这两类进待看只会白开一轮办公。
		if skipSharedFile(name) || skipSharedFile(msg.FileShareURL) {
			logger.Sugar.Debugw("[心灵] 忽略用不上的群文件", "name", name)
			return
		}
		if isOwnTaskArtifactName(name) {
			// 任务失败时办公会把半成品打包成“未完成-*.zip”发回群；平台如果没把自己的
			// 消息标成 bot，这个包会被当成新的“待看文件”，污染后续每一次思考召回。
			logger.Sugar.Debugw("[心灵] 忽略自己的任务失败包", "name", name)
			return
		}
		if name == "" {
			name = "文件"
		}
		refID := "file:" + strings.TrimSpace(msg.FileShareID)
		if strings.TrimSpace(msg.FileShareID) == "" {
			refID = "url:" + shortHash(msg.FileShareURL)
		}
		ctxText := name
		if msg.SenderName != "" {
			ctxText = msg.SenderName + "发了文件：" + name
		}
		groupID := msg.GroupID
		if groupID == "" {
			groupID = "private_" + msg.SenderID
		}
		added, err := w.store.AddStimulus(Stimulus{
			Kind:       "file_link",
			RefID:      refID,
			URL:        strings.TrimSpace(msg.FileShareURL),
			Context:    cleanText(ctxText, 100),
			GroupID:    groupID,
			PersonID:   msg.SenderID,
			SenderName: msg.SenderName,
			Interest:   0.5,
		})
		if err != nil {
			logger.Sugar.Warnw("[心灵] 文件待看入队失败", "error", err, "name", name)
			return
		}
		if added {
			logger.Sugar.Infow("[心灵] 群文件入队", "ref", refID, "group", groupID, "name", name)
			w.bumpCuriosity(0.02)
		}
		return
	}

	bv, ok := ParseBVID(msg.Content)
	kind := "bilibili_link"
	url := ""
	refID := ""
	if ok {
		url = "https://www.bilibili.com/video/" + bv
		refID = bv
	} else if m := b23Re.FindString(msg.Content); m != "" {
		url = m
		refID = "url:" + shortHash(m)
	} else if u := firstPublicURL(msg.Content); u != "" {
		// 需要登录/提取码的群文件和网盘：不进待看，免得她反复去下一个注定失败的链接。
		if isLoginWallURL(u) {
			return
		}
		// 网易云歌曲链接：当"歌"待听，而不是当网页去读。
		if id, ok := parseSongID(u); ok {
			w.stateMu.Lock()
			musicOn := w.musicOn && w.music != nil
			w.stateMu.Unlock()
			if !musicOn {
				return
			}
			kind = "music"
			url = u
			refID = fmt.Sprintf("ne:%d", id)
		} else {
			// 普通链接：能直接读的进网页待看；压缩包/直链这类先当"文件"，等她有空自己下载解压。
			kind = "web_link"
			if isFileCandidateURL(u) {
				// 直链 exe/图片同样没有阅读价值。
				if skipSharedFile(u) {
					return
				}
				kind = "file_link"
				w.stateMu.Lock()
				filesEnabled := w.filesEnabled && w.workRunner != nil
				w.stateMu.Unlock()
				if !filesEnabled {
					return
				}
			}
			url = u
			refID = "url:" + shortHash(u)
		}
	} else {
		return
	}

	groupID := msg.GroupID
	if groupID == "" {
		groupID = "private_" + msg.SenderID
	}
	ctxText := strings.TrimSpace(msg.Content)
	if msg.SenderName != "" {
		ctxText = msg.SenderName + "：" + ctxText
	}
	ctxText = cleanText(ctxText, 100)

	added, err := w.store.AddStimulus(Stimulus{
		Kind:       kind,
		RefID:      refID,
		URL:        url,
		Context:    ctxText,
		GroupID:    groupID,
		PersonID:   msg.SenderID,
		SenderName: msg.SenderName,
		Interest:   0.5,
	})
	if err != nil {
		logger.Sugar.Warnw("[心灵] 待看入队失败", "error", err, "url", url)
		return
	}
	if added {
		logger.Sugar.Infow("[心灵] 群聊 B 站链接入队", "ref", refID, "group", groupID, "sender", msg.SenderName)
		w.bumpCuriosity(0.02)
	}
}

// Stimuli 返回待看队列（默认 pending）。
func (w *Watcher) Stimuli(status string, limit int) ([]Stimulus, error) {
	return w.store.Stimuli(status, limit)
}

// IgnoreStimulus 手动忽略一条待看。
func (w *Watcher) IgnoreStimulus(id int64) error {
	return w.store.SetStimulusStatus(id, "ignored")
}

// OpenStimulus 让当前待看真正被观看；成功后标记 opened。
func (w *Watcher) OpenStimulus(ctx context.Context, id int64) (*ActivityOutcome, error) {
	st, err := w.store.StimulusByID(id)
	if err != nil {
		return nil, err
	}
	if st.Status != "pending" {
		return nil, fmt.Errorf("这条待看已经不是待看状态")
	}

	var out *ActivityOutcome
	switch st.Kind {
	case "web_link":
		res, err := w.ReadWeb(ctx, st.URL)
		if err != nil {
			return nil, err
		}
		out = &ActivityOutcome{Kind: "web", Web: res}
	case "file_link":
		res, err := w.RunWorkTask(ctx, st.URL, st.Context, st.GroupID)
		if err != nil {
			return nil, err
		}
		out = &ActivityOutcome{Kind: "file", File: res}
	case "topic":
		res, err := w.SearchWeb(ctx, st.Context)
		if err != nil {
			return nil, err
		}
		out = &ActivityOutcome{Kind: "search", Search: res}
	case "music":
		res, err := w.ListenMusic(ctx, st.URL, false)
		if err != nil {
			return nil, err
		}
		out = &ActivityOutcome{Kind: "music", Music: res}
	default:
		res, err := w.Watch(ctx, st.URL, false)
		if err != nil {
			return nil, err
		}
		out = &ActivityOutcome{Kind: "bilibili", Watch: res}
	}

	_ = w.store.SetStimulusStatus(id, "opened")
	return out, nil
}

func isOwnTaskArtifactName(name string) bool {
	base := strings.ToLower(strings.TrimSpace(name))
	return strings.HasPrefix(base, "未完成-") && strings.HasSuffix(base, ".zip")
}

func shortHash(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:8])
}

func (w *Watcher) SetVisionProvider(v llm.VisionProvider) { w.vision = v }

// SetWorkRunner 注入"自己动手"的执行器（原生工具循环）和它的家目录沙箱。
func (w *Watcher) SetWorkRunner(r *WorkRunner, box *Sandbox) {
	w.stateMu.Lock()
	w.workRunner = r
	w.lifeSandbox = box
	// r 为 nil 表示办公被关闭（没配置办公模型池）：心灵侧所有办公入口都不再触发。
	if r != nil && w.recentMessagesFn != nil {
		r.SetRecentMessages(w.recentMessagesFn)
	}
	// 发送通道如果先接好了，也同步给办公执行器。
	if r != nil && w.speakFn != nil {
		r.SetTextSender(w.speakFn)
	}
	// 历史任务检索：办公开工前能翻"这件事以前做过没有"。
	if r != nil && w.store != nil {
		r.SetHistory(w.store.SearchTasks)
	}
	w.stateMu.Unlock()
	// 启动时就把 downloads / tmp / notes 建好，别等她第一次动手才出现目录。
	if box != nil {
		if err := box.ensure(); err != nil {
			logger.Sugar.Warnw("[心灵] 初始化家目录失败", "error", err)
		}
	}
	// worker 由主程序在发送通道与通知通道都接好之后再启动，避免启动期任务跑完却找不到回传口。
}

// SetDailyTokenBudget 只同步每日 token 预算；本地测试模式跳过心跳时也要让办公任务可用。
func (w *Watcher) SetDailyTokenBudget(v int) {
	if v <= 0 {
		v = defaultDailyTokenBudget
	}
	w.stateMu.Lock()
	w.dailyTokenBudget = v
	w.stateMu.Unlock()
}

// SetFilesEnabled 只同步文件生活开关；本地测试模式跳过心跳时也要让办公任务可用。
func (w *Watcher) SetFilesEnabled(enabled bool) {
	w.stateMu.Lock()
	w.filesEnabled = enabled
	w.stateMu.Unlock()
}

// SetRecentMessages 注入跨群最近消息读取能力（办公循环用，不按群隔离）。
func (w *Watcher) SetRecentMessages(fn RecentMessagesProvider) {
	w.stateMu.Lock()
	w.recentMessagesFn = fn
	if w.workRunner != nil {
		w.workRunner.SetRecentMessages(fn)
	}
	w.stateMu.Unlock()
}

// SetFileURLResolver 注入"用 file_id 换新鲜群文件直链"的能力（由 QQ 适配器提供）。
// fileName 让适配器在 file_id 解不开时回查群文件列表重新拿编码 token。
func (w *Watcher) SetFileURLResolver(fn func(groupID, fileID, fileName string) (string, error)) {
	w.stateMu.Lock()
	w.fileURLResolver = fn
	w.stateMu.Unlock()
}

// SetEmotionState 注入群聊侧的六维情绪状态：心灵只读，用来决定念头和主动发言的底色。
func (w *Watcher) SetEmotionState(e *personality.EmotionalState) {
	w.stateMu.Lock()
	w.emotion = e
	w.stateMu.Unlock()
}

// moodLabel 当前六维心情标签；没有情绪状态时返回空串。
func (w *Watcher) moodLabel() string {
	w.stateMu.Lock()
	e := w.emotion
	w.stateMu.Unlock()
	if e == nil {
		return ""
	}
	return e.MoodLabel()
}

// SetThinkProvider 指定"想事情"用的模型档（planner 档，独立 prompt，不带决策逻辑）。
func (w *Watcher) SetThinkProvider(p llm.LLMProvider) {
	w.thinker = NewThinker(p)
	// 记忆模块可能先于思考器注入（启动顺序），重建思考器时补上。
	if w.memModule != nil {
		w.thinker.SetMemoryModule(w.memModule)
	}
}

// SetMemoryModule 给思考器注入记忆模块；nil 表示不召回旧记忆。
// 需在 SetThinkProvider 之后调用（后者会重建 thinkers）。
func (w *Watcher) SetMemoryModule(m *memory.Memory) {
	w.memModule = m
	if w.thinker != nil {
		w.thinker.SetMemoryModule(m)
	} else {
		setDefaultMemoryModule(m)
	}
}

// SetDiaryProvider 指定写日记用的模型档。
func (w *Watcher) SetDiaryProvider(p llm.LLMProvider) { w.diarist = NewDiarist(p) }

// SetSelfProvider 指定更新自我卡用的模型档。
func (w *Watcher) SetSelfProvider(p llm.LLMProvider) { w.selfWriter = NewSelfWriter(p) }

// SetSpeakProvider 指定主动发言生成用的模型档。
func (w *Watcher) SetSpeakProvider(p llm.LLMProvider) { w.speaker = NewSpeaker(p) }

// SetWebReader 注入"抓取网页正文"的能力（复用现有 web_search 的抓取链路，不做 LLM 总结）。
func (w *Watcher) SetWebReader(fn func(rawURL string) (string, error)) {
	w.stateMu.Lock()
	w.webReader = fn
	w.stateMu.Unlock()
}

// SetWebSearcher 注入"上网搜索"的能力（复用现有 web_search 多引擎召回）。
func (w *Watcher) SetWebSearcher(fn func(ctx context.Context, query string) (string, error)) {
	w.stateMu.Lock()
	w.webSearcher = fn
	w.stateMu.Unlock()
}

// SetInterestProvider 指定"回看聊天、判断感不感兴趣"用的模型档。
func (w *Watcher) SetInterestProvider(p llm.LLMProvider) {
	w.interestMu.Lock()
	w.interestReviewer = NewInterestReviewer(p)
	w.interestMu.Unlock()
}

// SetSpeaker 注入"把一句话发到指定会话"的发送函数（由 GroupProcessor 提供）。
// 运行时注入，和心跳 goroutine 并发，用 stateMu 保护。
func (w *Watcher) SetSpeaker(fn func(groupID, text string) error) {
	w.stateMu.Lock()
	w.speakFn = fn
	// 办公任务也能在群里说一句话（发计划、问一句），走同一条发送路径。
	if w.workRunner != nil {
		w.workRunner.SetTextSender(fn)
	}
	w.stateMu.Unlock()
}

// SetSelfSpeakObserver 注入"她主动说完一句之后"的观察回调（用于心情判断）。
func (w *Watcher) SetSelfSpeakObserver(fn func(groupID, text string)) {
	w.stateMu.Lock()
	w.selfSpeakObserver = fn
	w.stateMu.Unlock()
}

// SetFileSender 注入"把本地文件发到会话"的发送函数（由 GroupProcessor 提供）。
func (w *Watcher) SetFileSender(fn func(groupID, filePath, fileName string) error) {
	w.stateMu.Lock()
	w.fileSendFn = fn
	w.stateMu.Unlock()
}

func (w *Watcher) Enabled() bool { return w.store.Current().Enabled }

func (w *Watcher) SetEnabled(enabled bool) error { return w.store.SetEnabled(enabled) }

func (w *Watcher) State() State { return w.store.Current() }

func (w *Watcher) Acts(limit int) ([]Act, error) { return w.store.Acts(limit) }

// ActsPage 按游标往前翻活动记录。
func (w *Watcher) ActsPage(limit int, beforeID int64) ([]Act, bool, error) {
	return w.store.ActsPage(limit, beforeID)
}

func (w *Watcher) Thoughts(limit int) ([]Thought, error) { return w.store.Thoughts(limit) }

// ThoughtsPage 按游标往前翻念头。
func (w *Watcher) ThoughtsPage(limit int, beforeID int64) ([]Thought, bool, error) {
	return w.store.ThoughtsPage(limit, beforeID)
}

func (w *Watcher) addThought(kind, content string) {
	if err := w.store.AddThought(kind, content, 0.5); err != nil {
		logger.Sugar.Warnw("[心灵] 写念头失败", "error", err)
	}
}

// noteActionBlocked 记一条"想做但没做成"的说明，供下一轮思考和 WebUI 追溯。
// 同一原因 6 小时内只记一次，避免心跳频繁重试时刷屏。
func (w *Watcher) noteActionBlocked(reason string) {
	reason = cleanText(reason, 120)
	if reason == "" {
		return
	}
	w.stateMu.Lock()
	w.lastBlocked = reason
	w.lastBlockedAt = time.Now().Unix()
	w.stateMu.Unlock()
	recent, err := w.store.ThoughtsSince(time.Now().Add(-6*time.Hour).Unix(), 50)
	if err != nil {
		logger.Sugar.Warnw("[心灵] 读取被拦记录失败", "error", err)
	}
	for _, th := range recent {
		if th.Kind == "activity_blocked" && strings.TrimSpace(th.Content) == reason {
			return
		}
	}
	w.addThought("activity_blocked", reason)
	logger.Sugar.Warnw("[心灵] 动作被拦", "reason", reason)
}

// clearLastBlocked 某件事真的做成了就清掉"上次被拦"的提示，避免一直背着旧包袱。
func (w *Watcher) clearLastBlocked() {
	w.stateMu.Lock()
	w.lastBlocked = ""
	w.lastBlockedAt = 0
	w.stateMu.Unlock()
}

// lastBlockedHint 取上一轮被拦的一句话说明（最多保留 6 小时）。
// 它只出现在"房间现状"里，不进长期念头：模型要的是"别再重复"，不是把它背下来念叨。
func (w *Watcher) lastBlockedHint(now time.Time) string {
	w.stateMu.Lock()
	reason, at := w.lastBlocked, w.lastBlockedAt
	w.stateMu.Unlock()
	if reason == "" || at == 0 || now.Sub(time.Unix(at, 0)) > 6*time.Hour {
		return ""
	}
	return cleanText(reason, 90)
}

// mindThoughts 取"自己冒出来的念头/反思"，以及失败这种真实经历。
// 活动标题和愿望在 prompt 里另有位置；失败原因必须进来，否则下一轮思考看不到为什么没成。
// "被挡住"（activity_blocked）只作回执，不进召回：它会原句被下一轮读到，
// 让模型反复念叨同一件事（愿望 #6 暂停后空转一周就是这么来的）。
func mindThoughts(list []Thought, limit int) []Thought {
	out := make([]Thought, 0, limit)
	for _, th := range list {
		switch th.Kind {
		case "thought", "reflection", "activity_fail":
			out = append(out, th)
		default:
			continue
		}
		if len(out) >= limit {
			break
		}
	}
	return out
}

// recentThoughtContents 取某时间点之后的念头文本，用来判断这次是不是又在重复同一件事。
func recentThoughtContents(list []Thought, since int64) []string {
	out := make([]string, 0, len(list))
	for _, th := range list {
		if th.TS < since {
			continue
		}
		if c := strings.TrimSpace(th.Content); c != "" {
			out = append(out, c)
		}
	}
	return out
}

func hasSimilarThought(content string, known []string) bool {
	for _, k := range known {
		if isSameThought(content, k) {
			return true
		}
	}
	return false
}

// ThinkTrigger 描述"这次思考是谁触发的"。
// Manual 只用于日志/调度展示；RelaxThrottle 才是真正的放行开关：
// 手动入口只放宽每小时思考间隔，预算、任务去重、冷却、done_when 一律照常生效。
type ThinkTrigger struct {
	Manual        bool
	RelaxThrottle bool
	// SourceGroup 本地聊天触发时带 local:<session>，办公任务结果据此回投本地会话。
	SourceGroup string
}

// ThinkNow 让她现在想一次。
func (w *Watcher) ThinkNow(ctx context.Context, trigger ThinkTrigger) (*ThinkResult, error) {
	if !w.Enabled() {
		return nil, ErrDisabled
	}
	if w.thinker == nil {
		return nil, fmt.Errorf("没有配置思考模型")
	}
	// 额度用完就停：手动入口也不放行，避免"点一下就想"绕过每日预算。
	if w.budgetDormant() {
		return nil, nil
	}

	now := time.Now()
	w.thinkMu.Lock()
	if w.thinking {
		w.thinkMu.Unlock()
		return nil, ErrThinkBusy
	}
	if !trigger.RelaxThrottle && !w.allowThinkLocked(now.Unix()) {
		w.thinkMu.Unlock()
		return nil, nil
	}
	w.thinking = true
	w.thinkMu.Unlock()
	defer func() {
		w.thinkMu.Lock()
		w.thinking = false
		w.thinkMu.Unlock()
	}()

	st := w.store.Current()
	logger.Sugar.Debugw("[心灵] 开始思考", "manual", trigger.Manual, "last_think_at", st.LastThinkAt, "next_autowatch_at", st.NextAutoWatchAt)
	// 活动/愿望/下一步各有各的位置；只有真念头算"最近想过什么"，
	// 混进来会让模型照着自己上一轮的句子复述。
	recentAll, _ := w.store.Thoughts(30)
	recent := mindThoughts(recentAll, 5)
	pending, _ := w.store.Stimuli("pending", 5)
	self, _ := w.store.Self()
	wishes, _ := w.store.ActiveWishes(5)
	// 暂停的愿望也要让她看见：否则愿望池空了，她只能靠碎片记忆围着一条已经不推的事空转。
	if paused, perr := w.store.Wishes("paused", 3); perr == nil {
		wishes = append(wishes, paused...)
	}
	// 手动触发如果命中的是“已经不行的写文件”，直接告诉她冷却剩余，不白烧一次模型调用。
	// 自动思考不走这里：它需要先想，再由 executeThinkAction 的冷却判断拦动作。
	if trigger.Manual && len(wishes) > 0 {
		if left, blocked := w.blockedByFailures("file", now); blocked {
			return nil, &ErrThinkCooling{Left: left}
		}
	}

	blocked := map[string]time.Duration{}
	for _, kind := range failureKinds() {
		if left, ok := w.blockedByFailures(kind, now); ok {
			blocked[kind] = left
		}
	}
	res, err := w.thinker.Think(ctx, st, recent, pending, self, wishes, w.thinkCaps(), w.roomSnapshot(), now, w.moodLabel(), blocked, w.dispatchContext())
	if err != nil {
		logger.Sugar.Warnw("[心灵] 思考失败", "error", err)
		// 模型调用已经花掉了 token，失败也要记账，否则预算统计会少算。
		if res != nil && res.Tokens > 0 {
			w.recordUsage("think", res.Tokens)
		}
		// 思考输出坏了也要写回一点：否则下一轮看不到这轮失败，模型仍可能把上一轮
		// 想写的 pause/动作当成已经发生；同时记一次思考时间，避免 heartbeat 立刻重试。
		const failThought = "刚才那次思考的回复没读懂，念头和动作都没有落下来；这一轮别当成已经做过了。"
		if !hasSimilarThought(failThought, recentThoughtContents(recentAll, now.Unix()-6*3600)) {
			w.addThought("activity_fail", failThought)
		}
		if err := w.store.SaveLastThink(now.Unix()); err != nil {
			logger.Sugar.Warnw("[心灵] 记录思考时间失败", "error", err)
		}
		return nil, err
	}
	hadAction := res.Action != nil
	res = w.filterThinkResult(res, w.thinkCaps())
	filteredOut := hadAction && res.Action == nil
	if filteredOut {
		res.BlockedReason = "这次想做的动作需要的能力没开，已跳过"
		w.noteActionBlocked(res.BlockedReason)
	}
	w.recordUsage("think", res.Tokens)

	ts := time.Now().Unix()
	// 六小时内说过一遍的事，不再换个说法写第二遍（模型很容易照着旧句子改几个词）。
	existing := recentThoughtContents(recentAll, ts-6*3600)
	written := 0
	for _, c := range res.Thoughts {
		if hasSimilarThought(c, existing) {
			logger.Sugar.Debugw("[心灵] 念头和最近的重复，跳过", "content", truncateRunes(c, 40))
			continue
		}
		if err := w.store.AddThinkThought("thought", c, 0.5); err != nil {
			logger.Sugar.Warnw("[心灵] 写念头失败", "error", err)
			continue
		}
		existing = append(existing, c)
		written++
	}
	// 有念头没说出来，表达欲会涨：否则在热闹的群里永远攒不到主动开口的阈值。
	if written > 0 {
		w.bumpExpression(float64(written) * 0.03)
	}
	if res.Intent != "" {
		if hasSimilarThought(res.Intent, existing) {
			logger.Sugar.Debugw("[心灵] 下一步和最近的重复，跳过", "content", truncateRunes(res.Intent, 40))
		} else if err := w.store.AddThinkThought("intent", res.Intent, 0.5); err != nil {
			logger.Sugar.Warnw("[心灵] 写念头失败", "error", err)
		}
	}
	if err := w.store.SaveLastThink(ts); err != nil {
		logger.Sugar.Warnw("[心灵] 记录思考时间失败", "error", err)
	}
	// 她对愿望的创建/暂停/结束可以当场落库；但"进度/完成"是事实声明，
	// 只在动作真正执行成功后提交：被能力过滤、冷却拦住、预算用完、
	// 精力见底转休息都不算"已经做了"。task 的进度仍由任务结束回写。
	commitNow := true
	deferWish := false
	if wishOpNeedsSuccess(res.Wish) && hadAction {
		if filteredOut {
			// 动作被能力过滤掉后没有任何人再执行它，这句进度根本无法落地。
			// 以前这里既 defer 又没有回调，进度静默蒸发；现在明确记一笔。
			w.addThought("activity_fail", "这轮想做的事需要的能力没开，进度没记；下一步换个能做的方式。")
			res.Wish = nil
		} else {
			commitNow = false
			// 非 task 的愿望进度挂在动作成功回调上；task 等任务结束由 updateWishFromTask 写。
			deferWish = res.Action != nil && res.Action.Type != "task"
		}
	}
	w.applyWishOp(res.Wish, commitNow)
	// 精力见底是生理硬约束：这次思考不管想做什么，都先歇着。
	// 不能只靠模型自觉选 rest，否则精力 0 时它还可能继续选看片。
	if st.Energy < exhaustedEnergy && (res.Action == nil || res.Action.Type != "rest") {
		wanted := "none"
		if res.Action != nil {
			wanted = res.Action.Type
		}
		// 动作没有执行，返回给 WebUI/本地聊天时不能还挂着一个"要做的事"。
		res.Action = nil
		w.applyRestSatisfaction()
		w.addThought("rest", "精力见底了，先歇一会儿，别硬撑。")
		logger.Sugar.Infow("[心灵] 精力见底，先休息", "energy", st.Energy, "wanted", wanted)
		return res, nil
	}
	// 她自己在这次思考里决定要做什么，这里只负责执行；失败只记日志，不影响思考结果。
	if res.Action != nil {
		var onSuccess func()
		if deferWish && res.Wish != nil {
			op := res.Wish
			onSuccess = func() { w.applyWishOp(op, true) }
		}
		// 任务入队只写库+推队列，本身是同步的；同步执行才能把"被拦原因"带回本轮结果。
		// 看片/听歌/读网页这类会等网络的动作交给统一调度器，不再各自起 goroutine。
		switch {
		case res.Action.Type == "task":
			if reason := w.executeThinkActionWith(res.Action, trigger.Manual, trigger.SourceGroup, onSuccess); reason != "" {
				res.BlockedReason = reason
				res.Action = nil
			}
		case res.Action.Type == "rest" || trigger.Manual:
			// 休息是本地零成本动作；手动入口保持"点了就开始"，不排在队列后面。
			go w.executeThinkActionWith(res.Action, trigger.Manual, trigger.SourceGroup, onSuccess)
		case strings.TrimSpace(res.Action.Type) == "" || res.Action.Type == "none":
			res.Action = nil
		default:
			if !w.enqueueIntent(w.intentForAction(res.Action, trigger.SourceGroup, onSuccess)) {
				res.BlockedReason = "这件事刚安排过，这次不重复排队"
				w.noteActionBlocked(res.BlockedReason)
				res.Action = nil
			}
		}
	}
	// 每轮至少留一条"她选了什么、成没成"，排障时不用再靠猜。
	actionType := "none"
	if res.Action != nil {
		actionType = res.Action.Type
	}
	logger.Sugar.Infow("[心灵] 本轮动作", "type", actionType, "blocked", res.BlockedReason)
	return res, nil
}

// thinkCaps 当前允许她自主选择的能力。B 站回复/@ 走独立轮询，不在自主思考里。
func (w *Watcher) thinkCaps() ThinkCaps {
	st := w.store.Current()
	w.stateMu.Lock()
	web := w.webEnabled
	files := w.filesEnabled && w.workRunner != nil
	music := w.musicOn && w.music != nil
	forum := w.forumReader != nil || (w.forumAgent != nil && w.forumAgent.Available())
	w.stateMu.Unlock()
	return ThinkCaps{Bilibili: st.AutoWatch, Web: web, Files: files, Music: music, Forum: forum}
}

// allowThinkLocked 做每小时思考次数节流；调用方需持有 thinkMu。
func (w *Watcher) allowThinkLocked(now int64) bool {
	limit := w.thinkMaxPerHour
	if limit <= 0 {
		limit = 3
	}
	keep := w.thinkTimes[:0]
	for _, ts := range w.thinkTimes {
		if now-ts < 3600 {
			keep = append(keep, ts)
		}
	}
	w.thinkTimes = keep
	if len(w.thinkTimes) >= limit {
		return false
	}
	w.thinkTimes = append(w.thinkTimes, now)
	return true
}

func (w *Watcher) thinkAsync() {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if _, err := w.ThinkNow(ctx, ThinkTrigger{}); err != nil && !errors.Is(err, ErrDisabled) && !errors.Is(err, ErrThinkBusy) {
		logger.Sugar.Warnw("[心灵] 低频思考没有完成", "error", err)
	}
}

// WriteDiaryNow 写今天的日记。manual=true 时没攒够念头也写（供 WebUI 验证）。
func (w *Watcher) WriteDiaryNow(ctx context.Context, manual bool) (*DiaryResult, error) {
	if !w.Enabled() {
		return nil, ErrDisabled
	}
	if w.diarist == nil {
		return nil, fmt.Errorf("没有配置思考模型")
	}
	// 额度用完时不再自动写日记；手动补写仍然放行。
	if !manual && w.budgetDormant() {
		return nil, nil
	}

	w.diaryMu.Lock()
	if w.diarying {
		w.diaryMu.Unlock()
		return nil, ErrDiaryBusy
	}
	w.diarying = true
	w.diaryMu.Unlock()
	defer func() {
		w.diaryMu.Lock()
		w.diarying = false
		w.diaryMu.Unlock()
	}()

	lastAt, _ := w.store.LatestDiaryAt()
	var thoughts []Thought
	if lastAt > 0 {
		thoughts, _ = w.store.ThoughtsSince(lastAt, 60)
	}
	if len(thoughts) == 0 && !manual && lastAt > 0 {
		return nil, nil
	}
	if len(thoughts) == 0 {
		// 第一篇（还没有上一篇日记）或手动补写：喂最近的念头。
		// 之前这里直接返回，导致第一篇日记永远等不到自动写入，自我卡也就一直空着。
		thoughts, _ = w.store.Thoughts(20)
		// 按时间正序喂给模型，读起来更像一天。
		for i, j := 0, len(thoughts)-1; i < j; i, j = i+1, j-1 {
			thoughts[i], thoughts[j] = thoughts[j], thoughts[i]
		}
	}
	if len(thoughts) == 0 {
		return nil, nil
	}

	details, _ := w.store.RecentDetails(5)
	now := time.Now()
	res, err := w.diarist.Write(ctx, w.store.Current(), thoughts, details, now)
	if err != nil {
		logger.Sugar.Warnw("[心灵] 写日记失败", "error", err)
		return nil, err
	}
	w.recordUsage("diary", res.Tokens)

	d := res.Diary
	d.Day = now.Format("2006-01-02")
	d.ThoughtCount = len(thoughts)
	d.CreatedAt = now.Unix()
	id, err := w.store.InsertDiary(d)
	if err != nil {
		return nil, err
	}
	d.ID = id
	res.Diary = d

	for _, r := range res.Reflections {
		if err := w.store.AddThinkThought("reflection", r, 0.8); err != nil {
			logger.Sugar.Warnw("[心灵] 写反思失败", "error", err)
		}
	}
	go storeDiaryEpisode(d)
	return res, nil
}

// Diaries 返回最近的日记。
func (w *Watcher) Diaries(limit int) ([]Diary, error) { return w.store.Diaries(limit) }

// diaryDue 判断今天攒的念头是否够写一篇日记了。调用方需持有 stateMu。
func (w *Watcher) diaryDue(now time.Time) bool {
	if w.diarist == nil {
		return false
	}
	if now.Unix()-w.lastDiaryCheck < 60 {
		return false
	}
	w.lastDiaryCheck = now.Unix()

	lastAt, err := w.store.LatestDiaryAt()
	if err != nil {
		return false
	}
	sum, n, err := w.store.ThoughtImportanceSince(lastAt)
	if err != nil {
		return false
	}
	threshold := w.diaryMinImportance
	if threshold <= 0 {
		threshold = 4
	}
	return n >= 3 && sum >= threshold
}

func (w *Watcher) diaryAsync() {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	if _, err := w.WriteDiaryNow(ctx, false); err != nil && !errors.Is(err, ErrDisabled) && !errors.Is(err, ErrDiaryBusy) {
		logger.Sugar.Warnw("[心灵] 日常日记没有写成", "error", err)
	}
}

// SelfCard 读取自我卡。
func (w *Watcher) SelfCard() (SelfCard, error) { return w.store.Self() }

// RefreshSelf 用最近日记更新自我卡；没有日记时不凭空生成。
func (w *Watcher) RefreshSelf(ctx context.Context) (*SelfCard, error) {
	if !w.Enabled() {
		return nil, ErrDisabled
	}
	if w.selfWriter == nil {
		return nil, fmt.Errorf("没有配置思考模型")
	}

	w.selfMu.Lock()
	if w.selfing {
		w.selfMu.Unlock()
		return nil, ErrSelfBusy
	}
	w.selfing = true
	w.selfMu.Unlock()
	defer func() {
		w.selfMu.Lock()
		w.selfing = false
		w.selfMu.Unlock()
	}()

	diaries, err := w.store.Diaries(10)
	if err != nil {
		return nil, err
	}
	if len(diaries) == 0 {
		return nil, fmt.Errorf("还没有日记，先写一篇再来更新自我")
	}
	prev, _ := w.store.Self()

	next, tokens, err := w.selfWriter.Update(ctx, diaries, prev)
	if err != nil {
		logger.Sugar.Warnw("[心灵] 更新自我卡失败", "error", err)
		return nil, err
	}
	w.recordUsage("self", tokens)
	next.UpdatedAt = time.Now().Unix()
	if err := w.store.SaveSelf(*next); err != nil {
		return nil, err
	}
	logger.Sugar.Infow("[心灵] 自我卡已更新", "tokens", tokens,
		"tastes", len(next.Tastes), "doing", len(next.Doing), "caring", len(next.Caring))
	return next, nil
}

// selfDue 判断是否该更新自我卡（每 7 天或新日记 ≥ 7 篇）。调用方需持有 stateMu。
func (w *Watcher) selfDue(now time.Time) bool {
	if w.selfWriter == nil {
		return false
	}
	if now.Unix()-w.lastSelfCheck < 3600 {
		return false
	}
	w.lastSelfCheck = now.Unix()

	diaries, err := w.store.Diaries(1)
	if err != nil || len(diaries) == 0 {
		return false
	}
	sc, err := w.store.Self()
	if err != nil {
		return false
	}
	if sc.UpdatedAt == 0 {
		return true
	}
	if now.Unix()-sc.UpdatedAt >= 7*24*3600 {
		return true
	}
	n, err := w.store.CountDiariesSince(sc.UpdatedAt)
	return err == nil && n >= 7
}

func (w *Watcher) selfAsync() {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	if _, err := w.RefreshSelf(ctx); err != nil && !errors.Is(err, ErrDisabled) && !errors.Is(err, ErrSelfBusy) {
		logger.Sugar.Warnw("[心灵] 定期更新自我卡没有完成", "error", err)
	}
}

// StatusContext 返回常驻聊天的一行"此刻/刚刚"状态（≤40 字）。
// 不再按关键词判断：任何问法（"在干嘛""在听什么""那首歌讲了什么"）都能从这一行接住；
// 具体摘要/要点不常驻，用户追问时由 life_status / life_recent 工具去取。
func (w *Watcher) StatusContext() string {
	return lifeStateLine(w.store.Current(), time.Now())
}

// lifeStateLine 一行生活状态，聊天注入与主动发言共用，保证两种场合说法一致。
func lifeStateLine(st State, now time.Time) string {
	if t := cleanText(st.ActivityTitle, 30); st.ActivityKind != "" && t != "" {
		return fmt.Sprintf("【正在做】%s《%s》", activityDoingCN(st.ActivityKind), t)
	}
	// 最近一次活动失败时，不要拿上一次成功的结果冒充"刚刚"。
	if st.LastError != "" && st.UpdatedAt > st.RecentAt {
		return ""
	}
	if !st.IsRecentFresh(now) {
		return ""
	}
	t := cleanText(st.RecentTitle, 30)
	if t == "" {
		return ""
	}
	switch st.RecentKind {
	case "web":
		return fmt.Sprintf("【刚刚】看完了网页《%s》", t)
	case "web_search":
		return fmt.Sprintf("【刚刚】查了「%s」", strings.TrimPrefix(t, "搜索："))
	case "file":
		return fmt.Sprintf("【刚刚】弄完了《%s》", t)
	case "music":
		return fmt.Sprintf("【刚刚】听了《%s》", t)
	default:
		return fmt.Sprintf("【刚刚】看完了视频《%s》", t)
	}
}

func activityDoingCN(kind string) string {
	switch kind {
	case "web":
		return "在看网页"
	case "web_search":
		return "在上网查"
	case "file":
		return "在弄"
	case "music":
		return "在听歌"
	default:
		return "在看视频"
	}
}

// RecentDetails 返回最近活动的可记忆细节（聊天工具 / WebUI 共用）。
func (w *Watcher) RecentDetails(limit int) []LifeDetail {
	list, _ := w.store.RecentDetails(limit)
	return list
}

func truncateRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if max > 0 && len(r) > max {
		return string(r[:max]) + "…"
	}
	return string(r)
}

// StatusJSON 供 WebUI / life_status 工具读取。
func (w *Watcher) StatusJSON() map[string]any {
	st := w.store.Current()
	details, _ := w.store.RecentDetails(3)
	biliEvents, _ := w.store.RecentBiliEvents(3)
	w.enrichBiliEvents(biliEvents)
	return map[string]any{
		"enabled":        st.Enabled,
		"state":          st,
		"recent_details": details,
		"bili_events":    biliEvents,
		"speak":          w.SpeakQuota(),
		"budget":         w.BudgetJSON(),
		"now_unix":       time.Now().Unix(),
	}
}

// RecentJSON 供 WebUI / life_recent 工具读取最近日记与活动细节。
func (w *Watcher) RecentJSON(limit int) map[string]any {
	diaries, _ := w.store.Diaries(limit)
	details, _ := w.store.RecentDetails(limit)
	return map[string]any{
		"diaries": diaries,
		"details": details,
	}
}

// Watch 手动观看：允许重看最近看过的视频（用户点的链接、待看队列里手动打开）。
// 只写观后感，不主动写学习笔记；要笔记请用 WatchLearning（用户明确要求学习时）。
func (w *Watcher) Watch(ctx context.Context, input string, random bool) (*WatchResult, error) {
	return w.watch(ctx, input, random, false, w.canCommentAfterWatch(), false)
}

// WatchLearning 明确要求学习这个视频：看完后如果内容值得，会写一份 life/notes 下的笔记。
// 这是唯一会写视频笔记的入口；自主观看、普通看片、为了回复别人看片都不会写。
// 这里不再顺手发视频评论：学习请求的回复由 B 站互动链路单独处理，避免一条请求发两处。
func (w *Watcher) WatchLearning(ctx context.Context, input string, random bool) (*WatchResult, error) {
	return w.watch(ctx, input, random, false, false, true)
}

func (w *Watcher) canCommentAfterWatch() bool {
	w.stateMu.Lock()
	topLevel := w.biliTopLevelComment
	w.stateMu.Unlock()
	return topLevel && w.biliSocialOn() && w.client.HasAccount()
}

// watchForReply 为了回复别人先看一遍视频：只拿内容和观感，不在看完后自己发评论、也不写笔记。
func (w *Watcher) watchForReply(ctx context.Context, bvid string) (*WatchResult, error) {
	return w.watch(ctx, bvid, false, true, false, false)
}

// WatchAuto 自主观看：同一 BVID 24 小时内不再重复看，随机选片也会重新挑。
// 自主刷视频不写学习笔记——那是用户明确要求时才做的事。
func (w *Watcher) WatchAuto(ctx context.Context, input string, random bool) (*WatchResult, error) {
	return w.watch(ctx, input, random, true, w.canCommentAfterWatch(), false)
}

// watchDedupWindow 自主观看的重复窗口。
// 原来只有 6 小时，结果同一个视频早上看完、晚上又看一遍；改成按天算，
// 同一个 BVID 24 小时内不再自主重看（手动点链接/待看队列仍可重看）。
const watchDedupWindow = 24 * time.Hour

func (w *Watcher) watch(ctx context.Context, input string, random, dedupe, withComment, withNote bool) (*WatchResult, error) {
	if !w.Enabled() {
		return nil, ErrDisabled
	}

	w.mu.Lock()
	if w.busy {
		w.mu.Unlock()
		return nil, ErrBusy
	}
	w.busy = true
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		w.busy = false
		w.mu.Unlock()
	}()

	start := time.Now()
	info, err := w.prepare(ctx, input, random)
	if err != nil {
		return w.failWatch(input, start, err)
	}

	if dedupe {
		// 自主选片时如果撞上刚看过的视频：指定视频直接放弃（让上层回退去随机挑），
		// 随机选片就重新抽，最多抽三次，避免"同一个视频看两遍还写两条记录"。
		for attempt := 0; attempt <= 2; attempt++ {
			if !w.watchedRecently(info.BVID) {
				break
			}
			if !random || attempt == 2 {
				logger.Sugar.Infow("[心灵] 自主观看跳过近期看过的视频", "bvid", info.BVID, "title", info.Title)
				return nil, ErrAlreadyWatched
			}
			info, err = w.prepare(ctx, "", true)
			if err != nil {
				return w.failWatch(input, start, err)
			}
		}
	}

	// 会发评论的观看才需要模拟真人：先在视频页停留一会儿，再开始看。
	warmed := false
	if withComment {
		w.warmUpBeforeWatch(ctx, info)
		warmed = true
	}

	if err := w.store.BeginActivity("bilibili", info.Title, 0); err != nil {
		return nil, err
	}
	w.addThought("activity_start", fmt.Sprintf("看《%s》。", info.Title))

	material := w.collect(ctx, info)

	sum, tokens, sumErr := w.summarizeWatch(ctx, info, material, withComment, withNote)
	if warmed {
		w.reportWatchDone(ctx, info, int(time.Since(start).Seconds()))
	}
	if sum == nil {
		sum = fallbackSummary(info)
	}
	if sumErr != nil {
		logger.Sugar.Warnw("[心灵] 总结失败，使用回退文案", "bvid", info.BVID, "error", sumErr)
	}

	_ = w.store.FinishActivity("bilibili", info.Title, sum.Summary, sum.Feeling)
	w.applyWatchSatisfaction()
	note := strings.TrimSpace(sum.Feeling)
	if note == "" {
		note = cleanText(sum.Summary, 40)
	}
	if withComment {
		// 评论已经在这次看片调用里一起决定了，不再单独叫一次模型。
		video, summary := *info, *sum
		go w.commentAfterWatch(video, summary, note)
	} else {
		w.addThought("activity_done", fmt.Sprintf("《%s》看完了，%s", info.Title, note))
	}

	// 值得学的视频顺手写成 life/notes 下的文档：素材（字幕/要点/感受）都在，立刻落盘最省事。
	notePath := ""
	if withNote && sumErr == nil {
		notePath = w.saveWatchNote(info, material, sum)
		if notePath != "" {
			w.addThought("activity_note", fmt.Sprintf("把《%s》整理成了一份笔记。", info.Title))
		}
	}

	duration := time.Since(start).Milliseconds()
	result := &WatchResult{
		Video:         *info,
		Summary:       *sum,
		CoverDesc:     material.CoverDesc,
		SubtitleLines: material.subtitleLines(),
		NotePath:      notePath,
		Tokens:        tokens,
		DurationMS:    duration,
		FinishedAt:    nowUnix(),
	}
	payload, _ := json.Marshal(result)
	actID, _ := w.insertAct(Act{
		Activity:   "bilibili",
		Target:     info.BVID,
		Title:      info.Title,
		Result:     string(payload),
		Note:       sum.Feeling,
		OK:         sumErr == nil,
		Tokens:     tokens,
		DurationMS: duration,
		Error:      errString(sumErr),
	})
	if sumErr == nil {
		go storeActivityEpisode("bilibili", info.Title, sum.Summary, sum.Feeling, time.Now(), activityRef(actID))
	}

	return result, nil
}

// failWatch 记录一次没开始的观看（解析失败/选片失败），并返回原始错误。
func (w *Watcher) failWatch(target string, start time.Time, err error) (*WatchResult, error) {
	title := "自主选片"
	if t := strings.TrimSpace(target); t != "" {
		title = cleanText(t, 40)
	}
	_ = w.store.FailActivity(err.Error())
	_, _ = w.insertAct(Act{
		Activity: "bilibili", Target: target, Title: title, OK: false,
		Error: err.Error(), DurationMS: time.Since(start).Milliseconds(),
	})
	return nil, err
}

// watchedRecently 这个 BVID 在去重窗口内是否已经成功看过（失败的不算）。
func (w *Watcher) watchedRecently(bvid string) bool {
	if strings.TrimSpace(bvid) == "" {
		return false
	}
	ok, err := w.store.WatchedRecently(bvid, time.Now().Add(-watchDedupWindow).Unix())
	if err != nil {
		return false
	}
	return ok
}

// interestKeywords 从自我卡和人设爱好里取她自己的口味/在做的事，作为选片偏好。
// 自我卡的 tastes 可能因为最近只写技术日记而空着，这时用核心人设里的"爱好"兜底，
// 避免选片完全没有兴趣信号、只能按弹幕密度随机挑。
func (w *Watcher) interestKeywords() []string {
	self, err := w.store.Self()
	if err != nil {
		self = SelfCard{}
	}
	var out []string
	seen := map[string]bool{}
	add := func(items []string, max int) {
		for _, item := range items {
			c := cleanText(item, 20)
			if c == "" || seen[c] {
				continue
			}
			seen[c] = true
			out = append(out, c)
			if max > 0 && len(out) >= max {
				return
			}
		}
	}
	add(self.Tastes, 5)
	add(self.Doing, 6)
	add(self.Caring, 7)
	if len(out) < 5 {
		add(parseHobbies(config.AppConfig.Personality.BaseIdentity), 8)
	}
	if len(out) == 0 {
		out = append(out, "生活")
	}
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

// parseHobbies 从人设文本里抽"爱好/兴趣/喜欢"那一行的关键词。
func parseHobbies(persona string) []string {
	for _, line := range strings.Split(persona, "\n") {
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(t, "爱好") && !strings.HasPrefix(t, "兴趣") && !strings.HasPrefix(t, "喜欢") {
			continue
		}
		t = strings.TrimLeft(t, "爱好的兴趣喜欢")
		t = strings.TrimLeft(t, "：: ")
		parts := strings.FieldsFunc(t, func(r rune) bool {
			return r == '、' || r == '，' || r == ',' || r == '/' || r == '|' || r == ';' || r == '；'
		})
		var out []string
		for _, p := range parts {
			if c := cleanText(p, 12); c != "" {
				out = append(out, c)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

func (w *Watcher) prepare(ctx context.Context, input string, random bool) (*VideoInfo, error) {
	if random || strings.TrimSpace(input) == "" {
		return w.pickRandomVideo(ctx)
	}
	bvid, err := w.client.ResolveBVID(ctx, input)
	if err != nil {
		return nil, err
	}
	return w.client.View(ctx, bvid)
}

// pickRandomVideo 自主选片：排行榜优先，排行榜被风控时用热门，再不行按她的兴趣自己搜。
// 候选统一按"兴趣命中 + 弹幕密度"排序，不单纯按播放量或纯随机。
func (w *Watcher) pickRandomVideo(ctx context.Context) (*VideoInfo, error) {
	interests := w.interestKeywords()
	info, err := w.client.RankingPick(ctx, interests)
	if err == nil {
		return info, nil
	}
	logger.Sugar.Warnw("[心灵] 排行榜选片失败，改用热门", "error", err)
	if info, perr := w.client.PopularPick(ctx, interests); perr == nil {
		return info, nil
	} else {
		logger.Sugar.Warnw("[心灵] 热门选片失败，改用 B 站搜索", "error", perr)
	}

	keywords := interests
	if len(keywords) == 0 {
		keywords = []string{"生活"}
	}
	var cands []VideoInfo
	for _, kw := range keywords {
		bvs, e := w.client.SearchBVIDs(ctx, kw)
		if e != nil {
			logger.Sugar.Debugw("[心灵] 按兴趣搜视频失败", "keyword", kw, "error", e)
			continue
		}
		for _, bv := range bvs {
			if len(cands) >= 12 {
				break
			}
			v, e := w.client.View(ctx, bv)
			if e != nil {
				continue
			}
			if v.Duration < 60 || v.Duration > 1800 || !safeCategory(v.TName) {
				continue
			}
			cands = append(cands, *v)
		}
		if len(cands) >= 12 {
			break
		}
	}
	if len(cands) > 0 {
		if pick := pickScoredVideo(cands, interests); pick != nil {
			return pick, nil
		}
	}
	return nil, err
}

func (w *Watcher) collect(ctx context.Context, info *VideoInfo) watchMaterial {
	var (
		wg       sync.WaitGroup
		danmaku  []DanmakuItem
		comments []Comment
		subs     *SubtitleTrack
	)
	w.stateMu.Lock()
	readSubtitles := w.biliSubtitles
	w.stateMu.Unlock()

	wg.Add(2)
	go func() {
		defer wg.Done()
		d, err := w.client.DanmakuTimed(ctx, info.CID, w.cfg.MaxDanmaku)
		if err != nil {
			logger.Sugar.Warnw("[心灵] 弹幕获取失败", "bvid", info.BVID, "error", err)
			return
		}
		danmaku = d
	}()
	go func() {
		defer wg.Done()
		c, err := w.client.Comments(ctx, info.AID, w.cfg.MaxComments)
		if err != nil {
			logger.Sugar.Warnw("[心灵] 评论获取失败", "bvid", info.BVID, "error", err)
			return
		}
		comments = c
	}()
	if readSubtitles {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := w.client.Subtitles(ctx, info.BVID, info.AID, info.CID)
			if err != nil {
				// 没字幕是常态，不是错误；用 Debug 避免刷满日志。
				logger.Sugar.Debugw("[心灵] 没有可用字幕，按画面/弹幕/热评理解", "bvid", info.BVID, "error", err)
				return
			}
			subs = s
		}()
	}
	wg.Wait()

	coverDesc := ""
	if w.cfg.CoverVision && w.vision != nil && info.CoverURL != "" {
		if data, err := w.client.DownloadCover(ctx, info.CoverURL); err == nil {
			if desc, err := w.vision.DescribeImage(data, "用一两句话描述这张视频封面里有什么，只描述看到的，不猜剧情。"); err == nil {
				coverDesc = cleanText(desc, 300)
			}
		} else {
			logger.Sugar.Warnw("[心灵] 封面下载失败", "bvid", info.BVID, "error", err)
		}
	}
	return watchMaterial{
		Danmaku:   danmaku,
		Comments:  comments,
		Subtitles: subs,
		CoverDesc: coverDesc,
		ScanSec:   w.videoScanSeconds(info.Duration),
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// skippedShareExt 群文件/直链里"她读了也没用"的类型：
// 可执行文件不能运行，图片在聊天预处理里已经描述过，再进待看只会白开一轮办公。
var skippedShareExt = map[string]bool{
	".exe": true, ".msi": true, ".bat": true, ".cmd": true, ".ps1": true,
	".sh": true, ".apk": true, ".dll": true, ".scr": true, ".com": true,
	".vbs": true, ".jar": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
	".bmp": true, ".heic": true, ".svg": true,
}

func skipSharedFile(nameOrURL string) bool {
	p := strings.TrimSpace(nameOrURL)
	if p == "" {
		return false
	}
	if u, err := url.Parse(p); err == nil && u.Path != "" {
		p = u.Path
	}
	return skippedShareExt[strings.ToLower(path.Ext(p))]
}
