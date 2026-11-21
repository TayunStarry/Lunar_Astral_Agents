package llm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"YaraFlow/internal/paths"
)

// CallRecord 单次 LLM 调用记录
type CallRecord struct {
	Time         time.Time `json:"time"`
	Model        string    `json:"model"`
	Provider     string    `json:"provider"`
	TaskType     string    `json:"task_type"`
	PromptTokens int       `json:"prompt_tokens"`
	CompTokens   int       `json:"completion_tokens"`
	CachedTokens int       `json:"cached_tokens,omitempty"` // 命中前缀缓存的输入 token（PromptTokens 的子集）
	// CacheTracked 标记本次调用是否具备缓存上报能力。
	// 不传 cachedTokens 的调用（例如 embedding）为 false，不参与命中率计算。
	CacheTracked    bool    `json:"cache_tracked,omitempty"`
	LatencyMs       int64   `json:"latency_ms"`
	TokensPerSecond float64 `json:"tokens_per_second"` // 词元生成速度
	Success         bool    `json:"success"`
}

// billCacheTokens 返回可用于计费的缓存命中 token。
// 未上报缓存字段的记录一律按 0 处理，保证计费、命中数、命中率基于同一批可信数据。
func (r CallRecord) billCacheTokens() int {
	if r.CacheTracked {
		return r.CachedTokens
	}
	return 0
}

// StatsCollector LLM 调用统计收集器
type StatsCollector struct {
	mu        sync.RWMutex
	records   []CallRecord
	maxSize   int
	statsPath string
	dirty     bool
	// initialized 标记当前进程已通过 Init 加载过历史记录。
	// 未初始化的进程（如 memory-tool 等独立命令）只做内存累加、不落盘，
	// 避免它用自己的一两条记录覆盖主进程完整的 stats.json。
	initialized bool
}

var GlobalStats = &StatsCollector{
	records:   make([]CallRecord, 0, 1000),
	maxSize:   10000,
	statsPath: paths.Join("log", "stats.json"),
}

// Init 初始化统计收集器，从磁盘加载历史数据
func (s *StatsCollector) Init() {
	s.load()
	s.initialized = true
	// 定期自动保存（每30秒）
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			s.saveIfDirty()
		}
	}()
}

// load 从磁盘加载历史记录
func (s *StatsCollector) load() {
	data, err := os.ReadFile(s.statsPath)
	if err != nil {
		return // 文件不存在或读取失败，从空开始
	}

	var records []CallRecord
	if err := json.Unmarshal(data, &records); err != nil {
		return
	}

	// 清理超过30天的旧记录
	cutoff := time.Now().Add(-30 * 24 * time.Hour)
	filtered := make([]CallRecord, 0, len(records))
	for _, r := range records {
		if r.Time.After(cutoff) {
			filtered = append(filtered, r)
		}
	}

	s.records = filtered
}

// save 保存记录到磁盘
func (s *StatsCollector) save() {
	// 确保目录存在
	dir := filepath.Dir(s.statsPath)
	os.MkdirAll(dir, 0755)

	data, err := json.Marshal(s.records)
	if err != nil {
		return
	}
	os.WriteFile(s.statsPath, data, 0644)
	s.dirty = false
}

// Save 导出方法：供外部在关闭时主动保存
func (s *StatsCollector) Save() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.save()
}

// saveIfDirty 仅在数据有变化时保存
func (s *StatsCollector) saveIfDirty() {
	s.mu.Lock()
	if s.dirty {
		s.save()
	}
	s.mu.Unlock()
}

// Record 记录一次 LLM 调用。
// cachedTokens 是可选参数：传入时表示本次 prompt 中命中前缀缓存的 token 数，
// 用于按缓存单价计费并统计缓存命中率；老调用方不传即按 0 处理。
func (s *StatsCollector) Record(model, provider, taskType string, promptTokens, compTokens int, latencyMs int64, tokensPerSecond float64, success bool, cachedTokens ...int) {
	cacheHit := 0
	cacheTracked := len(cachedTokens) > 0
	if cacheTracked {
		cacheHit = cachedTokens[0]
	}
	if cacheHit < 0 {
		cacheHit = 0
	}
	if cacheHit > promptTokens {
		cacheHit = promptTokens
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.records = append(s.records, CallRecord{
		Time:            time.Now(),
		Model:           model,
		Provider:        provider,
		TaskType:        taskType,
		PromptTokens:    promptTokens,
		CompTokens:      compTokens,
		CachedTokens:    cacheHit,
		CacheTracked:    cacheTracked,
		LatencyMs:       latencyMs,
		TokensPerSecond: tokensPerSecond,
		Success:         success,
	})

	// 限制最大记录数，超过则删除最旧的
	if len(s.records) > s.maxSize {
		s.records = s.records[len(s.records)-s.maxSize:]
	}

	s.dirty = true
	// 立即保存（异步，避免阻塞调用方）；未 Init 的独立进程不写盘，防止覆盖主进程统计
	if s.initialized {
		go s.saveIfDirty()
	}
}

// GetCallTrend 获取24小时调用趋势（每小时一个数据点）
func (s *StatsCollector) GetCallTrend() []map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()

	now := time.Now()
	hours := make([]map[string]any, 24)

	for i := 0; i < 24; i++ {
		hourStart := now.Add(-time.Duration(23-i) * time.Hour)
		hourEnd := hourStart.Add(time.Hour)
		count := 0

		for _, r := range s.records {
			if (r.Time.Equal(hourStart) || r.Time.After(hourStart)) && r.Time.Before(hourEnd) {
				count++
			}
		}

		hours[i] = map[string]any{
			"time":  hourStart.Format("15:04"),
			"calls": count,
		}
	}

	return hours
}

// IsInitialized 报告当前进程是否已通过 Init 接管统计落盘。
// 独立命令（如 memory-tool）可用它判断是否值得记录，避免污染主进程统计。
func (s *StatsCollector) IsInitialized() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.initialized
}

// GetTokenUsage 获取最近7天 Token 消耗统计（按天聚合）
func (s *StatsCollector) GetTokenUsage() []map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()

	now := time.Now()
	days := 7

	// 初始化每天的数据
	type dayUsage struct {
		prompt int
		comp   int
		cached int
	}
	dailyMap := make(map[string]*dayUsage)

	// 预填最近 N 天，确保没有记录的日期也出现在结果中（值为 0）
	for i := days - 1; i >= 0; i-- {
		dateKey := now.Add(-time.Duration(i) * 24 * time.Hour).Format("01-02")
		dailyMap[dateKey] = &dayUsage{}
	}

	cutoff := now.Add(-time.Duration(days) * 24 * time.Hour)
	for _, r := range s.records {
		if r.Time.Before(cutoff) {
			continue
		}
		dateKey := r.Time.Format("01-02")
		u, ok := dailyMap[dateKey]
		if !ok {
			u = &dayUsage{}
			dailyMap[dateKey] = u
		}
		u.prompt += r.PromptTokens
		u.comp += r.CompTokens
		// 只统计可信的缓存命中数据，与模型调用量表保持一致
		if r.CacheTracked {
			u.cached += r.CachedTokens
		}
	}

	// 按日期顺序输出
	result := make([]map[string]any, 0, days)
	for i := days - 1; i >= 0; i-- {
		dateKey := now.Add(-time.Duration(i) * 24 * time.Hour).Format("01-02")
		u := dailyMap[dateKey]
		result = append(result, map[string]any{
			"date":              dateKey,
			"prompt_tokens":     u.prompt,
			"completion_tokens": u.comp,
			"cached_tokens":     u.cached,
			"total_tokens":      u.prompt + u.comp,
		})
	}

	return result
}

// GetTotalCalls 获取24小时内总调用次数
func (s *StatsCollector) GetTotalCalls() int {
	s.mu.RLock()
	defer s.mu.RUnlock()

	now := time.Now()
	cutoff := now.Add(-24 * time.Hour)
	count := 0
	for _, r := range s.records {
		if r.Time.After(cutoff) {
			count++
		}
	}
	return count
}

// modelPrice 单个模型的百万 token 单价。
type modelPrice struct {
	priceIn  float64
	priceOut float64
	// priceCache 命中前缀缓存时的输入单价；nil 表示未配置，按 priceIn 计费。
	priceCache *float64
}

// hitPrice 返回缓存命中的输入单价：未配置缓存价格时回退普通输入价。
func (p modelPrice) hitPrice() float64 {
	if p.priceCache != nil {
		return *p.priceCache
	}
	return p.priceIn
}

// cost 按「未命中输入 / 命中缓存输入 / 输出」三段计价，并返回缓存省下的金额。
func (p modelPrice) cost(promptTokens, compTokens, cachedTokens int) (cost, saved float64) {
	if cachedTokens < 0 {
		cachedTokens = 0
	}
	if cachedTokens > promptTokens {
		cachedTokens = promptTokens
	}
	uncached := promptTokens - cachedTokens
	hitPrice := p.hitPrice()

	cost = float64(uncached)/1000000*p.priceIn +
		float64(cachedTokens)/1000000*hitPrice +
		float64(compTokens)/1000000*p.priceOut
	if p.priceIn > hitPrice {
		saved = float64(cachedTokens) / 1000000 * (p.priceIn - hitPrice)
	}
	return cost, saved
}

// modelPriceMap 从当前配置构建「模型名 → 单价」映射；未配置价格的模型按 0 计。
func modelPriceMap() map[string]modelPrice {
	prices := make(map[string]modelPrice)
	for name, entry := range GlobalLLMConfig.YaraFlow.Models {
		if m, ok := entry.(map[string]any); ok {
			pi, _ := toFloat64(m["price_in"])
			po, _ := toFloat64(m["price_out"])
			mp := modelPrice{priceIn: pi, priceOut: po}
			if raw, ok := m["price_cache"]; ok {
				if pc, ok := toFloat64(raw); ok {
					mp.priceCache = &pc
				}
			}
			prices[name] = mp
		}
	}
	return prices
}

// modelTypeMap 从当前配置构建「模型名 → 模型类型」映射。
// 向量/重排模型没有输出 token，前端据此把"输出"列显示成"—"。
func modelTypeMap() map[string]string {
	types := make(map[string]string)
	for name, entry := range GlobalLLMConfig.YaraFlow.Models {
		if m, ok := entry.(map[string]any); ok {
			if t, _ := m["model_type"].(string); t != "" {
				types[name] = t
			}
		}
	}
	return types
}

// GetCostTrend 获取24小时花费趋势（每小时一个数据点，单位：元）
func (s *StatsCollector) GetCostTrend() []map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()

	now := time.Now()
	hours := make([]map[string]any, 24)

	modelPrices := modelPriceMap()

	for i := 0; i < 24; i++ {
		hourStart := now.Add(-time.Duration(23-i) * time.Hour)
		hourEnd := hourStart.Add(time.Hour)
		var cost float64

		for _, r := range s.records {
			if (r.Time.Equal(hourStart) || r.Time.After(hourStart)) && r.Time.Before(hourEnd) {
				// 计算花费：按每百万 token 价格，缓存命中部分用缓存单价
				prices := modelPrices[r.Model]
				callCost, _ := prices.cost(r.PromptTokens, r.CompTokens, r.billCacheTokens())
				cost += callCost
			}
		}

		hours[i] = map[string]any{
			"time": hourStart.Format("15:04"),
			"cost": cost,
		}
	}

	return hours
}

// GetTotalCost 获取24小时内总花费（单位：元）
func (s *StatsCollector) GetTotalCost() float64 {
	s.mu.RLock()
	defer s.mu.RUnlock()

	now := time.Now()
	cutoff := now.Add(-24 * time.Hour)

	modelPrices := modelPriceMap()

	var total float64
	for _, r := range s.records {
		if r.Time.After(cutoff) {
			prices := modelPrices[r.Model]
			callCost, _ := prices.cost(r.PromptTokens, r.CompTokens, r.billCacheTokens())
			total += callCost
		}
	}
	return total
}

// GetRecentRecords 获取最近 N 条调用记录
func (s *StatsCollector) GetRecentRecords(n int) []CallRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if n > len(s.records) {
		n = len(s.records)
	}
	result := make([]CallRecord, n)
	copy(result, s.records[len(s.records)-n:])
	return result
}

// ModelUsage 单个模型（同一模型名按提供商分行）在统计窗口内的调用量汇总。
type ModelUsage struct {
	Model            string  `json:"model"`
	Provider         string  `json:"provider"`
	ModelType        string  `json:"model_type,omitempty"`
	Requests         int     `json:"requests"`
	Success          int     `json:"success"`
	Failure          int     `json:"failure"`
	FailureRate      float64 `json:"failure_rate"`
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	CachedTokens     int     `json:"cached_tokens"`
	CacheHitRate     float64 `json:"cache_hit_rate"`
	// CacheTrackedTokens 参与命中率计算的 prompt token 总量（只含能上报缓存字段的调用）。
	CacheTrackedTokens int            `json:"cache_tracked_tokens"`
	TotalTokens        int            `json:"total_tokens"`
	Cost               float64        `json:"cost"`
	CacheSavedCost     float64        `json:"cache_saved_cost"`
	AvgLatencyMs       float64        `json:"avg_latency_ms"`
	TokensPerSecond    float64        `json:"tokens_per_second"`
	LastCall           time.Time      `json:"last_call"`
	TaskTypes          map[string]int `json:"task_types,omitempty"`
}

// GetModelUsage 按模型聚合最近 hours 小时的调用量，按调用次数从多到少排序。
// 失败调用没有 token 消耗，但会计入调用次数、失败率与平均耗时的样本。
func (s *StatsCollector) GetModelUsage(hours int) []ModelUsage {
	if hours <= 0 {
		hours = 24
	}
	cutoff := time.Now().Add(-time.Duration(hours) * time.Hour)

	s.mu.RLock()
	records := make([]CallRecord, 0, len(s.records))
	for _, r := range s.records {
		if !r.Time.Before(cutoff) {
			records = append(records, r)
		}
	}
	s.mu.RUnlock()

	prices := modelPriceMap()
	modelTypes := modelTypeMap()

	type aggregator struct {
		usage        ModelUsage
		latencySum   int64
		speedSum     float64
		speedSamples int
		// cachePrompt 只累计能上报缓存字段的记录的 prompt token，
		// 避免旧版本无缓存数据的记录把命中率拉低。
		cachePrompt int
	}
	groups := make(map[string]*aggregator)
	for _, r := range records {
		key := r.Model + "\x00" + r.Provider
		agg := groups[key]
		if agg == nil {
			agg = &aggregator{usage: ModelUsage{
				Model:     r.Model,
				Provider:  r.Provider,
				ModelType: modelTypes[r.Model],
				TaskTypes: make(map[string]int),
			}}
			groups[key] = agg
		}

		u := &agg.usage
		u.Requests++
		if r.Success {
			u.Success++
		} else {
			u.Failure++
		}
		u.PromptTokens += r.PromptTokens
		u.CompletionTokens += r.CompTokens
		// 缓存命中数只统计「确实上报了缓存字段」的调用，和命中率分母保持同一批记录。
		// 否则会出现分子有命中、分母为 0（显示 0%）或合计命中率超过 100% 的矛盾数据。
		if r.CacheTracked {
			u.CachedTokens += r.CachedTokens
			agg.cachePrompt += r.PromptTokens
		}
		u.TotalTokens += r.PromptTokens + r.CompTokens
		if r.TaskType != "" {
			u.TaskTypes[r.TaskType]++
		}
		if r.Time.After(u.LastCall) {
			u.LastCall = r.Time
		}
		price := prices[r.Model]
		callCost, savedCost := price.cost(r.PromptTokens, r.CompTokens, r.billCacheTokens())
		u.Cost += callCost
		u.CacheSavedCost += savedCost

		agg.latencySum += r.LatencyMs
		if r.TokensPerSecond > 0 {
			agg.speedSum += r.TokensPerSecond
			agg.speedSamples++
		}
	}

	result := make([]ModelUsage, 0, len(groups))
	for _, agg := range groups {
		u := agg.usage
		if u.Requests > 0 {
			u.FailureRate = float64(u.Failure) / float64(u.Requests)
			u.AvgLatencyMs = float64(agg.latencySum) / float64(u.Requests)
		}
		if agg.cachePrompt > 0 {
			u.CacheTrackedTokens = agg.cachePrompt
			u.CacheHitRate = float64(u.CachedTokens) / float64(agg.cachePrompt)
		}
		// 没标 model_type 的模型：全部调用都是 embedding 且没有输出 token 时按向量模型展示。
		if u.ModelType == "" && u.CompletionTokens == 0 && u.Requests > 0 && u.TaskTypes["embedding"] == u.Requests {
			u.ModelType = "embedding"
		}
		if agg.speedSamples > 0 {
			u.TokensPerSecond = agg.speedSum / float64(agg.speedSamples)
		}
		result = append(result, u)
	}

	sort.Slice(result, func(i, j int) bool {
		if result[i].Requests != result[j].Requests {
			return result[i].Requests > result[j].Requests
		}
		return result[i].Model < result[j].Model
	})
	return result
}
