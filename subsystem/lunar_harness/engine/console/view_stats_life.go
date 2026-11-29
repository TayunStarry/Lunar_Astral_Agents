package console

// view_stats_life.go 运行实况「活动」面板的生活动态来源。
//
// console 属于引擎层，不 import 任何链；生活侧状态经装配层注入只读取函数，
// 没注入时给明确空态，而不是让面板空着。

var lifeStatusProvider func() string

// SetLifeStatusProvider 注入生活状态只读入口（由装配层接到 chain/life）。
func SetLifeStatusProvider(provider func() string) {
	lifeStatusProvider = provider
}

// lifeStatusLine 生活侧最近活动的单行摘要。
func lifeStatusLine() string {
	if lifeStatusProvider == nil {
		return "生活状态未接入"
	}
	line := lifeStatusProvider()
	if line == "" {
		return "尚无生活记录"
	}
	return line
}
