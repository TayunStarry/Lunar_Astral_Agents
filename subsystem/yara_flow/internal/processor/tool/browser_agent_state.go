package tool

import (
	"sync"
	"time"
)

// BrowserAgentStep 浏览器代理单步执行记录（供 WebUI 左侧步骤日志展示）
type BrowserAgentStep struct {
	TS     int64  `json:"ts"`              // 步骤时间戳（毫秒）
	Type   string `json:"type"`            // thought|action|wait|navigate|click|type|select|scroll|key|new_tab|close_tab|list_tabs|screenshot|finish|error
	Detail string `json:"detail"`          // 步骤描述（自然语言，如「导航到 http://...」「截取了屏幕截图」）
	URL    string `json:"url,omitempty"`   // 动作涉及的 URL
	Ref    int    `json:"ref,omitempty"`   // 点击/输入的元素序号
	Tab    string `json:"tab,omitempty"`   // 标签页标题
	Thumb  string `json:"thumb,omitempty"` // 仅 screenshot 动作保留该帧小图（base64 data URL）
}

// BrowserAgentState 浏览器代理实时状态（供 WebUI 展示）
// 覆盖式存储：screenshot 只保留最新一帧，新帧直接替换旧帧，不累积历史
type BrowserAgentState struct {
	Enabled    bool               `json:"enabled"`     // 功能是否启用（配置开关）
	Status     string             `json:"status"`      // idle|running|done|error
	Task       string             `json:"task"`        // 当前任务描述
	CurrentURL string             `json:"current_url"` // 当前页面 URL
	TabTitle   string             `json:"tab_title"`   // 当前标签页标题
	TabCount   int                `json:"tab_count"`   // 标签页数量
	StartedAt  string             `json:"started_at"`  // 任务开始时间
	UpdatedAt  string             `json:"updated_at"`  // 最近更新时间
	Model      string             `json:"model"`       // 使用的决策模型（工具模型池）
	Steps      []BrowserAgentStep `json:"steps"`       // 执行步骤日志
}

// browserAgentManager 全局浏览器代理状态管理器
// 状态写入由 browser_operate 工具执行时触发；读取由 WebUI（REST/SSE）触发
type browserAgentManager struct {
	mu    sync.RWMutex
	state BrowserAgentState
}

var browserAgent = &browserAgentManager{}

// ResetBrowserAgentState 清空浏览器代理状态（保留启用开关）
func ResetBrowserAgentState() {
	browserAgent.mu.Lock()
	defer browserAgent.mu.Unlock()
	enabled := browserAgent.state.Enabled
	browserAgent.state = BrowserAgentState{Enabled: enabled, Status: "idle"}
}

// SetBrowserAgentEnabled 设置功能启用状态（配置加载/热更新时调用）
func SetBrowserAgentEnabled(enabled bool) {
	browserAgent.mu.Lock()
	defer browserAgent.mu.Unlock()
	browserAgent.state.Enabled = enabled
}

// StartBrowserAgentTask 开始一个新任务：重置状态、标记为运行中
func StartBrowserAgentTask(task, model string) {
	browserAgent.mu.Lock()
	defer browserAgent.mu.Unlock()
	enabled := browserAgent.state.Enabled
	now := time.Now()
	browserAgent.state = BrowserAgentState{
		Enabled:   enabled,
		Status:    "running",
		Task:      task,
		StartedAt: now.Format("2006-01-02 15:04:05"),
		UpdatedAt: now.Format("2006-01-02 15:04:05"),
		Model:     model,
		Steps:     make([]BrowserAgentStep, 0, 32),
	}
}

// AppendBrowserAgentStep 追加一条步骤日志
func AppendBrowserAgentStep(step BrowserAgentStep) {
	browserAgent.mu.Lock()
	defer browserAgent.mu.Unlock()
	step.TS = time.Now().UnixMilli()
	browserAgent.state.Steps = append(browserAgent.state.Steps, step)
	if len(browserAgent.state.Steps) > 300 {
		browserAgent.state.Steps = browserAgent.state.Steps[len(browserAgent.state.Steps)-300:]
	}
	browserAgent.state.UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
}

// UpdateBrowserAgentURL 更新当前页面地址与标签页标题
func UpdateBrowserAgentURL(url, title string, tabCount int) {
	browserAgent.mu.Lock()
	defer browserAgent.mu.Unlock()
	if url != "" {
		browserAgent.state.CurrentURL = url
	}
	if title != "" {
		browserAgent.state.TabTitle = title
	}
	if tabCount > 0 {
		browserAgent.state.TabCount = tabCount
	}
	browserAgent.state.UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
}

// FinishBrowserAgentTask 结束任务：status 为 done 或 error
func FinishBrowserAgentTask(status, note string) {
	browserAgent.mu.Lock()
	defer browserAgent.mu.Unlock()
	browserAgent.state.Status = status
	browserAgent.state.UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
	if note != "" {
		browserAgent.state.Steps = append(browserAgent.state.Steps, BrowserAgentStep{
			TS:     time.Now().UnixMilli(),
			Type:   "finish",
			Detail: note,
		})
		if len(browserAgent.state.Steps) > 300 {
			browserAgent.state.Steps = browserAgent.state.Steps[len(browserAgent.state.Steps)-300:]
		}
	}
}

// GetBrowserAgentState 返回完整状态快照（供 REST / SSE 使用）
func GetBrowserAgentState() BrowserAgentState {
	browserAgent.mu.RLock()
	defer browserAgent.mu.RUnlock()
	// 拷贝步骤切片，避免外部修改内部状态
	steps := make([]BrowserAgentStep, len(browserAgent.state.Steps))
	copy(steps, browserAgent.state.Steps)
	st := browserAgent.state
	st.Steps = steps
	return st
}
