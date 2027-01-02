package desktoppet

// shop_flight.go 投喂时食物飞向月华的轨迹与时间进度（纯函数，便于单元测试）。

import "math"

// foodFlightState 一次进行中的投喂飞行：从点击的「喂」按钮飞向桌宠当前位置。
type foodFlightState struct {
	// kind 食物类型
	kind string
	// startMS 起飞时间（毫秒时间戳）
	startMS int64
	// startX/startY 起飞屏幕坐标（小卖铺面板按钮中心）
	startX float64
	startY float64
	// pixels 已生成的预乘 BGRA 飞行图标
	pixels []byte
}

// shopFeedFlightProgress 返回 0..1 的飞行进度；到达或超时后为 1。
func shopFeedFlightProgress(startMS, nowMS int64) float64 {
	if startMS <= 0 {
		return 0
	}
	elapsed := nowMS - startMS
	if elapsed <= 0 {
		return 0
	}
	if elapsed >= shopFeedFlightMS {
		return 1
	}
	return float64(elapsed) / float64(shopFeedFlightMS)
}

// easeInOutQuad 缓入缓出，让食物起飞与落下更柔和。
func easeInOutQuad(t float64) float64 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	if t < 0.5 {
		return 2 * t * t
	}
	u := -2*t + 2
	return 1 - u*u/2
}

// shopFeedFlightPoint 计算抛物线上食物中心点：起点到目标点之间向上拱起，最高点比两端高约 120px。
func shopFeedFlightPoint(start, target petPoint, t float64) petPoint {
	if t <= 0 {
		return start
	}
	if t >= 1 {
		return target
	}
	p := easeInOutQuad(t)
	controlX := (start.x + target.x) / 2
	arc := 120.0 + math.Abs(target.x-start.x)*0.08
	if arc > 220 {
		arc = 220
	}
	controlY := math.Min(start.y, target.y) - arc
	inv := 1 - p
	x := inv*inv*start.x + 2*inv*p*controlX + p*p*target.x
	y := inv*inv*start.y + 2*inv*p*controlY + p*p*target.y
	return petPoint{x: x, y: y}
}
