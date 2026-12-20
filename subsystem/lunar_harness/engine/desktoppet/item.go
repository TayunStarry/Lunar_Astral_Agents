package desktoppet

// item.go 可生成的食物 / 饮料物品目录与地面物品模型。
//
// 随机动作池里的「吃东西、喝饮料」已经全部移除；这些贴图改为生成在地面上的
// 物品：每件物品与一张状态图一一对应，桌宠吃掉（或被拖拽投喂）时展示同一张状态图。

// itemKind 物品种类。
type itemKind string

// itemAssetDir 地面食物 / 饮品的独立贴图目录（纯食物插画，不含人物）。
const itemAssetDir = "lunar.desktoppet/items"

const (
	itemCake       itemKind = "cake"
	itemBurger     itemKind = "burger"
	itemWatermelon itemKind = "watermelon"
	itemNoodles    itemKind = "noodles"
	itemDrink      itemKind = "drink"
	itemFruitTea   itemKind = "fruit_tea"
)

// itemSpec 物品定义：展示名称、地面贴图、进食状态图与分类。
//
// 地面贴图是独立的食物 / 饮品插画（留在原地的是食物本身）；进食状态图仍是
// 月华对应的小人状态帧，两者互不复用。
type itemSpec struct {
	Kind  itemKind
	Label string
	// Image 留在原地的食物 / 饮品贴图（frontend 资源路径）。
	Image string
	// Frame 月华进食时展示的状态图（atlas 帧名）。
	Frame   string
	IsDrink bool
}

// itemCatalog 全部可生成的物品。
var itemCatalog = []itemSpec{
	{Kind: itemCake, Label: "蛋糕", Image: itemAssetDir + "/cake.png", Frame: "idle_event/cake.webp"},
	{Kind: itemBurger, Label: "汉堡", Image: itemAssetDir + "/burger.png", Frame: "idle_event/burger.webp"},
	{Kind: itemWatermelon, Label: "西瓜", Image: itemAssetDir + "/watermelon.png", Frame: "idle_event/watermelon.webp"},
	{Kind: itemNoodles, Label: "面条", Image: itemAssetDir + "/noodles.png", Frame: "idle_event/noodles.webp"},
	{Kind: itemDrink, Label: "饮料", Image: itemAssetDir + "/drink.png", Frame: "idle_event/drink.webp", IsDrink: true},
	{Kind: itemFruitTea, Label: "果茶", Image: itemAssetDir + "/fruit_tea.png", Frame: "idle_event/fruit_tea.webp", IsDrink: true},
}

// itemSpecFor 查找物品定义。
func itemSpecFor(kind itemKind) (itemSpec, bool) {
	for _, spec := range itemCatalog {
		if spec.Kind == kind {
			return spec, true
		}
	}
	return itemSpec{}, false
}

// pickRandomItem 随机挑选一件食物或饮料。
func pickRandomItem(rng petRNG) itemSpec {
	if len(itemCatalog) == 0 {
		return itemSpec{}
	}
	return itemCatalog[rng.Intn(len(itemCatalog))]
}

// groundItem 地面上的一件食物 / 饮料。
type groundItem struct {
	// ID 递增标识，用于窗口层与事件对齐。
	ID int64
	// Kind 物品种类。
	Kind itemKind
	// Label 展示名。
	Label string
	// Image 留在原地的食物 / 饮品插画（非人物帧）。
	Image string
	// Frame 进食时月华展示的状态图。
	Frame string
	// X/Y 物品中心点屏幕坐标。
	X float64
	Y float64
	// SpawnedAtMS 生成时刻。
	SpawnedAtMS int64
	// FromPetMove 是否由某次移动开始时按概率生成。
	FromPetMove bool
}

// itemFromSpec 由物品定义构造地面物品。
func itemFromSpec(id int64, spec itemSpec, x, y float64, nowMS int64) groundItem {
	return groundItem{
		ID:          id,
		Kind:        spec.Kind,
		Label:       spec.Label,
		Image:       spec.Image,
		Frame:       spec.Frame,
		X:           x,
		Y:           y,
		SpawnedAtMS: nowMS,
		FromPetMove: true,
	}
}

// 食物类别动作（已从随机小动作池移除，仅用于校验与说明）。
var removedEatingActivities = map[string]bool{
	"idle_event/cake.webp":       true,
	"idle_event/burger.webp":     true,
	"idle_event/drink.webp":      true,
	"idle_event/watermelon.webp": true,
	"idle_event/fruit_tea.webp":  true,
	"idle_event/noodles.webp":    true,
}

// isRemovedEatingActivity 判断某贴图是否属于已移除的吃喝动作。
func isRemovedEatingActivity(frame string) bool {
	return removedEatingActivities[frame]
}
