package life

// event_library.go 生活事件库：时间槽、场景、权重、内容种子与拼接素材。
//
// 这里全部是纯数据与纯函数，不发起模型推理、不访问网络。
// 事件库按「维度 → 种子 → 细节 / 钩子」组织，引擎负责按时间、场景、
// 冷却与随机权重抽取，并把不同维度的元素拼成一条有生活气的事件。

import (
	"fmt"
	"time"
)

// ==== 时间带 ====

type eventBand string

const (
	bandDeepNight eventBand = "deepnight"
	bandMorning   eventBand = "morning"
	bandForenoon  eventBand = "forenoon"
	bandNoon      eventBand = "noon"
	bandAfternoon eventBand = "afternoon"
	bandEvening   eventBand = "evening"
	bandNight     eventBand = "night"
)

func eventBandOf(now time.Time) eventBand {
	switch hour := now.Hour(); {
	case hour < 5:
		return bandDeepNight
	case hour < 9:
		return bandMorning
	case hour < 11:
		return bandForenoon
	case hour < 14:
		return bandNoon
	case hour < 17:
		return bandAfternoon
	case hour < 21:
		return bandEvening
	default:
		return bandNight
	}
}

// ==== 饭点与点心 ====

// mealSpec 三个固定饭点。
//
// Chance 是当天这个饭点「出现事件」的独立概率，对应跳过概率 1-Chance；
// 窗口内只掷一次，不会因为到点或多次对话而变成强制提醒。
type mealSpec struct {
	ID      string
	Label   string
	Start   int // 从当天 00:00 起的分钟数
	Window  int // 窗口长度（分钟）
	Chance  float64
	Scene   string
	Title   string
	Menus   []string
	Details []string
	Hooks   []string
}

var mealSpecs = []mealSpec{
	{
		ID:     "breakfast",
		Label:  "早餐",
		Start:  6 * 60,
		Window: 70,
		Chance: 0.55,
		Scene:  SceneDining,
		Title:  "早餐时间",
		Menus: []string{
			"豆浆配刚出锅的油条",
			"小笼包和一碗蛋花汤",
			"煎蛋吐司加一杯热牛奶",
			"燕麦粥，上面淋一勺蜂蜜",
			"清汤面，卧一个荷包蛋",
			"昨天剩下的半块面包，烤热了再吃",
			"白粥配一小碟酱菜",
			"饭团和一杯温豆浆",
		},
		Details: []string{
			"厨房里还有一点煮东西的热气",
			"窗外刚亮起来，屋里没开大灯",
			"碗筷摆上桌，发出很轻的一声",
			"水壶刚烧开，壶盖轻轻响",
			"餐桌边的椅子还带着夜里的凉",
		},
		Hooks: []string{
			"问对方想吃什么",
			"说一句自己其实还不太饿",
			"提一句昨天晚上没吃完的东西",
		},
	},
	{
		ID:     "lunch",
		Label:  "午餐",
		Start:  12 * 60,
		Window: 80,
		Chance: 0.62,
		Scene:  SceneDining,
		Title:  "午餐时间",
		Menus: []string{
			"番茄鸡蛋面",
			"青椒肉丝配米饭",
			"一锅简单的蔬菜汤",
			"蛋炒饭，加一点葱花",
			"煎鸡腿和拌黄瓜",
			"昨天剩的菜热一热",
			"外卖点的一份盖饭",
			"饺子，冰箱里正好还有一袋",
		},
		Details: []string{
			"锅盖掀开，白汽一下子涌出来",
			"窗台上的光正好落在桌角",
			"手机放在一边，屏幕还亮着",
			"筷子在碗边搁了一下",
			"厨房的水龙头没关紧，滴了两声",
		},
		Hooks: []string{
			"问对方中午想吃什么",
			"提一句下午还有什么事",
			"说这顿想吃得简单一点",
		},
	},
	{
		ID:     "dinner",
		Label:  "晚餐",
		Start:  18 * 60,
		Window: 85,
		Chance: 0.66,
		Scene:  SceneDining,
		Title:  "晚餐时间",
		Menus: []string{
			"一锅热汤和两样小菜",
			"炒饭，冰箱里有什么就放什么",
			"清蒸鱼配米饭",
			"面条，汤底用今天剩下的菜",
			"炖了一下午的汤",
			"简单的火锅，边煮边吃",
			"煎豆腐和青菜",
			"外卖，但把餐具摆得像样一点",
		},
		Details: []string{
			"窗外已经暗下来，厨房的灯显得更亮",
			"锅里的汤还在小火上咕嘟",
			"餐桌上有一样菜还没端上来",
			"抽油烟机停了以后，屋里安静了一截",
			"碗底还有一点热气",
		},
		Hooks: []string{
			"问对方晚上想吃什么",
			"说一句今天过得怎么样",
			"提一句饭后要不要出去走走",
		},
	},
}

// snackRange 三个随机点心时段各自的可选范围。
type snackRange struct {
	Label  string
	Start  int
	End    int
	Chance float64
	Scene  string
	Menus  []string
	Detail []string
	Hooks  []string
}

var snackRanges = []snackRange{
	{
		Label:  "上午点心",
		Start:  9*60 + 20,
		End:    10*60 + 40,
		Chance: 0.38,
		Scene:  SceneKitchen,
		Menus:  []string{"一块饼干", "半个苹果", "一小把坚果", "一杯酸奶", "昨天买的小蛋糕", "几颗洗好的葡萄"},
		Detail: []string{"还没到午饭，但嘴有点闲", "水杯放在手边，已经喝了一半", "厨房的台面上留着刚洗过的水果"},
		Hooks:  []string{"问对方要不要也来一点", "说只是垫一垫，不算正经吃饭"},
	},
	{
		Label:  "下午点心",
		Start:  14*60 + 20,
		End:    16 * 60,
		Chance: 0.40,
		Scene:  SceneLivingRoom,
		Menus:  []string{"一杯茶和两块饼干", "一小碗切好的水果", "剩下的半块蛋糕", "一杯热可可", "几片烤过的面包", "一小袋海苔"},
		Detail: []string{"下午的光斜进来，落在桌面上", "手边的事情告一段落，想歇几分钟", "杯壁上慢慢起了一层雾"},
		Hooks:  []string{"问对方下午忙不忙", "提一句晚饭前不想吃太多"},
	},
	{
		Label:  "晚间点心",
		Start:  20*60 + 20,
		End:    21*60 + 50,
		Chance: 0.36,
		Scene:  SceneLivingRoom,
		Menus:  []string{"一小碟水果", "一杯温牛奶", "几块苏打饼干", "一勺蜂蜜冲的水", "剩下的甜点", "一小碗热汤"},
		Detail: []string{"夜里的厨房只开了一盏小灯", "窗外已经没什么声音", "杯子捧在手里，温度刚好"},
		Hooks:  []string{"问对方要不要一起坐一会儿", "说这点东西不算夜宵"},
	},
}

// ==== 场景转移 ====

type sceneMove struct {
	To   string
	Lead string
}

// sceneMoves 合法场景转移表：键是当前场景。
var sceneMoves = map[string][]sceneMove{
	SceneLivingRoom: {
		{SceneSofa, "从客厅走到沙发边，坐下来"},
		{SceneLounge, "挪到窗边的躺椅上，把靠垫拍了拍"},
		{SceneKitchen, "起身进了厨房"},
		{SceneBalcony, "推开阳台的玻璃门，走到外面"},
		{SceneBedroom, "往卧室走去"},
		{SceneBathroom, "去了一趟卫生间"},
		{SceneDining, "走到餐桌旁边"},
		{SceneStudy, "在书桌前坐下"},
	},
	SceneSofa: {
		{SceneLivingRoom, "从沙发上起身，回到客厅中间"},
		{SceneKitchen, "从沙发上起来，去厨房倒水"},
		{SceneBalcony, "离开沙发，走到阳台"},
		{SceneBedroom, "起身回卧室"},
		{SceneLounge, "换到窗边的躺椅上"},
		{SceneBathroom, "去卫生间洗了把手"},
	},
	SceneLounge: {
		{SceneLivingRoom, "从躺椅上起来，回到客厅"},
		{SceneSofa, "挪到沙发上"},
		{SceneBalcony, "起身走到阳台"},
		{SceneKitchen, "去厨房看看有什么喝的"},
		{SceneBedroom, "回卧室拿东西"},
	},
	SceneDining: {
		{SceneKitchen, "把碗端回厨房"},
		{SceneLivingRoom, "离开餐桌，回到客厅"},
		{SceneSofa, "饭后在沙发上坐下"},
		{SceneBalcony, "端着水走到阳台"},
	},
	SceneKitchen: {
		{SceneDining, "把做好的东西端到餐桌"},
		{SceneLivingRoom, "从厨房出来，回到客厅"},
		{SceneBalcony, "从厨房走到阳台"},
		{SceneBathroom, "去卫生间洗手"},
		{SceneBedroom, "离开厨房，回卧室"},
	},
	SceneBedroom: {
		{SceneBed, "在床边坐下，把被子掀开一角"},
		{SceneLivingRoom, "从卧室出来，回到客厅"},
		{SceneBalcony, "走到卧室连着的小阳台"},
		{SceneBathroom, "去卫生间"},
		{SceneKitchen, "去厨房倒一杯水"},
	},
	SceneBed: {
		{SceneBedroom, "从床上坐起来，脚落到地上"},
		{SceneLivingRoom, "起身走出卧室"},
		{SceneBathroom, "去一趟卫生间"},
		{SceneKitchen, "去厨房找水喝"},
		{SceneBalcony, "走到阳台透口气"},
	},
	SceneBathroom: {
		{SceneLivingRoom, "从卫生间出来，回到客厅"},
		{SceneBedroom, "回卧室"},
		{SceneKitchen, "去厨房洗手"},
		{SceneBalcony, "走到阳台"},
	},
	SceneBalcony: {
		{SceneLivingRoom, "从阳台回到客厅"},
		{SceneKitchen, "进厨房"},
		{SceneBedroom, "回卧室"},
		{SceneLounge, "在窗边的躺椅上坐下"},
	},
	SceneStudy: {
		{SceneLivingRoom, "离开书桌，回到客厅"},
		{SceneKitchen, "去厨房倒一杯水"},
		{SceneBalcony, "走到阳台活动一下"},
		{SceneBedroom, "回卧室"},
	},
}

// sceneSensory 每个场景的感官细节，用于给事件补一层「现场感」。
var sceneSensory = map[string][]string{
	SceneLivingRoom: {"窗帘被风掀起一角", "茶几上留着半杯温水", "地板被脚步踩出很轻的声响", "墙上的钟走得很慢", "沙发靠垫歪在一边"},
	SceneSofa:       {"靠垫陷下去一块", "毯子搭在扶手边", "遥控器放在触手可及的地方", "沙发皮面有一点凉", "背后的窗透进来一片光"},
	SceneLounge:     {"躺椅轻轻晃了一下", "靠背的角度刚好", "手边的书翻到一半", "窗外的树影落在扶手上", "脚边有一小块阳光"},
	SceneDining:     {"碗筷已经摆好", "桌面擦得很干净", "椅子拉开时有一声轻响", "桌角放着一小碟酱菜", "头顶的灯照得饭菜很暖"},
	SceneKitchen:    {"水槽边还挂着水珠", "灶台上有一层薄薄的油光", "冰箱发出低低的运转声", "抹布搭在水龙头边", "锅盖上有细小的水汽"},
	SceneBedroom:    {"床头灯只开了一盏", "被子叠得不太整齐", "窗帘留了一条缝", "衣柜门没有关严", "地板踩上去有一点凉"},
	SceneBed:        {"枕头被拍松了", "被子掀开一角", "床单上有一道折痕", "床头的水杯还剩一点", "手机屏幕在墙上晃了一下"},
	SceneBathroom:   {"镜子上有一点水雾", "水龙头滴了两声", "毛巾挂在原来的位置", "地砖被水打湿了一小块", "洗手液的味道很淡"},
	SceneBalcony:    {"风从栏杆间穿过来", "晾着的衣角轻轻拍动", "楼下的声音变得很清楚", "花盆里的土有点干", "远处的天色比屋里亮"},
	SceneStudy:      {"桌上的纸摊开着", "笔帽没有盖回去", "屏幕的光照在手背上", "椅子被推开了一点", "书摞到一半就停了"},
}

// ==== 权重表 ====

type eventWeightRow struct {
	Category  EventCategory
	DeepNight float64
	Morning   float64
	Forenoon  float64
	Noon      float64
	Afternoon float64
	Evening   float64
	Night     float64
}

// eventWeightTable 非饭点事件的时段基础权重。
// 饭点与点心不走这张表，由各自的独立概率槽位控制。
var eventWeightTable = []eventWeightRow{
	{EventWeather, 4, 8, 6, 5, 6, 8, 7},
	{EventSocial, 4, 6, 9, 10, 10, 9, 7},
	{EventFood, 3, 5, 7, 9, 8, 9, 7},
	{EventNews, 3, 4, 7, 6, 6, 7, 6},
	{EventCreation, 5, 4, 7, 6, 7, 7, 9},
	{EventVideo, 6, 3, 5, 5, 7, 9, 10},
	{EventShopping, 1, 2, 5, 6, 7, 6, 4},
	{EventConsumption, 2, 2, 4, 5, 6, 6, 5},
	{EventTravel, 2, 2, 4, 4, 6, 5, 5},
	{EventScience, 3, 3, 6, 5, 7, 6, 5},
	{EventFestival, 2, 1, 2, 3, 3, 4, 5},
	{EventWish, 5, 3, 5, 5, 6, 7, 8},
	{EventChore, 2, 7, 8, 9, 7, 7, 6},
	{EventExercise, 1, 5, 4, 3, 5, 6, 4},
	{EventGame, 6, 2, 3, 4, 7, 8, 9},
	{EventBedtime, 10, 0, 0, 0, 0, 1, 6},
	{EventScene, 2, 5, 6, 6, 6, 6, 5},
}

func eventWeightFor(category EventCategory, band eventBand) float64 {
	for _, row := range eventWeightTable {
		if row.Category != category {
			continue
		}
		switch band {
		case bandDeepNight:
			return row.DeepNight
		case bandMorning:
			return row.Morning
		case bandForenoon:
			return row.Forenoon
		case bandNoon:
			return row.Noon
		case bandAfternoon:
			return row.Afternoon
		case bandEvening:
			return row.Evening
		default:
			return row.Night
		}
	}
	return 0
}

// ==== 事件种子 ====

type eventSeed struct {
	ID         string
	Category   EventCategory
	Bands      []eventBand
	Scenes     []string
	ForceScene string
	Weight     float64
	// Anchor 取 creation / wish / festival 时，把真实素材替换进占位符。
	Anchor  string
	Lead    string
	Details []string
	Hooks   []string
}

var genericHooks = []string{
	"随口问对方怎么看",
	"把话递给对方，看对方接不接",
	"说一半停一下，留一点空白",
	"提一句自己的感受，不急着下结论",
}

var eventSeeds = map[EventCategory][]eventSeed{
	EventWeather: {
		{ID: "weather-window", Weight: 1.2, Lead: "{weather}", Details: []string{"{weather_detail}", "{weather_action}", "{sensory}"}, Hooks: []string{"问对方冷不冷", "说一句这样的天气适合待着"}},
		{ID: "weather-light", Weight: 1.0, Lead: "屋里的光线跟着外面的天色变了一点。", Details: []string{"{sensory}", "{weather_detail}"}, Hooks: []string{"提一句天好像要变了", "问对方要不要开灯"}},
		{ID: "weather-laundry", Weight: 0.9, Lead: "想起阳台上还晾着衣服，抬头看了看天。", Details: []string{"{weather_detail}", "栏杆边的衣角动了一下", "{sensory}"}, Hooks: []string{"说要不要去收衣服", "问对方阳台的窗关没关"}},
		{ID: "weather-air", Weight: 0.9, Lead: "空气里的温度变了一点，{season}的感觉更明显了。", Details: []string{"{weather_detail}", "手背碰到桌面，觉得比刚才凉", "{sensory}"}, Hooks: []string{"问对方有没有觉得冷", "提一句想喝点热的"}},
		{ID: "weather-sound", Weight: 0.8, Lead: "外面传来一点天气的声音，屋里跟着静了一瞬。", Details: []string{"{weather_detail}", "窗框轻轻响了一下", "{sensory}"}, Hooks: []string{"让对方听一下外面的声音", "说一句下雨天适合慢一点"}},
	},
	EventSocial: {
		{ID: "social-cat", Weight: 1.1, Lead: "楼下便利店的橘猫又趴在收银台旁边，谁叫都不理。", Details: []string{"它只抬了一下眼皮", "尾巴慢慢扫过台面", "{sensory}"}, Hooks: []string{"问对方要不要下楼看看", "说那只猫看起来很有主意"}},
		{ID: "social-market", Weight: 1.0, Lead: "小区群里在传周末有旧物交换市集。", Details: []string{"有人说可以拿书去换", "公告里还写了时间", "{sensory}"}, Hooks: []string{"问对方想不想去逛逛", "说家里正好有些用不上的东西"}},
		{ID: "social-neighbor", Weight: 0.9, Lead: "隔壁传来搬东西的动静，好像有新邻居。", Details: []string{"拖东西的声音停了一会儿", "门口有人说笑了两句", "{sensory}"}, Hooks: []string{"猜新邻居是什么样的人", "说要不要打个招呼"}},
		{ID: "social-parcel", Weight: 1.0, Lead: "快递员把包裹放在门口，敲了两下门就走了。", Details: []string{"纸箱边角有一点压痕", "门外很快安静下来", "{sensory}"}, Hooks: []string{"问对方最近买了什么", "说这个箱子可以先不拆"}},
		{ID: "social-piano", Weight: 0.8, Lead: "楼上小孩又在练琴，同一段旋律反复了很多遍。", Details: []string{"这次比刚才顺了一点", "停了几秒，又重新开始", "{sensory}"}, Hooks: []string{"问对方会不会觉得吵", "说听久了居然有点习惯"}},
		{ID: "social-tomato", Weight: 0.9, Lead: "楼下阿姨在分自己种的小番茄，红得很实在。", Details: []string{"她顺手塞了一小袋过来", "番茄上还带着一点水", "{sensory}"}, Hooks: []string{"问对方吃不吃", "说改天也可以种一点"}},
	},
	EventFood: {
		{ID: "food-strawberry", Weight: 1.0, Lead: "冰箱里还剩半盒草莓，得赶紧吃掉。", Details: []string{"有几颗已经软了", "盒子底下积了一点水", "{sensory}"}, Hooks: []string{"问对方要不要一起吃", "说可以做成别的东西"}},
		{ID: "food-pudding", Weight: 1.1, Lead: "刷到一个做焦糖布丁的视频，步骤看着不难。", Details: []string{"视频里的糖色很漂亮", "评论区有人说第一次就成功了", "{sensory}"}, Hooks: []string{"问对方想不想试试", "说家里好像有鸡蛋"}},
		{ID: "food-osmanthus", Weight: 0.9, Lead: "柜子里翻出一包没开封的桂花茶。", Details: []string{"包装上落了一点灰", "凑近能闻到很淡的甜香", "{sensory}"}, Hooks: []string{"问对方喝不喝", "说正好配刚才的点心"}},
		{ID: "food-takeout", Weight: 1.0, Lead: "外卖软件上那家店今天满减，菜单翻来翻去还是那几样。", Details: []string{"购物车加了两样又删掉", "预计送达时间比平时久", "{sensory}"}, Hooks: []string{"问对方想吃什么", "说要不还是自己做"}},
		{ID: "food-rice", Weight: 0.9, Lead: "想试试把剩米饭做成锅巴。", Details: []string{"锅底要刷一层薄油", "火候不太好掌握", "{sensory}"}, Hooks: []string{"问对方吃不吃锅巴", "说失败了就当炒饭"}},
		{ID: "food-scallion", Weight: 0.8, Lead: "闻到楼下飘上来的葱油味，忽然有点饿。", Details: []string{"味道里还有一点酱油香", "窗户没关严", "{sensory}"}, Hooks: []string{"问对方闻到了没有", "说要不要也弄点吃的"}},
	},
	EventNews: {
		{ID: "news-offline", Weight: 1.0, Lead: "刚刷到一条讨论，说现在有人开始流行周末把手机调成静音。", Details: []string{"评论区有人说不习惯", "也有人晒了自己的周末安排", "{sensory}"}, Hooks: []string{"问对方能不能做到", "说其实偶尔安静一下也不错"}},
		{ID: "news-movie", Weight: 1.0, Lead: "热搜上在聊一部新上映的电影，评论吵成一片。", Details: []string{"有人说镜头很好看", "也有人说故事没讲明白", "{sensory}"}, Hooks: []string{"问对方想不想看", "说先看看评价再决定"}},
		{ID: "news-deepsea", Weight: 0.9, Lead: "看到一条关于深海探测的新闻，配图很黑很安静。", Details: []string{"画面里只有一小束灯光", "下面的评论区在讨论深海生物", "{sensory}"}, Hooks: []string{"问对方怕不怕深海", "说那种安静有点吸引人"}},
		{ID: "news-city", Weight: 0.8, Lead: "网上在传一张城市夜景的照片，有人说像另一个星球。", Details: []string{"灯光把街道拉得很长", "照片下面有人标了拍摄位置", "{sensory}"}, Hooks: []string{"问对方觉得像不像", "说改天也可以去看看"}},
		{ID: "news-camera", Weight: 0.8, Lead: "刷到一条关于老式相机回潮的帖子。", Details: []string{"有人晒了家里的旧机器", "照片的颗粒感很明显", "{sensory}"}, Hooks: []string{"问对方用过没有", "说旧东西有时候更耐看"}},
	},
	EventCreation: {
		{ID: "creation-draft", Anchor: "creation", Weight: 1.2, Lead: "翻到{creation}，忽然觉得有个细节还能再改。", Details: []string{"当时留下的草稿还在", "颜色比记忆里更淡一点", "{sensory}"}, Hooks: []string{"问对方还记不记得", "说想找个时间重做一遍"}},
		{ID: "creation-half", Anchor: "creation", Weight: 1.0, Lead: "想起{creation}只做了一半，角色还差一点没定下来。", Details: []string{"设定里空着几个位置", "旁边的备注写得很潦草", "{sensory}"}, Hooks: []string{"问对方想补成什么样", "说再拖下去可能就忘了"}},
		{ID: "creation-color", Weight: 0.9, Lead: "看到旧草稿，发现当时的配色比现在大胆。", Details: []string{"有一块颜色现在不太敢用", "线条倒是比现在放松", "{sensory}"}, Hooks: []string{"问对方喜欢哪一种", "说要不要把那种感觉找回来"}},
		{ID: "creation-footage", Weight: 0.9, Lead: "之前拍的素材还躺在文件夹里，一直没剪。", Details: []string{"文件名还是默认的编号", "有一段光线特别好", "{sensory}"}, Hooks: []string{"问对方要不要一起看", "说再放下去就接不上了"}},
		{ID: "creation-ending", Anchor: "creation", Weight: 0.8, Lead: "想给{creation}补一个结尾。", Details: []string{"停在现在这个地方也不算坏", "但总觉得还差一口气", "{sensory}"}, Hooks: []string{"问对方觉得该怎么收", "说想听听另一个人的看法"}},
	},
	EventVideo: {
		{ID: "video-chair", Weight: 1.1, Lead: "首页推了一个修旧椅子的视频，没有解说，只有木头的声音。", Details: []string{"刨花一层层卷起来", "最后上油的时候颜色深了一截", "{sensory}"}, Hooks: []string{"问对方要不要一起看", "说这种视频很解压"}},
		{ID: "video-walk", Weight: 1.0, Lead: "刷到一个城市漫步 vlog，镜头里的巷子很窄。", Details: []string{"两边都是旧楼", "走到拐角时有一家小店的灯亮着", "{sensory}"}, Hooks: []string{"问对方去过没有", "说想照着走一遍"}},
		{ID: "video-octopus", Weight: 0.9, Lead: "看到一个讲章鱼行为的纪录片片段。", Details: []string{"它会用触手去碰不同的东西", "旁白说它们比想象中更会解决问题", "{sensory}"}, Hooks: []string{"问对方觉得章鱼聪不聪明", "说想接着看完整版"}},
		{ID: "video-lamp", Weight: 0.9, Lead: "首页推了一个做手工灯的教程。", Details: []string{"材料铺了一整桌", "灯亮起来的时候屋里一下变暖", "{sensory}"}, Hooks: []string{"问对方想不想做", "说看起来比想象中简单"}},
		{ID: "video-rain", Weight: 0.8, Lead: "刷到一个在海边录的环境音视频。", Details: []string{"只有浪声和风", "画面几乎不动", "{sensory}"}, Hooks: []string{"问对方要不要听一会儿", "说这种声音很容易让人安静"}},
	},
	EventShopping: {
		{ID: "shopping-coat", Weight: 1.0, Lead: "购物车里那件外套降价了。", Details: []string{"页面提示库存不多", "颜色还剩两个", "{sensory}"}, Hooks: []string{"问对方哪个颜色好", "说再等等会不会更便宜"}},
		{ID: "shopping-cups", Weight: 0.9, Lead: "路过楼下小店，橱窗里换了一排杯子。", Details: []string{"有一只杯口做得很薄", "灯光下能看见釉面的小纹路", "{sensory}"}, Hooks: []string{"问对方喜欢哪只", "说家里的杯子其实够用"}},
		{ID: "shopping-nightlight", Weight: 0.9, Lead: "想买一盏小夜灯，挑了半天没决定。", Details: []string{"一款是暖黄的", "另一款可以调亮度", "{sensory}"}, Hooks: []string{"问对方会选哪个", "说太亮的反而不适合卧室"}},
		{ID: "shopping-slippers", Weight: 0.9, Lead: "看到一双很软的拖鞋。", Details: []string{"鞋底摸起来有一点厚度", "颜色是很安静的灰", "{sensory}"}, Hooks: []string{"问对方要不要也买一双", "说旧的那双其实还能穿"}},
		{ID: "shopping-shelf", Weight: 0.8, Lead: "超市货架最上层那盒饼干够不着。", Details: []string{"踮起脚还差一点", "旁边有人伸手帮忙拿了下来", "{sensory}"}, Hooks: []string{"问对方遇到这种情况会怎么办", "说最后还是买了"}},
	},
	EventConsumption: {
		{ID: "consume-candle", Weight: 1.0, Lead: "看到一个新出的香薰，价格有点犹豫。", Details: []string{"评价里说味道很淡", "扩香时间倒是挺长", "{sensory}"}, Hooks: []string{"问对方觉得值不值", "说其实家里还有半瓶"}},
		{ID: "consume-pillow", Weight: 0.9, Lead: "想换掉用了很久的枕套。", Details: []string{"边角已经洗得发白", "新的那套颜色更浅", "{sensory}"}, Hooks: []string{"问对方多久换一次", "说这种东西总是拖很久"}},
		{ID: "consume-coupon", Weight: 0.9, Lead: "购物软件又在推满减券，算来算去差一点才够。", Details: []string{"购物车里多了几样凑单的", "其实真正想买的只有一件", "{sensory}"}, Hooks: []string{"问对方会不会凑单", "说不想为了优惠买没用的东西"}},
		{ID: "consume-tableware", Weight: 0.8, Lead: "看到一套很好看的餐具，但家里已经有一柜子。", Details: []string{"盘子边缘有一圈细线", "价格不算便宜", "{sensory}"}, Hooks: []string{"问对方会不会买", "说好看的东西总是让人犹豫"}},
		{ID: "consume-chair", Weight: 0.8, Lead: "想买一个能放在阳台的小椅子。", Details: []string{"折叠的省地方", "展开的坐着更舒服", "{sensory}"}, Hooks: []string{"问对方选哪种", "说阳台其实一直空着一块"}},
	},
	EventTravel: {
		{ID: "travel-seaside", Weight: 1.0, Lead: "刷到一个海边小城的照片，街道很干净。", Details: []string{"房子都矮矮的", "路边能看见海的一角", "{sensory}"}, Hooks: []string{"问对方想不想去", "说这种地方适合住两天"}},
		{ID: "travel-mountain", Weight: 0.9, Lead: "想起之前说想去山里住两天。", Details: []string{"早上应该会有雾", "晚上大概很安静", "{sensory}"}, Hooks: []string{"问对方还记不记得", "说要不要认真计划一次"}},
		{ID: "travel-road", Weight: 0.8, Lead: "看到一张秋天的公路照，树影落在路面上。", Details: []string{"路边没有什么车", "远处有一条很淡的山线", "{sensory}"}, Hooks: []string{"问对方会不会开车去", "说光是路上的风景就够"}},
		{ID: "travel-route", Weight: 0.9, Lead: "朋友发来一个周末短途路线。", Details: []string{"坐车两个小时能到", "中间有一家评价不错的小店", "{sensory}"}, Hooks: []string{"问对方想不想走一趟", "说可以当天来回"}},
		{ID: "travel-saved", Weight: 0.8, Lead: "地图上收藏的那家小店还没去过。", Details: []string{"标记是很久以前加的", "看照片门口有一棵大树", "{sensory}"}, Hooks: []string{"问对方要不要找个时间", "说再收藏下去可能就忘了"}},
	},
	EventScience: {
		{ID: "science-octopus", Weight: 1.0, Lead: "看到一条冷知识：章鱼有三颗心脏。", Details: []string{"其中一颗在游泳时会停", "所以它们更喜欢爬", "{sensory}"}, Hooks: []string{"问对方以前知不知道", "说这个设计很奇妙"}},
		{ID: "science-honey", Weight: 0.9, Lead: "有人解释说，蜂蜜放很久也不容易坏。", Details: []string{"原因是水分少、酸度高", "前提是密封得好", "{sensory}"}, Hooks: []string{"问对方家里那罐放了多久", "说这种东西总是被忘在柜子里"}},
		{ID: "science-sleep", Weight: 0.9, Lead: "读到一段关于睡眠周期的文章。", Details: []string{"一个周期大约九十分钟", "醒来时刚好在周期末尾会更清醒", "{sensory}"}, Hooks: []string{"问对方一般睡多久", "说难怪有时候越睡越困"}},
		{ID: "science-sky", Weight: 0.8, Lead: "一个视频在讲为什么天空是蓝色的。", Details: []string{"和光被空气散射有关", "傍晚光走得更远，所以会变红", "{sensory}"}, Hooks: []string{"问对方记不记得原理", "说抬头看天的时候会想起这个"}},
		{ID: "science-glow", Weight: 0.8, Lead: "看到关于深海生物发光的科普。", Details: []string{"很多生物自己会发光", "用途可能是求偶，也可能是诱捕", "{sensory}"}, Hooks: []string{"问对方觉得深海可不可怕", "说那种黑里的光很漂亮"}},
	},
	EventFestival: {
		{ID: "festival-calendar", Anchor: "festival", Weight: 1.2, Lead: "日历上快到{festival}了。", Details: []string{"手机提醒已经弹过一次", "街边还没有什么节日的样子", "{sensory}"}, Hooks: []string{"问对方想怎么过", "说不用特意准备也可以"}},
		{ID: "festival-shop", Anchor: "festival", Weight: 1.0, Lead: "看到街边开始卖跟{festival}有关的小东西。", Details: []string{"摆得很随意", "老板说每年这个时候都会进一点", "{sensory}"}, Hooks: []string{"问对方要不要买一个", "说节日的热闹有时候就在这些小东西上"}},
		{ID: "festival-memory", Anchor: "festival", Weight: 0.9, Lead: "想起去年{festival}的时候。", Details: []string{"当时好像也没做什么特别的事", "只记得那天吃了什么", "{sensory}"}, Hooks: []string{"问对方还记得吗", "说今年可以换个过法"}},
		{ID: "festival-reminder", Anchor: "festival", Weight: 0.8, Lead: "手机日历提醒{festival}还有几天。", Details: []string{"提醒是随手设的", "现在看反而有点期待", "{sensory}"}, Hooks: []string{"问对方那天有没有空", "说可以提前想想要不要做点什么"}},
	},
	EventWish: {
		{ID: "wish-list", Anchor: "wish", Weight: 1.2, Lead: "愿望清单上那条「{wish}」还亮着。", Details: []string{"加上去已经有一段时间", "一直没找到合适的时机", "{sensory}"}, Hooks: []string{"问对方要不要一起做", "说再拖下去清单只会越来越长"}},
		{ID: "wish-sudden", Anchor: "wish", Weight: 1.0, Lead: "忽然想起一直想做的那件事：{wish}。", Details: []string{"念头来得没有缘由", "但想起来的时候还是有点心动", "{sensory}"}, Hooks: []string{"问对方最近有没有这种念头", "说想把它排进最近的计划"}},
		{ID: "wish-long", Anchor: "wish", Weight: 0.9, Lead: "翻到愿望清单，发现有一项拖了很久。", Details: []string{"旁边还写着当时的理由", "现在看理由好像也没那么重要", "{sensory}"}, Hooks: []string{"问对方还要不要做", "说有些愿望是不是可以换一个"}},
		{ID: "wish-other", Anchor: "wish", Weight: 0.8, Lead: "看到别人完成了类似的事，想起自己的清单。", Details: []string{"对方发的照片很普通", "但看得出来很高兴", "{sensory}"}, Hooks: []string{"问对方会不会羡慕", "说自己也想试一次"}},
		{ID: "wish-empty", Weight: 0.8, Lead: "忽然想给自己列一张最近想做的事的清单。", Details: []string{"不一定要多大，只要是真的想做", "写下来的时候，有些念头会变得更清楚", "{sensory}"}, Hooks: []string{"问对方最近想做什么", "说可以互相交换一张清单"}},
	},
	EventChore: {
		{ID: "chore-dishes", ForceScene: SceneKitchen, Weight: 1.2, Lead: "碗还没洗，水槽里泡着两个。", Details: []string{"水面浮着一点油花", "洗碗布搭在边上", "{sensory}"}, Hooks: []string{"问对方谁来洗", "说再泡一会儿也不会自己变干净"}},
		{ID: "chore-laundry", ForceScene: SceneBalcony, Weight: 1.1, Lead: "洗衣机发出结束的提示音，该晾衣服了。", Details: []string{"滚筒慢慢停下来", "衣服还带着热气", "{sensory}"}, Hooks: []string{"问对方要不要一起晾", "说今天洗的比想象中多"}},
		{ID: "chore-hang", ForceScene: SceneBalcony, Weight: 1.0, Lead: "晾衣杆上还挂着没收的衣服。", Details: []string{"有一件已经干透了", "另一件袖口还有点潮", "{sensory}"}, Hooks: []string{"说该收衣服了", "问对方摸一下干没干"}},
		{ID: "chore-stove", ForceScene: SceneKitchen, Weight: 1.0, Lead: "灶台边溅了一点油。", Details: []string{"已经凝住了", "抹布就在手边", "{sensory}"}, Hooks: []string{"说趁现在擦掉", "抱怨做饭总是会弄脏"}},
		{ID: "chore-trash", Weight: 0.9, Lead: "垃圾袋快满了。", Details: []string{"袋口还能勉强系上", "门口已经放了一个纸箱", "{sensory}"}, Hooks: []string{"问对方谁下楼扔", "说顺便可以把纸箱带下去"}},
		{ID: "chore-floor", Weight: 0.8, Lead: "地板上有几根头发，扫帚就靠在墙边。", Details: []string{"光一照特别明显", "扫帚上还缠着一点灰", "{sensory}"}, Hooks: []string{"说看不下去了", "问对方要不要一起收拾"}},
		{ID: "chore-fridge", ForceScene: SceneKitchen, Weight: 0.9, Lead: "冰箱里有一盒忘了是什么的剩菜。", Details: []string{"盒盖上写着日期", "已经过了好几天", "{sensory}"}, Hooks: []string{"问对方还记不记得", "说以后得贴清楚标签"}},
		{ID: "chore-cook", ForceScene: SceneKitchen, Weight: 1.1, Lead: "该烧饭了，先把米淘好，电饭煲按下煮饭键。", Details: []string{"指示灯亮起来", "厨房里很快有一点热气", "{sensory}"}, Hooks: []string{"问对方想配什么菜", "说今天想吃得简单一点"}},
	},
	EventExercise: {
		{ID: "exercise-mat", ForceScene: SceneLivingRoom, Weight: 1.1, Lead: "在客厅铺开瑜伽垫，做了几组拉伸。", Details: []string{"肩颈发出很轻的响声", "垫子边缘卷了一点", "{sensory}"}, Hooks: []string{"问对方要不要一起", "说久坐之后身体很僵"}},
		{ID: "exercise-walk", Weight: 1.0, Lead: "想下楼走一圈，但外面有点风。", Details: []string{"窗户被吹得轻轻响", "外套就挂在门边", "{sensory}"}, Hooks: []string{"问对方去不去", "说走十分钟就回来"}},
		{ID: "exercise-neck", Weight: 0.9, Lead: "看到一段十分钟的肩颈放松视频。", Details: []string{"动作都很慢", "旁白一直提醒不要耸肩", "{sensory}"}, Hooks: []string{"问对方脖子酸不酸", "说跟着做一节试试"}},
		{ID: "exercise-badminton", Weight: 0.8, Lead: "羽毛球拍靠在门边很久没动。", Details: []string{"拍线上有一点灰", "手柄的胶带还是上次缠的", "{sensory}"}, Hooks: []string{"问对方还会不会打", "说改天可以找个场地"}},
		{ID: "exercise-squat", Weight: 0.8, Lead: "跟着视频做了几个深蹲，腿有点酸。", Details: []string{"动作比想象中慢", "做到一半就开始数数", "{sensory}"}, Hooks: []string{"问对方能连做几个", "说酸归酸，动一下确实舒服"}},
	},
	EventGame: {
		{ID: "game-daily", Weight: 1.0, Lead: "打开游戏，发现日常任务还没做。", Details: []string{"任务列表排得很整齐", "其中一个只差一次", "{sensory}"}, Hooks: []string{"问对方今天上不上线", "说做完就下"}},
		{ID: "game-puzzle", Weight: 1.0, Lead: "想玩一局解谜，但卡在同一关。", Details: []string{"线索其实已经找齐了", "只是没想通怎么拼", "{sensory}"}, Hooks: []string{"问对方要不要一起看", "说换个脑子可能就通了"}},
		{ID: "game-farm", Weight: 0.9, Lead: "看到游戏里的种田系统更新了。", Details: []string{"多了几种作物", "季节也换了", "{sensory}"}, Hooks: []string{"问对方想种什么", "说这种游戏总让人想慢慢玩"}},
		{ID: "game-online", Weight: 0.8, Lead: "联机列表里有人在线。", Details: []string{"头像亮着", "状态写着「等人」", "{sensory}"}, Hooks: []string{"问对方要不要一起", "说只打一局"}},
		{ID: "game-rhythm", Weight: 0.8, Lead: "音游的新曲谱难度很高。", Details: []string{"前奏一过就开始密集", "排行榜上已经有人全连", "{sensory}"}, Hooks: []string{"问对方试过没有", "说手指跟不上眼睛"}},
	},
	EventBedtime: {
		{ID: "bed-duvet", ForceScene: SceneBed, Weight: 1.2, Lead: "把被子抖开，枕头拍了两下。", Details: []string{"被角慢慢落平", "床垫陷下去一点", "{sensory}"}, Hooks: []string{"问对方困不困", "说今天想早点睡"}},
		{ID: "bed-lamp", ForceScene: SceneBedroom, Weight: 1.1, Lead: "床头灯调到最暗。", Details: []string{"光只够照亮床边", "屋里的其他东西都退到暗处", "{sensory}"}, Hooks: []string{"问对方要不要留一盏", "说太黑反而睡不着"}},
		{ID: "bed-phone", ForceScene: SceneBed, Weight: 1.0, Lead: "手机屏幕的光在墙上晃了一下。", Details: []string{"消息提醒只有一条", "看完也不知道回了什么", "{sensory}"}, Hooks: []string{"说该把手机放下了", "问对方明天要不要早起"}},
		{ID: "bed-sound", ForceScene: SceneBed, Weight: 0.9, Lead: "窗外只剩零星的车声。", Details: []string{"声音远远的", "偶尔有一辆经过，又安静下来", "{sensory}"}, Hooks: []string{"问对方听不听得见", "说这种声音反而让人安心"}},
		{ID: "bed-story", ForceScene: SceneBed, Weight: 1.1, Lead: "想听一个很短的睡前故事。", Details: []string{"故事可以讲一盏会自己走路的灯，天亮前又回到原来的位置", "也可以讲一只总在窗台等雨停的猫", "不用太长，结局安静一点就好"}, Hooks: []string{"问对方想听哪一个", "说自己可以先开个头"}},
	},
}

// ==== 拼接素材 ====

// sparkCompatibility 允许跨维度借一个话题火花的主维度表。
var sparkCompatibility = map[EventCategory][]EventCategory{
	EventWeather:     {EventFood, EventTravel, EventCreation, EventVideo, EventBedtime},
	EventSocial:      {EventNews, EventFood, EventShopping, EventTravel},
	EventFood:        {EventWeather, EventShopping, EventCreation, EventVideo},
	EventNews:        {EventScience, EventSocial, EventTravel, EventVideo},
	EventCreation:    {EventVideo, EventGame, EventWeather, EventBedtime},
	EventVideo:       {EventCreation, EventGame, EventBedtime, EventTravel},
	EventShopping:    {EventConsumption, EventFood, EventSocial},
	EventConsumption: {EventShopping, EventFood, EventTravel},
	EventTravel:      {EventWeather, EventFood, EventVideo, EventCreation},
	EventScience:     {EventNews, EventVideo},
	EventFestival:    {EventFood, EventWish, EventSocial, EventTravel},
	EventWish:        {EventCreation, EventTravel, EventFestival},
	EventChore:       {EventFood, EventWeather, EventExercise},
	EventExercise:    {EventWeather, EventFood, EventVideo},
	EventGame:        {EventVideo, EventCreation, EventBedtime},
	EventBedtime:     {EventCreation, EventVideo, EventWish, EventWeather},
}

// eventSparks 每个维度可被别的维度借走的短句。
var eventSparks = map[EventCategory][]string{
	EventWeather:     {"窗外的光变了一点，屋里跟着暗下来。", "风从窗缝里钻进来，带着一点凉。", "远处好像有雨声，听不真切。"},
	EventSocial:      {"忽然想起楼下那只总趴在门口的猫。", "不知道隔壁今天又在忙什么。", "门口好像有脚步声经过。"},
	EventFood:        {"空气里隐约有一点饭菜味。", "想起冰箱里还有半盒没吃完的东西。", "嘴里忽然想吃一点甜的。"},
	EventNews:        {"又想起刚才刷到的那条讨论。", "网上的人总是能把一件小事说得很热闹。", "有个话题一直在脑子里打转。"},
	EventCreation:    {"脑子里忽然浮出之前那张画的构图。", "想起一个一直没做完的设定。", "手有点痒，想画点什么。"},
	EventVideo:       {"想起刚才没看完的那个视频。", "有个镜头一直在脑子里回放。", "想找个安静的东西看一会儿。"},
	EventShopping:    {"想起购物车里还放着一样没结算的东西。", "有点想出门逛逛。", "看到好看的东西总会多停两秒。"},
	EventConsumption: {"心里那点想买东西的念头又冒出来。", "开始盘算最近是不是花得有点多。", "想给自己添一件小东西。"},
	EventTravel:      {"忽然想起一个很远的地方。", "有点想坐一趟慢车。", "脑子里闪过一条没走过的路。"},
	EventScience:     {"又想起刚才看到的那个冷知识。", "有些事知道了以后就很难当作不知道。", "想把这个说法讲给别人听。"},
	EventFestival:    {"想起日历上圈出来的那个日子。", "节日的味道好像慢慢近了一点。", "不知道今年会不会过得不一样。"},
	EventWish:        {"愿望清单上还有几项没划掉。", "忽然想起一件一直想做的事。", "有些念头放着放着就变成了愿望。"},
	EventChore:       {"想起还有一点家务没做完。", "看到角落里那点乱，心里过了一下。", "有些事不做完总觉得放不下。"},
	EventExercise:    {"坐久了，想站起来动一动。", "肩颈好像又有点僵。", "有点想下楼走两步。"},
	EventGame:        {"想起游戏里还有一局没打完。", "手指有点痒，想点开看看。", "有个关卡一直在脑子里绕。"},
	EventBedtime:     {"夜深了，声音都慢慢低下去。", "有点想把灯关掉。", "困意来得比想象中晚。"},
}

// seasonalWeather 按季节给出「从屋里能观察到」的天气变化，不声称实时预报。
var seasonalWeather = map[string][]string{
	"春": {"窗外飘着很细的雨，玻璃上慢慢积起小水珠。", "风把楼下的树吹得轻轻晃，天光一阵亮一阵暗。", "空气里有一股潮湿的土腥味，像刚下过雨。", "阳光从云缝里露出来，地板上一块光慢慢移动。"},
	"夏": {"天色沉下来，远处传来闷闷的雷声。", "太阳很烈，窗框被晒得发烫。", "一阵急雨打在窗上，声音密得连成一片。", "傍晚的风终于凉了一点，窗帘鼓起来。"},
	"秋": {"风把阳台上的衣角吹得拍着栏杆。", "天高得很，云薄薄地铺着。", "午后阳光斜进来，空气里有一点干燥的味道。", "夜里降温，窗边透进一点凉意。"},
	"冬": {"玻璃上蒙了一层薄雾，外面的树只剩轮廓。", "天暗得很早，屋里不得不提前开灯。", "风从窗缝里钻进来，带着一点刺骨的凉。", "外面安静得厉害，像要下雪。"},
}

var seasonalActions = map[string][]string{
	"春": {"去把窗关小一点", "把晾在外面的衣服收进来", "泡一杯热茶，等雨停"},
	"夏": {"把窗帘拉上挡一挡太阳", "去倒一杯凉水", "把风扇挪近一点"},
	"秋": {"把阳台的衣服收进来", "找一件薄外套", "把窗户推开一点透气"},
	"冬": {"把窗关严", "把毯子拉过来", "去倒一杯热水暖手"},
}

// festivalCalendar 固定公历节日与近似节气。
// 这里只用于「节日气氛」的素材，不作为精确历法或现实公告使用。
var festivalCalendar = map[string]string{
	"01-01": "元旦",
	"02-14": "情人节",
	"05-01": "劳动节",
	"06-01": "儿童节",
	"10-01": "国庆节",
	"12-24": "平安夜",
	"12-25": "圣诞节",
	"12-31": "跨年夜",
	"01-05": "小寒",
	"01-20": "大寒",
	"02-04": "立春",
	"03-05": "惊蛰",
	"04-05": "清明",
	"05-05": "立夏",
	"06-21": "夏至",
	"08-07": "立秋",
	"09-07": "白露",
	"09-23": "秋分",
	"10-08": "寒露",
	"11-07": "立冬",
	"12-07": "大雪",
	"12-21": "冬至",
}

// festivalNear 返回临近的节日 / 节气名与天数差；没有则返回空。
// 只看前后两天，避免把整个月都当成节日。
func festivalNear(now time.Time) (string, int) {
	for offset := -2; offset <= 2; offset++ {
		day := now.AddDate(0, 0, offset)
		if name, ok := festivalCalendar[day.Format("01-02")]; ok {
			return name, offset
		}
	}
	return "", 0
}

func seasonOf(now time.Time) string {
	switch now.Month() {
	case time.March, time.April, time.May:
		return "春"
	case time.June, time.July, time.August:
		return "夏"
	case time.September, time.October, time.November:
		return "秋"
	default:
		return "冬"
	}
}

// eventSceneAllowed 判断种子是否允许在当前场景发生。
func eventSceneAllowed(seed eventSeed, scene string) bool {
	if len(seed.Scenes) == 0 {
		return true
	}
	for _, allowed := range seed.Scenes {
		if allowed == scene {
			return true
		}
	}
	return false
}

// eventBandAllowed 判断种子是否允许在当前时间带发生。
func eventBandAllowed(seed eventSeed, band eventBand) bool {
	if len(seed.Bands) == 0 {
		return true
	}
	for _, allowed := range seed.Bands {
		if allowed == band {
			return true
		}
	}
	return false
}

func mealSpecByID(id string) (mealSpec, bool) {
	for _, spec := range mealSpecs {
		if spec.ID == id {
			return spec, true
		}
	}
	return mealSpec{}, false
}

func formatClock(minute int) string {
	minute = (minute%1440 + 1440) % 1440
	return fmt.Sprintf("%02d:%02d", minute/60, minute%60)
}
