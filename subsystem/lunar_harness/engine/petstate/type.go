package petstate

// type.go 桌宠统一状态（星月币 / 饱食度 / 心情值 / 食物库存 / 购买记录）的领域模型。
//
// 所有数值口径集中在这里与 state.go：桌宠窗口、生活节奏、创作奖励、运行时提示词
// 都只读写同一份状态，不再分别维护 moodState、地面物品或各自的计数器。

import (
	"errors"
	"time"

	"LunarSubsystem/LunarHarness/engine/database"
)

// stateFile 统一状态持久化文件（相对 LocalDir）。
var stateFile = database.RelFor("pet_state.json")

const (
	// PersonaLunar 月华人设标识。
	PersonaLunar = "lunar"
	// PersonaCrystal 琉璃人设标识。
	PersonaCrystal = "crystal"

	// LunarName / CrystalName 人物展示名。
	LunarName   = "月华"
	CrystalName = "琉璃"

	// StateVersion 状态文件版本。
	StateVersion = 1

	// CoinsMax 星月币存储上限，超出部分不再累加。
	CoinsMax = 999
	// DailyAllowanceThreshold 每日检测阈值：余额低于该值时发放小额基础星月币。
	DailyAllowanceThreshold = 99
	// DailyAllowanceAmount 每个自然日发放的小额基础星月币。
	DailyAllowanceAmount = 30
	// InitialCoins 初始星月币。
	InitialCoins = 120

	// SatietyMax 饱食度上限。
	SatietyMax = 100
	// SatietyInitial 初始饱食度。
	SatietyInitial = 70
	// MoodMax / MoodMin 心情值上下限。
	MoodMax = 100
	MoodMin = 0
	// MoodInitial 初始心情值。
	MoodInitial = 60

	// HungryThreshold 饥饿阈值（总上限的 50%）：低于它时自由移动有概率去小卖铺，
	// 且自由移动中会持续流失心情值。
	HungryThreshold = SatietyMax * 50 / 100
	// StarvingThreshold “饥饿值过低”阈值：低于它时自由移动会触发饥饿求助判定：
	// 小卖铺没有现成食物且星月币不足买任何食物时，通知月华自己又饿又没钱。
	StarvingThreshold = 30
	// ComfortableMinSatiety / ComfortableMaxSatiety 月华自行进食时增加心情值的
	// 舒适区间：不太饿也不撑着。
	ComfortableMinSatiety = 30
	ComfortableMaxSatiety = 79
	// OverfullThreshold 吃撑阈值：进食后饱食度高于它时心情值下降。
	OverfullThreshold = 90
	// OverfullMoodPenalty 吃撑时扣除的心情值。
	OverfullMoodPenalty = 12

	// MoveSatietyCost 每次执行移动动作扣除的饱食度。
	MoveSatietyCost = 1

	// HungryMoodDrainMilliPerMinute 饥饿且自由移动时心情值下降速率：
	// 2.000 点/分钟（以千分之一点为单位累计，避免小步长节拍丢精度）。
	HungryMoodDrainMilliPerMinute = 2000

	// InventoryMaxPerKind 单种食物库存上限。
	InventoryMaxPerKind = 10
	// InventoryShelfLife 食物保质期：1 天（24 小时）。
	InventoryShelfLife = 24 * time.Hour
	// PurchaseRecordLimit 小卖铺保留的最近购买记录条数。
	PurchaseRecordLimit = 30
	// MealRecordLimit 统一状态保留的最近进食记录条数（供人格运行时上下文知道自己吃了什么）。
	MealRecordLimit = 20

	// 进食来源：玩家投喂、自己从库存取食、自己在小卖铺购买后吃掉。
	MealSourcePlayerFeed = "player_feed"
	MealSourceInventory  = "inventory"
	MealSourceSelfBuy    = "self_buy"

	// CreationKindImage / CreationKindMusic 月华创作渠道。
	CreationKindImage = "image"
	CreationKindMusic = "music"
	// CreationRewardImage / CreationRewardMusic 每次完成创作发放的星月币。
	CreationRewardImage = 8
	CreationRewardMusic = 15
)

// Food 一种可购买的食物属性配置。
type Food struct {
	// Kind 物品标识。
	Kind string `json:"kind"`
	// Label 展示名。
	Label string `json:"label"`
	// Image 小卖铺商品卡片 / 库存 / 飞行投喂使用的 WebP 图标（相对嵌入桌宠资源根目录）。
	Image string `json:"image"`
	// Frame 月华进食时展示的状态帧（atlas 帧名）。
	Frame string `json:"frame"`
	// IsDrink 是否为饮品。
	IsDrink bool `json:"is_drink,omitempty"`
	// Price 购买价格（星月币）。
	Price int `json:"price"`
	// Satiety 饱食度恢复值。
	Satiety int `json:"satiety"`
	// Mood 心情值恢复值（玩家投喂时总是生效；月华自行进食只在舒适区间生效）。
	Mood int `json:"mood"`
}

var foodCatalog = []Food{
	{Kind: "cake", Label: "蛋糕", Image: "items/cake.webp", Frame: "cake.webp", Price: 12, Satiety: 35, Mood: 10},
	{Kind: "burger", Label: "汉堡", Image: "items/burger.webp", Frame: "burger.webp", Price: 10, Satiety: 45, Mood: 6},
	{Kind: "watermelon", Label: "西瓜", Image: "items/watermelon.webp", Frame: "watermelon.webp", Price: 6, Satiety: 25, Mood: 8},
	{Kind: "noodles", Label: "面条", Image: "items/noodles.webp", Frame: "noodles.webp", Price: 8, Satiety: 40, Mood: 7},
	{Kind: "drink", Label: "饮料", Image: "items/drink.webp", Frame: "drink.webp", IsDrink: true, Price: 4, Satiety: 12, Mood: 5},
	{Kind: "fruit_tea", Label: "果茶", Image: "items/fruit_tea.webp", Frame: "fruit_tea.webp", IsDrink: true, Price: 6, Satiety: 18, Mood: 7},
}

// Catalog 返回全部食物定义的副本（按展示顺序）。
func Catalog() []Food {
	out := make([]Food, len(foodCatalog))
	copy(out, foodCatalog)
	return out
}

// FoodByKind 查找食物定义。
func FoodByKind(kind string) (Food, bool) {
	for _, food := range foodCatalog {
		if food.Kind == kind {
			return food, true
		}
	}
	return Food{}, false
}

// MinFoodPrice 返回最便宜食物的价格（用于判断余额是否足够买任何食物）。
func MinFoodPrice() int {
	if len(foodCatalog) == 0 {
		return 0
	}
	minPrice := foodCatalog[0].Price
	for _, food := range foodCatalog[1:] {
		if food.Price < minPrice {
			minPrice = food.Price
		}
	}
	return minPrice
}

// InventoryBatch 一批入库的食物（同一种食物可有多批，各自按购买时间计算保质期）。
type InventoryBatch struct {
	Kind      string `json:"kind"`
	Label     string `json:"label"`
	Count     int    `json:"count"`
	BoughtAt  int64  `json:"bought_at"`
	ExpiresAt int64  `json:"expires_at"`
}

// PurchaseRecord 一条购买记录：谁在什么时候买了什么、买了多少。
type PurchaseRecord struct {
	At        int64  `json:"at"`
	Buyer     string `json:"buyer"`
	Kind      string `json:"kind"`
	Label     string `json:"label"`
	Count     int    `json:"count"`
	UnitPrice int    `json:"unit_price"`
	Total     int    `json:"total"`
}

// MealRecord 一条实际进食记录：谁在什么时候吃了什么、来源、数值变化。
// 进入 RuntimeGuidance 后，月华在后续回合里能准确知道自己吃了哪种食物。
type MealRecord struct {
	At            int64  `json:"at"`
	Persona       string `json:"persona"`
	Kind          string `json:"kind"`
	Label         string `json:"label"`
	Source        string `json:"source"`
	SatietyBefore int    `json:"satiety_before"`
	SatietyAfter  int    `json:"satiety_after"`
	MoodDelta     int    `json:"mood_delta,omitempty"`
	Overstuffed   bool   `json:"overstuffed,omitempty"`
}

// InventoryItem 按种类聚合后的库存视图。
type InventoryItem struct {
	Kind      string `json:"kind"`
	Label     string `json:"label"`
	Count     int    `json:"count"`
	ExpiresAt int64  `json:"expires_at"`
}

// Snapshot 统一状态的只读快照（UI / 提示词 / 判定共用）。
type Status struct {
	Coins      int              `json:"coins"`
	Satiety    map[string]int   `json:"satiety"`
	Mood       map[string]int   `json:"mood"`
	Inventory  []InventoryItem  `json:"inventory"`
	Records    []PurchaseRecord `json:"records"`         // 最新在前
	Meals      []MealRecord     `json:"meals,omitempty"` // 最近进食记录，最新在前
	HasShopPos bool             `json:"has_shop_pos"`
	ShopX      int              `json:"shop_x"`
	ShopY      int              `json:"shop_y"`
	Today      string           `json:"today"`
	Version    uint64           `json:"version"`
}

// SatietyOf 读取指定人格的饱食度。
func (s Status) SatietyOf(persona string) int {
	if value, ok := s.Satiety[persona]; ok {
		return value
	}
	return SatietyInitial
}

// MoodOf 读取指定人格的心情值。
func (s Status) MoodOf(persona string) int {
	if value, ok := s.Mood[persona]; ok {
		return value
	}
	return MoodInitial
}

// InventoryCount 某类食物的库存总数。
func (s Status) InventoryCount(kind string) int {
	total := 0
	for _, item := range s.Inventory {
		if item.Kind == kind {
			total += item.Count
		}
	}
	return total
}

// TotalInventory 全部食物库存总数。
func (s Status) TotalInventory() int {
	total := 0
	for _, item := range s.Inventory {
		total += item.Count
	}
	return total
}

// MealsOf 返回指定人格的最近进食记录（沿用快照的最新在前顺序）。
func (s Status) MealsOf(persona string) []MealRecord {
	var out []MealRecord
	for _, meal := range s.Meals {
		if meal.Persona == persona {
			out = append(out, meal)
		}
	}
	return out
}

// BuyOutcome 一次购买的结果。
type BuyOutcome struct {
	Food       Food
	Count      int
	TotalPrice int
	CoinsAfter int
}

// FeedOutcome 一次进食的结果。
type FeedOutcome struct {
	At            int64
	Source        string
	Food          Food
	ByPlayer      bool
	SatietyBefore int
	SatietyAfter  int
	MoodBefore    int
	MoodAfter     int
	MoodDelta     int
	Overstuffed   bool
	Remaining     int
}

// SelfBuyOutcome 月华自行购买并吃掉一份食物的结果。
type SelfBuyOutcome struct {
	Bought bool
	Buy    BuyOutcome
	Feed   FeedOutcome
}

// 业务错误。
var (
	ErrUnknownFood       = errors.New("未知食物")
	ErrInvalidQuantity   = errors.New("购买数量无效")
	ErrInsufficientCoins = errors.New("星月币不足")
	ErrStockFull         = errors.New("该食物库存已达上限")
	ErrNoStock           = errors.New("库存里没有这种食物")
)

// State 持久化的统一状态。
type State struct {
	Version   int            `json:"version"`
	UpdatedAt int64          `json:"updated_at,omitempty"`
	Coins     int            `json:"coins"`
	Satiety   map[string]int `json:"satiety"`
	Mood      map[string]int `json:"mood"`
	// MoodDrainMicro 饥饿心情流失的未满 1 点余量，单位：千分之一毫点（1 点 = 1,000,000）。
	MoodDrainMicro map[string]int64 `json:"mood_drain_micro,omitempty"`
	Inventory      []InventoryBatch `json:"inventory,omitempty"`
	Records        []PurchaseRecord `json:"records,omitempty"`
	Meals          []MealRecord     `json:"meals,omitempty"`
	LastDailyDay   string           `json:"last_daily_day,omitempty"`
	ShopX          int              `json:"shop_x,omitempty"`
	ShopY          int              `json:"shop_y,omitempty"`
	HasShopPos     bool             `json:"has_shop_pos,omitempty"`
}
