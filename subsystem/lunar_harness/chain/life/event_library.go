package life

// event_library.go 生活事件的备选主题池。
//
// 主题只负责给「生活规划」智能体一个起点与时段约束，具体情节由智能体深度设计。
// 饭点（早餐 / 午餐 / 晚餐 / 点心）与深夜（睡前 / 熬夜）相关内容已完全交给
// 「桌面时间提醒」流程，这里不再包含。

import (
	"time"

	"LunarSubsystem/LunarHarness/agents/LifePlanner"
)

// lifeTheme 一个备选生活主题。
type lifeTheme struct {
	ID     string
	Title  string
	Period string // day / night / any
	Hint   string
}

// lifeThemes 备选主题池：不含饭点与深夜主题。
var lifeThemes = []lifeTheme{
	{ID: "tidy-old-things", Title: "整理旧物", Period: "any", Hint: "翻出旧箱子，整理里面舍不得丢的旧物"},
	{ID: "bookstore", Title: "逛旧书店", Period: LifePlanner.PeriodDay, Hint: "去街角的旧书店淘书"},
	{ID: "park-walk", Title: "公园散步", Period: LifePlanner.PeriodDay, Hint: "去附近的小公园走一走"},
	{ID: "handicraft", Title: "做手工", Period: "any", Hint: "找材料做一件小手工"},
	{ID: "watch-movie", Title: "看一部电影", Period: "any", Hint: "挑一部一直想看的电影一起看"},
	{ID: "balcony-garden", Title: "打理阳台", Period: LifePlanner.PeriodDay, Hint: "收拾阳台、给植物换盆浇水"},
	{ID: "library", Title: "去图书馆", Period: LifePlanner.PeriodDay, Hint: "去图书馆找书、查资料"},
	{ID: "market", Title: "逛市集", Period: LifePlanner.PeriodDay, Hint: "去旧物市集或周末市集逛逛"},
	{ID: "sketch", Title: "写生画画", Period: LifePlanner.PeriodDay, Hint: "带上画本出门写生或在家画一幅画"},
	{ID: "puzzle", Title: "拼图", Period: "any", Hint: "一起拼一幅拼图或解一个谜题"},
	{ID: "deep-clean", Title: "大扫除", Period: LifePlanner.PeriodDay, Hint: "把房间彻底收拾一遍"},
	{ID: "repair", Title: "修一件小家具", Period: "any", Hint: "修好一件有点松动的小家具或小物件"},
	{ID: "photo-walk", Title: "拍照记录", Period: LifePlanner.PeriodDay, Hint: "带着相机或手机在附近拍照记录"},
	{ID: "board-game", Title: "玩桌游", Period: "any", Hint: "拿出桌游或卡牌玩一局"},
	{ID: "postcard", Title: "写明信片", Period: "any", Hint: "写一封信或几张明信片"},
	{ID: "stargaze", Title: "看星星", Period: LifePlanner.PeriodNight, Hint: "夜里到阳台或楼下抬头看星星"},
	{ID: "night-run", Title: "夜跑", Period: LifePlanner.PeriodNight, Hint: "晚上去小区或公园慢跑一圈"},
	{ID: "night-walk", Title: "夜晚散步", Period: LifePlanner.PeriodNight, Hint: "晚上沿着安静的街道散步"},
	{ID: "listen-rain", Title: "听雨听风", Period: LifePlanner.PeriodNight, Hint: "夜里坐在窗边听雨声或风声"},
	{ID: "night-read", Title: "夜读", Period: LifePlanner.PeriodNight, Hint: "晚上找一本书安静地读几章"},
	{ID: "night-view", Title: "看夜景", Period: LifePlanner.PeriodNight, Hint: "晚上去看城市的灯火或远处的夜景"},
	{ID: "night-talk", Title: "阳台吹风", Period: LifePlanner.PeriodNight, Hint: "晚上在阳台吹风，慢慢聊一会儿"},

	// ==== 绘画创作：不同风格的具体原创命题 ====
	{ID: "paint-watercolor-window", Title: "水彩小品：窗边光影", Period: "any", Hint: "用水彩画一幅窗台或街角的光影小品：先定冷暖色调，再铺大色块、点出高光"},
	{ID: "paint-oil-still-life", Title: "油画厚涂：静物一角", Period: "any", Hint: "用厚涂笔触画桌上的杯子、水果或小摆件，练习叠色、笔触方向与明暗关系"},
	{ID: "paint-guofeng-bird-flower", Title: "国风工笔：花鸟小品", Period: "any", Hint: "以白描起稿再层层设色，画一幅小幅国风花鸟，讲究线条与留白"},
	{ID: "paint-minimal-geometry", Title: "极简主义：几何色块", Period: "any", Hint: "只用三种颜色和简单几何形，构一张有节奏感的极简海报或封面"},
	{ID: "paint-ink-landscape", Title: "水墨写意：山水一隅", Period: "any", Hint: "用浓淡墨色写意画远山、近树与大片留白，追求一气呵成的笔意"},
	{ID: "paint-pixel-scene", Title: "数字像素画：像素场景", Period: "any", Hint: "用像素画工具画一个 32x32 的小场景，先定调色板再逐层铺陈细节"},
	{ID: "paint-anime-portrait", Title: "二次元角色立绘", Period: "any", Hint: "设计一位原创角色的半身立绘：先定发型、配色与服装主题，再勾线铺色"},
	{ID: "paint-botanical-sketch", Title: "植物速写与上色", Period: LifePlanner.PeriodDay, Hint: "对着阳台或窗边的植物画一张速写，再用淡彩上色并标注名称"},
	{ID: "paint-season-illustration", Title: "主题插画：窗外的季节", Period: "any", Hint: "以「季节」为题画一张有叙事感的插画，让画面里藏一个小故事"},
	{ID: "paint-abstract-emotion", Title: "抽象涂鸦：情绪色彩", Period: "any", Hint: "用颜色、线条和肌理把当下的情绪画成一幅抽象画，再给作品起个名字"},
	{ID: "paint-collage-paper", Title: "拼贴画：旧纸与布片", Period: "any", Hint: "收集旧报纸、包装纸与布片，剪贴出一幅有层次的拼贴小画"},
	{ID: "paint-postcard-series", Title: "手绘明信片系列", Period: "any", Hint: "围绕同一个主题画三张系列明信片，保持统一配色但构图各有趣味"},
	{ID: "paint-night-sky-watercolor", Title: "水彩夜景：窗外的灯", Period: LifePlanner.PeriodNight, Hint: "用水彩湿画法画夜晚窗外的灯光与倒影，重点处理晕染与亮部"},
	{ID: "paint-ink-comic-page", Title: "黑白漫画单页", Period: "any", Hint: "用黑白线稿画一页原创短漫画，设计分镜、对白框与一个小的情绪转折"},

	// ==== 音乐演奏与创作：原创输出与改编 ====
	{ID: "music-piano-improv", Title: "即兴钢琴小品", Period: "any", Hint: "在键盘上即兴弹一段 30 秒旋律并录下来，再回头记谱整理成小曲"},
	{ID: "music-rain-theme", Title: "主题旋律创作：雨天", Period: "any", Hint: "以「雨天」为题写一段八小节原创主题旋律，配上前奏与收尾"},
	{ID: "music-nursery-jazz", Title: "编曲改造：童谣变爵士", Period: "any", Hint: "挑一段熟悉的童谣旋律，改成爵士或电子风格并写出和弦进行"},
	{ID: "music-guitar-fingerstyle", Title: "吉他指弹小品", Period: "any", Hint: "用吉他编一段可循环的指弹乐句，设计低音走向与泛音点缀"},
	{ID: "music-lyrics-today", Title: "原创歌词与旋律：写给今天", Period: "any", Hint: "为今天发生的事写一段原创歌词，再配上简单旋律并试着唱出来"},
	{ID: "music-harmonica-arrange", Title: "乐器改编：口琴版旋律", Period: "any", Hint: "把一段熟悉的旋律改编成口琴或卡林巴版本，重新安排呼吸与停顿"},
	{ID: "music-desk-percussion", Title: "节奏循环：桌面打击乐", Period: "any", Hint: "用桌面、杯子等日常物品录一段节奏 loop，再叠加两三个声部"},
	{ID: "music-ambient-synth", Title: "电子音乐：夜晚氛围音景", Period: LifePlanner.PeriodNight, Hint: "用合成器或音乐软件做一个夜晚氛围音景，设计铺底、脉冲与远处声响"},
	{ID: "music-four-chords", Title: "和声探索：四和弦小曲", Period: "any", Hint: "只用一个四和弦进行写一段完整小曲，尝试不同节奏与配器"},
	{ID: "music-duet-arrange", Title: "双人合奏编排", Period: "any", Hint: "设计一段月华与琉璃可以轮流接奏的双人合奏片段，标明各自声部与进入点"},
	{ID: "music-remix-melody", Title: "旋律变奏：同一主题三种性格", Period: "any", Hint: "写一个短主题，再做温柔、俏皮、忧伤三种变奏并比较情绪差异"},

	// ==== 故事创作与探讨：大纲、角色、反转、世界观 ====
	{ID: "story-lost-found", Title: "故事大纲：失物招领处", Period: "any", Hint: "设计一个发生在失物招领处的短篇故事大纲：起因、误会、转折与收尾各写清楚"},
	{ID: "story-side-character", Title: "角色塑造：配角小传", Period: "any", Hint: "为一个原创配角写 300 字人物小传，交代外貌、口头禅、秘密与想要的东西"},
	{ID: "story-three-act-twist", Title: "情节反转：三幕短篇", Period: "any", Hint: "构思一个包含一次合理反转的三幕短篇，确保反转在前文有伏笔"},
	{ID: "story-floating-town", Title: "世界观搭建：漂浮小镇", Period: "any", Hint: "搭建一个漂浮小镇的规则、地点、居民与禁忌，画一张简单设定表"},
	{ID: "story-bookstore-guest", Title: "短篇故事：旧书店的客人", Period: "any", Hint: "从一位客人推门写起，写一篇 800 字原创短篇，结尾留一点余味"},
	{ID: "story-radio-dialogue", Title: "对话体小说：夜晚电台", Period: LifePlanner.PeriodNight, Hint: "用对话体写一段电台听众与主播的故事，只靠对白推进情节与情绪"},
	{ID: "story-fable-retold", Title: "寓言新编", Period: "any", Hint: "把一则经典寓言改写到现代背景，保留寓意但换掉角色与结局"},
	{ID: "story-relay-two", Title: "故事接龙：一人一段", Period: "any", Hint: "两人轮流接写一个故事，每人写一段并在结尾留下悬念，最后一起收束"},
	{ID: "story-mystery-puzzle", Title: "悬疑谜题设计", Period: "any", Hint: "设计一个短篇推理谜题，给出三条关键线索、一个误导项与最终真相"},
	{ID: "story-opposite-dialogue", Title: "人物对话：性格碰撞", Period: "any", Hint: "写两个性格完全相反的角色第一次见面的对话，让冲突自然发生"},
	{ID: "story-opening-hooks", Title: "开篇练习：三种开头", Period: "any", Hint: "为同一个故事构思三种不同风格的开头：悬念式、画面式、对白式"},

	// ==== 小程序与小游戏开发：轻量玩法与交互原型 ====
	{ID: "dev-rhythm-clicker", Title: "小游戏原型：点击节奏", Period: "any", Hint: "设计一个点击节奏小游戏的玩法规则、判定方式与界面布局，并写出核心循环"},
	{ID: "dev-idea-notes", Title: "功能小程序：灵感便签", Period: "any", Hint: "构思一个记录灵感的轻量便签小程序：功能清单、页面结构与数据字段"},
	{ID: "dev-merge-blocks", Title: "休闲游戏：合成小方块", Period: "any", Hint: "设计一个合成类休闲小游戏的合成规则、关卡目标与失败条件"},
	{ID: "dev-puzzle-mechanism", Title: "交互逻辑：解谜小机关", Period: "any", Hint: "设计一个三步骤解谜小机关的交互流程，画出状态转移与反馈提示"},
	{ID: "dev-reaction-duel", Title: "小游戏原型：双人反应力", Period: "any", Hint: "构思一个月华与琉璃双人对战的反应力小游戏，说明操作、计分与胜负规则"},
	{ID: "dev-daily-quote", Title: "小程序创意：每日一句", Period: "any", Hint: "设计一个每日推送原创句子的轻量小程序，包含内容来源与推送逻辑"},
	{ID: "dev-balance-curve", Title: "游戏数值：平衡挑战", Period: "any", Hint: "为一个闯关小游戏设计难度曲线、得分规则与道具效果，并解释数值平衡"},
	{ID: "dev-journal-widget", Title: "界面原型：手账打卡", Period: "any", Hint: "画一个手账打卡小程序的页面原型，标出主要控件与交互反馈"},
	{ID: "dev-text-adventure", Title: "文字冒险原型", Period: "any", Hint: "设计一个带分支选择的文字冒险小游戏：三条分支、关键选项与多结局"},
	{ID: "dev-pixel-dodge", Title: "像素小游戏：躲避障碍", Period: "any", Hint: "用像素风构思一个躲避障碍小游戏的核心循环、障碍类型与难度递增方式"},
	{ID: "dev-tool-timer", Title: "功能小程序：专注计时器", Period: "any", Hint: "设计一个专注计时小程序的交互流程，包含开始、暂停、结束与统计反馈"},
	{ID: "dev-card-collection", Title: "小游戏原型：收集卡牌", Period: "any", Hint: "设计一个收集卡牌小游戏的卡池规则、稀有度与每日获取途径"},
}

// pickTheme 按当前昼夜时段随机抽取一个兼容主题，尽量避开近期用过的标题。
func pickTheme(now time.Time, history []string, rngInt func(int) int) (lifeTheme, bool) {
	period := LifePlanner.PeriodOf(now.Hour())
	candidates := make([]lifeTheme, 0, len(lifeThemes))
	for _, theme := range lifeThemes {
		if theme.Period == "any" || theme.Period == period {
			candidates = append(candidates, theme)
		}
	}
	if len(candidates) == 0 {
		return lifeTheme{}, false
	}
	recent := make(map[string]bool, len(history))
	start := len(history) - 8
	if start < 0 {
		start = 0
	}
	for _, title := range history[start:] {
		recent[title] = true
	}
	fresh := make([]lifeTheme, 0, len(candidates))
	for _, theme := range candidates {
		if !recent[theme.Title] {
			fresh = append(fresh, theme)
		}
	}
	if len(fresh) > 0 {
		candidates = fresh
	}
	index := 0
	if rngInt != nil {
		index = rngInt(len(candidates))
	}
	if index < 0 || index >= len(candidates) {
		index = 0
	}
	return candidates[index], true
}
