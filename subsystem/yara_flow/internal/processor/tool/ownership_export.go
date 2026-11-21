package tool

import "YaraFlow/internal/config"

// 工具归属类别（仅用于展示，不影响决策链）。
// 所有工具都直接归 Planner。
const OwnerPlanner = "planner"

// DescribeOwnership 现在只有一种归属：常驻 Planner。
func DescribeOwnership(config.ToolDefData) string {
	return OwnerPlanner
}
