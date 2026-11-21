// Package mcp 负责 MCP (Model Context Protocol) 服务器的连接管理、工具清单缓存与工具调用。
//
// 能力边界：
//   - 支持 stdio / SSE / StreamableHTTP 三种 transport，统一走 mark3labs/mcp-go 的实现；
//   - 工具清单采用"读缓存不阻塞、后台刷新失败不误删"的策略，调用侧永远只读缓存；
//   - 服务器配置持久化到独立 YAML 文件，由 WebUI 页面在运行时增删改查。
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"YaraFlow/internal/config"
	"YaraFlow/internal/logger"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

// transport 枚举值
const (
	TransportStdio = "stdio"
	TransportSSE   = "sse"
	TransportHTTP  = "http"
)

// 工具投放环境：同一套 MCP 工具可以只给群聊、只给办公，或两边都给。
const (
	EnvGroup  = "group"
	EnvOffice = "office"
	EnvLocal  = "local"
)

// Server 一条 MCP 服务器配置。持久化到 YAML。
type Server struct {
	ID        string            `json:"id" yaml:"id"`
	Name      string            `json:"name" yaml:"name"`
	Enabled   bool              `json:"enabled" yaml:"enabled"`
	Transport string            `json:"transport" yaml:"transport"` // stdio | sse | http
	Command   string            `json:"command" yaml:"command"`     // stdio
	Args      []string          `json:"args" yaml:"args"`
	Env       map[string]string `json:"env" yaml:"env"`
	URL       string            `json:"url" yaml:"url"` // sse/http
	Headers   map[string]string `json:"headers" yaml:"headers"`
	// AllowedGroups 群白名单（空 = 全部群可见）。沿用"空即不启用"约定。
	AllowedGroups []string `json:"allowed_groups" yaml:"allowed_groups"`
	// Environments 投放环境：group（群聊）/ office（办公）/ local（本地聊天）。空 = 仅群聊，兼容旧配置。
	Environments []string `json:"environments" yaml:"environments"`
	// LocalEnabled 单独控制是否投放本地聊天；nil = 沿用 Environments 判定。
	LocalEnabled *bool `json:"local_enabled,omitempty" yaml:"local_enabled,omitempty"`
	// ToolEnvironments 按工具覆盖投放环境：键是服务端原始工具名，空数组 = 两边都不投放；
	// 没写的工具沿用服务器级 Environments。
	ToolEnvironments map[string][]string `json:"tool_environments" yaml:"tool_environments"`
	// Visible 是否常驻可见；false 则工具为 deferred，靠 tool_search 发现后动态注入。
	Visible bool `json:"visible" yaml:"visible"`
}

// serverEnvironments 规范化服务器的投放环境；空列表按旧行为视为"仅群聊"。
func serverEnvironments(cfg Server) []string {
	envs := normalizeEnvironments(cfg.Environments)
	if len(envs) == 0 {
		return []string{EnvGroup}
	}
	return envs
}

// normalizeEnvironments 只保留合法环境值并去重；允许返回空列表（表示"哪里都不投放"）。
func normalizeEnvironments(list []string) []string {
	out := make([]string, 0, len(list))
	seen := map[string]bool{}
	for _, raw := range list {
		env := strings.ToLower(strings.TrimSpace(raw))
		if env != EnvGroup && env != EnvOffice && env != EnvLocal {
			continue
		}
		if seen[env] {
			continue
		}
		seen[env] = true
		out = append(out, env)
	}
	return out
}

// serverInEnv 判断服务器是否投放到指定环境。
func serverInEnv(cfg Server, env string) bool {
	if env == EnvLocal && cfg.LocalEnabled != nil {
		return *cfg.LocalEnabled
	}
	for _, e := range serverEnvironments(cfg) {
		if e == env {
			return true
		}
	}
	return false
}

// toolInEnv 判断某个工具是否投放到指定环境：有按工具覆盖就用覆盖，否则跟随服务器。
func toolInEnv(cfg Server, toolName, env string) bool {
	if env == EnvLocal && cfg.LocalEnabled != nil && !*cfg.LocalEnabled {
		return false
	}
	if override, ok := cfg.ToolEnvironments[toolName]; ok {
		for _, e := range normalizeEnvironments(override) {
			if e == env {
				return true
			}
		}
		return false
	}
	if env == EnvLocal && cfg.LocalEnabled != nil {
		return *cfg.LocalEnabled
	}
	for _, e := range serverEnvironments(cfg) {
		if e == env {
			return true
		}
	}
	return false
}

// serverState 单个服务器的运行时状态
type serverState struct {
	cfg     Server
	client  mcpclient.MCPClient
	tools   []mcpgo.Tool // 最近成功拉取的工具清单（读缓存不阻塞）
	status  string       // connected | connecting | error | disabled
	lastErr string
}

// Manager 多 MCP 服务器连接管理器
type Manager struct {
	configPath string

	mu      sync.RWMutex
	servers map[string]*serverState
}

// NewManager 创建 MCP 管理器，配置写入 configPath。
func NewManager(configPath string) *Manager {
	return &Manager{
		configPath: configPath,
		servers:    make(map[string]*serverState),
	}
}

// statusOfServer 读取单个服务器的状态（仅状态字段，客户端勿改）
func (s *serverState) snapshot() map[string]any {
	toolCount := 0
	visibleToolCount := 0
	if s.cfg.Visible {
		visibleToolCount = len(s.tools)
	}
	toolCount = len(s.tools)
	toolEnvs := s.cfg.ToolEnvironments
	if toolEnvs == nil {
		toolEnvs = map[string][]string{}
	}
	return map[string]any{
		"id":                 s.cfg.ID,
		"name":               s.cfg.Name,
		"enabled":            s.cfg.Enabled,
		"transport":          s.cfg.Transport,
		"command":            s.cfg.Command,
		"args":               s.cfg.Args,
		"env":                s.cfg.Env,
		"url":                s.cfg.URL,
		"headers":            s.cfg.Headers,
		"allowed_groups":     s.cfg.AllowedGroups,
		"environments":       serverEnvironments(s.cfg),
		"local_enabled":      serverInEnv(s.cfg, EnvLocal),
		"tool_environments":  toolEnvs,
		"visible":            s.cfg.Visible,
		"status":             s.status,
		"error":              s.lastErr,
		"tool_count":         toolCount,
		"visible_tool_count": visibleToolCount,
	}
}

// Load 读取配置文件并按配置建立各服务器的连接与工具缓存。
// 单次失败不会阻断整体：出错的服务器记录状态，其余正常接入。
func (m *Manager) Load(ctx context.Context) error {
	var list []Server
	data, err := os.ReadFile(m.configPath)
	if err == nil {
		if err := yaml.Unmarshal(data, &list); err != nil {
			logger.Sugar.Warnw("[MCP] 解析配置失败", "error", err)
		}
	} else if !os.IsNotExist(err) {
		logger.Sugar.Warnw("[MCP] 读取配置失败", "error", err)
	}

	m.mu.Lock()
	m.servers = make(map[string]*serverState, len(list))
	for _, sv := range list {
		st := &serverState{cfg: sv}
		if !sv.Enabled {
			st.status = "disabled"
		} else {
			st.status = "connecting"
		}
		m.servers[sv.ID] = st
	}
	m.mu.Unlock()

	for _, sv := range list {
		if !sv.Enabled {
			continue
		}
		m.refresh(ctx, sv.ID)
	}
	return nil
}

// Save 将当前配置写回磁盘（幂等，供 CRUD）。
func (m *Manager) Save() error {
	m.mu.RLock()
	var list []Server
	for _, st := range m.servers {
		list = append(list, st.cfg)
	}
	m.mu.RUnlock()
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })

	data, err := yaml.Marshal(list)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepathDir(m.configPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(m.configPath, data, 0o644)
}

// filepathDir 计算配置文件的父目录
func filepathDir(path string) string {
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[:i]
	}
	if i := strings.LastIndexByte(path, '\\'); i >= 0 {
		return path[:i]
	}
	return "."
}

// ---- CRUD ----

// List 返回所有服务器的状态快照。
func (m *Manager) List() []map[string]any {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []map[string]any
	for _, st := range m.servers {
		out = append(out, st.snapshot())
	}
	// 不稳定顺序：按 ID 稳定排序
	sort.Slice(out, func(i, j int) bool {
		return out[i]["id"].(string) < out[j]["id"].(string)
	})
	return out
}

// Get 返回单个服务器状态。
func (m *Manager) Get(id string) (map[string]any, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	st, ok := m.servers[id]
	if !ok {
		return nil, false
	}
	return st.snapshot(), true
}

// Add 新增服务器，若 ID 冲突返回错误。
func (m *Manager) Add(ctx context.Context, sv Server) error {
	if strings.TrimSpace(sv.ID) == "" {
		return fmt.Errorf("服务器 ID 不能为空")
	}
	m.mu.Lock()
	if _, ok := m.servers[sv.ID]; ok {
		m.mu.Unlock()
		return fmt.Errorf("服务器 %s 已存在", sv.ID)
	}
	st := &serverState{cfg: sv}
	if !sv.Enabled {
		st.status = "disabled"
	} else {
		st.status = "connecting"
	}
	m.servers[sv.ID] = st
	m.mu.Unlock()

	if sv.Enabled {
		m.refresh(ctx, sv.ID)
	}
	return m.Save()
}

// Update 更新服务器配置；改动后尝试重连，仅成功才替换工具缓存。
func (m *Manager) Update(ctx context.Context, sv Server) error {
	m.mu.Lock()
	st, ok := m.servers[sv.ID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("服务器 %s 不存在", sv.ID)
	}
	wasEnabled := st.cfg.Enabled
	// 复制对象，避免写坏缓存
	old := *st
	m.mu.Unlock()

	// 旧连接需要关闭时才关闭
	if old.client != nil && (!sv.Enabled || old.cfg.Transport != sv.Transport || old.cfg.Command != sv.Command ||
		old.cfg.URL != sv.URL || !mapsEqual(old.cfg.Headers, sv.Headers) || !mapsEqual(old.cfg.Env, sv.Env) || !stringsEqual(old.cfg.Args, sv.Args)) {
		old.client.Close()
		old.client = nil
	}

	m.mu.Lock()
	newSt := &serverState{cfg: sv}
	if !sv.Enabled {
		newSt.status = "disabled"
	} else if wasEnabled && old.client != nil && old.cfg.Transport == sv.Transport &&
		old.cfg.Command == sv.Command && old.cfg.URL == sv.URL &&
		mapsEqual(old.cfg.Headers, sv.Headers) && mapsEqual(old.cfg.Env, sv.Env) && stringsEqual(old.cfg.Args, sv.Args) {
		// 未变化的连接直接复用（保留缓存与状态）
		newSt.client = old.client
		newSt.tools = old.tools
		newSt.status = old.status
		newSt.lastErr = old.lastErr
	} else {
		newSt.status = "connecting"
	}
	m.servers[sv.ID] = newSt
	m.mu.Unlock()

	if sv.Enabled && newSt.client == nil {
		m.refresh(ctx, sv.ID)
	}
	return m.Save()
}

// Delete 删除服务器并关闭连接。
func (m *Manager) Delete(id string) error {
	m.mu.Lock()
	st, ok := m.servers[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("服务器 %s 不存在", id)
	}
	delete(m.servers, id)
	m.mu.Unlock()
	if st.client != nil {
		st.client.Close()
	}
	return m.Save()
}

// Close 关闭全部连接。
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, st := range m.servers {
		if st.client != nil {
			st.client.Close()
		}
		st.client = nil
	}
}

// ---- 工具清单导出（供决策链收集）----

// ToolDefs 返回某群可见的群聊 MCP 工具定义。
//
//	groupID 为空表示来自私聊，跳过群白名单。
//	onlyVisible 为 true 时只返回常驻可见工具（跳过 deferred）。
func (m *Manager) ToolDefs(groupID string, onlyVisible bool) []config.ToolDefData {
	return m.toolDefs(EnvGroup, groupID, onlyVisible, true)
}

// OfficeToolDefs 返回投放到办公环境的全部 MCP 工具（办公不做 deferred/白名单）。
func (m *Manager) OfficeToolDefs() []config.ToolDefData {
	return m.toolDefs(EnvOffice, "", false, false)
}

// LocalToolDefs 返回投放到本地私聊环境的 MCP 工具。
// 服务器声明 environments: [local]，或 local_enabled=true 时进入私聊；工具级环境覆盖优先。
func (m *Manager) LocalToolDefs(onlyVisible bool) []config.ToolDefData {
	return m.toolDefs(EnvLocal, "", onlyVisible, false)
}

// LocalServerInfo 本地聊天 MCP 配置页使用的服务器摘要。
type LocalServerInfo struct {
	ID           string
	Name         string
	Enabled      bool
	LocalEnabled bool
	Status       string
	ToolCount    int
}

// LocalServers 返回全部 MCP 服务器及是否投放到本地聊天。
func (m *Manager) LocalServers() []LocalServerInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]LocalServerInfo, 0, len(m.servers))
	for _, st := range m.servers {
		name := strings.TrimSpace(st.cfg.Name)
		if name == "" {
			name = st.cfg.ID
		}
		out = append(out, LocalServerInfo{
			ID:           st.cfg.ID,
			Name:         name,
			Enabled:      st.cfg.Enabled,
			LocalEnabled: serverInEnv(st.cfg, EnvLocal),
			Status:       st.status,
			ToolCount:    len(st.tools),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// SetLocalEnvironment 只切换某服务器的本地聊天投放开关，不改动其群聊/办公环境。
func (m *Manager) SetLocalEnvironment(ctx context.Context, id string, enabled bool) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("服务器 ID 不能为空")
	}
	m.mu.RLock()
	st, ok := m.servers[id]
	if !ok {
		m.mu.RUnlock()
		return fmt.Errorf("服务器 %s 不存在", id)
	}
	cfg := st.cfg
	m.mu.RUnlock()
	value := enabled
	cfg.LocalEnabled = &value
	return m.Update(ctx, cfg)
}

// ToolDefsForEnv 供 WebUI 工具目录按环境分类展示。
func (m *Manager) ToolDefsForEnv(env, groupID string) []config.ToolDefData {
	switch env {
	case EnvOffice:
		return m.OfficeToolDefs()
	default:
		return m.toolDefs(EnvGroup, groupID, false, groupID != "")
	}
}

func (m *Manager) toolDefs(env, groupID string, onlyVisible, checkGroups bool) []config.ToolDefData {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []config.ToolDefData
	for _, st := range m.servers {
		if st.client == nil || len(st.tools) == 0 {
			continue
		}
		// 群白名单只对群环境生效；办公/本地不是群，不受群白名单约束。
		if env == EnvGroup && checkGroups && !serverAllowedFor(st.cfg, groupID) {
			continue
		}
		for _, t := range st.tools {
			// 服务器级环境是默认值，单个工具可以覆盖（空覆盖 = 两边都不投放）。
			if !toolInEnv(st.cfg, t.Name, env) {
				continue
			}
			td := toolToDefData(st.cfg, t)
			// deferred 只对群聊有意义：办公一次带全量工具，不做按需发现。
			if env == EnvGroup && onlyVisible && td.Visibility == "deferred" {
				continue
			}
			out = append(out, td)
		}
	}
	return out
}

// ServerTools 返回指定服务器的工具定义列表（供 WebUI 展示工具清单）。
func (m *Manager) ServerTools(id string) ([]config.ToolDefData, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	st, ok := m.servers[id]
	if !ok {
		return nil, false
	}
	defs := make([]config.ToolDefData, 0, len(st.tools))
	for _, t := range st.tools {
		defs = append(defs, toolToDefData(st.cfg, t))
	}
	return defs, true
}

// serverAllowedFor 服务器是否对指定群放行（空白名单 = 全部群）。
func serverAllowedFor(cfg Server, groupID string) bool {
	if len(cfg.AllowedGroups) == 0 {
		return true
	}
	if groupID == "" {
		return false
	}
	for _, g := range cfg.AllowedGroups {
		if g == groupID {
			return true
		}
	}
	return false
}

// FindServerByToolName 在群环境里按工具名找服务器（聊天侧只会拿到群环境的工具）。
// toolName 传入的是带命名空间前缀的名字（cfg.Name_原始名），匹配时需剥前缀。
func (m *Manager) FindServerByToolName(toolName string) (string, bool) {
	return m.findServerByToolNameInEnv(toolName, EnvGroup)
}

// FindServerByToolNameInEnv 在指定环境下按工具名找服务器（env 为空 = 不限）。
func (m *Manager) FindServerByToolNameInEnv(toolName, env string) (string, bool) {
	return m.findServerByToolNameInEnv(toolName, env)
}

func (m *Manager) findServerByToolNameInEnv(toolName, env string) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, st := range m.servers {
		if st.client == nil {
			continue
		}
		for _, t := range st.tools {
			if env != "" && !toolInEnv(st.cfg, t.Name, env) {
				continue
			}
			// 支持带前缀名（LLM/WebUI 见到的）与原始名两种形态
			prefix := toolPrefix(st.cfg)
			if t.Name == toolName || (prefix != "" && toolName == prefix+"_"+t.Name) {
				return st.cfg.ID, true
			}
		}
	}
	return "", false
}

// Call 调用指定服务器的群聊工具，返回格式化后的文本结果。会做二次群白名单校验。
// toolName 传入的可能是带命名空间前缀的名字（cfg.Name + "_" + 原始名），
// 这里剥掉前缀后才是 MCP 服务端真正识别的工具名。
func (m *Manager) Call(ctx context.Context, serverID, toolName string, args map[string]any, groupID string) (string, error) {
	return m.call(ctx, serverID, toolName, args, groupID, true)
}

// CallOfficeTool 按工具名调用办公环境下的 MCP 工具（办公不受群白名单约束）。
func (m *Manager) CallOfficeTool(ctx context.Context, toolName string, args map[string]any) (string, error) {
	serverID, ok := m.FindServerByToolNameInEnv(toolName, EnvOffice)
	if !ok {
		return "", fmt.Errorf("没有这个办公 MCP 工具：%s", toolName)
	}
	return m.call(ctx, serverID, toolName, args, "", false)
}

func (m *Manager) call(ctx context.Context, serverID, toolName string, args map[string]any, groupID string, checkGroups bool) (string, error) {
	m.mu.RLock()
	st, ok := m.servers[serverID]
	if !ok || st.client == nil {
		m.mu.RUnlock()
		return "", fmt.Errorf("MCP 服务器 %s 未连接", serverID)
	}
	cfg := st.cfg
	m.mu.RUnlock()

	if checkGroups && !serverAllowedFor(cfg, groupID) {
		return "", fmt.Errorf("当前群不在「%s」的授权白名单内", cfg.Name)
	}

	// 剥命名空间前缀：外部（LLM/WebUI）拿到的是 prefix_原始名，服务端只认识原始名。
	realName := toolName
	if prefix := toolPrefix(cfg); prefix != "" && strings.HasPrefix(toolName, prefix+"_") {
		realName = strings.TrimPrefix(toolName, prefix+"_")
	}

	req := mcpgo.CallToolRequest{
		Params: mcpgo.CallToolParams{Name: realName, Arguments: args},
	}
	callCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()

	result, err := st.client.CallTool(callCtx, req)
	if err != nil {
		return "", fmt.Errorf("调用 MCP 工具 %s 失败: %w", realName, err)
	}
	if result.IsError {
		return "", fmt.Errorf("MCP 工具 %s 执行错误: %s", realName, contentText(result))
	}
	return contentText(result), nil
}

// contentText 把 MCP 工具返回的各类 Content 拼成一段文本，供决策链/WebUI 展示。
// 各类内容统一返回，用换行分隔避免串行；图片仅保留 MIME 占位（二进制数据不经文本链路传递）。
func contentText(res *mcpgo.CallToolResult) string {
	var parts []string
	// StructuredContent（结构化字段）优先独立输出为 JSON，避免与 Content 串行
	if res.StructuredContent != nil {
		if b, err := json.Marshal(res.StructuredContent); err == nil {
			parts = append(parts, string(b))
		}
	}
	for _, c := range res.Content {
		switch v := c.(type) {
		case mcpgo.TextContent:
			parts = append(parts, v.Text)
		case mcpgo.ImageContent:
			// 保留图片元信息（MIME/尺寸），数据本身不进入文本结果
			meta := "[图片: " + v.MIMEType + "]"
			if v.Data != "" {
				meta = fmt.Sprintf("[图片: %s, base64 data 已省略]", v.MIMEType)
			}
			parts = append(parts, meta)
		default:
			// EmbeddedResource / ResourceLink / 其它未定义类型：JSON 兜底
			b, err := json.Marshal(c)
			if err == nil {
				parts = append(parts, string(b))
			}
		}
	}
	return strings.Join(parts, "\n")
}

// refresh 连接服务器并拉取工具清单，仅成功后替换缓存（失败保留旧缓存、只更新状态）。
func (m *Manager) refresh(ctx context.Context, serverID string) {
	// 标记 connecting
	m.mu.Lock()
	if st, ok := m.servers[serverID]; ok {
		st.status = "connecting"
		st.lastErr = ""
	}
	m.mu.Unlock()

	client, err := m.connect(serverID)
	if err != nil {
		m.setError(serverID, err)
		return
	}
	tools, err := m.listTools(ctx, client)
	if err != nil {
		m.setError(serverID, err)
		client.Close()
		return
	}

	m.mu.Lock()
	if st, ok := m.servers[serverID]; ok {
		// 关闭旧的（若有）
		if st.client != nil && st.client != client {
			st.client.Close()
		}
		st.client = client
		st.tools = tools
		st.status = "connected"
		st.lastErr = ""
	}
	m.mu.Unlock()
	logger.Sugar.Infow("[MCP] 服务器已连接并拉取工具清单",
		"server", serverID, "tools", len(tools))
}

func (m *Manager) setError(serverID string, err error) {
	m.mu.Lock()
	if st, ok := m.servers[serverID]; ok {
		st.status = "error"
		st.lastErr = err.Error()
	}
	m.mu.Unlock()
	logger.Sugar.Warnw("[MCP] 服务器连接/拉取失败", "server", serverID, "error", err)
}

// connect 按 transport 建立客户端连接。
func (m *Manager) connect(serverID string) (mcpclient.MCPClient, error) {
	m.mu.RLock()
	st, ok := m.servers[serverID]
	if !ok {
		m.mu.RUnlock()
		return nil, fmt.Errorf("服务器 %s 不存在", serverID)
	}
	cfg := st.cfg
	m.mu.RUnlock()

	var (
		client *mcpclient.Client
		err    error
	)
	switch cfg.Transport {
	case TransportStdio:
		if cfg.Command == "" {
			return nil, fmt.Errorf("stdio transport 需要 command")
		}
		var env []string
		for k, v := range cfg.Env {
			env = append(env, k+"="+v)
		}
		client, err = mcpclient.NewStdioMCPClient(cfg.Command, env, cfg.Args...)
	case TransportSSE:
		if cfg.URL == "" {
			return nil, fmt.Errorf("sse transport 需要 url")
		}
		client, err = mcpclient.NewSSEMCPClient(cfg.URL, mcpclient.WithHeaders(cfg.Headers))
	case TransportHTTP:
		if cfg.URL == "" {
			return nil, fmt.Errorf("http transport 需要 url")
		}
		var opts []transport.StreamableHTTPCOption
		if len(cfg.Headers) > 0 {
			opts = append(opts, transport.WithHTTPHeaders(cfg.Headers))
		}
		client, err = mcpclient.NewStreamableHttpClient(cfg.URL, opts...)
	default:
		return nil, fmt.Errorf("不支持的 transport: %s", cfg.Transport)
	}
	if err != nil {
		return nil, err
	}

	initReq := mcpgo.InitializeRequest{
		Params: mcpgo.InitializeParams{
			ProtocolVersion: mcpgo.LATEST_PROTOCOL_VERSION,
			Capabilities:    mcpgo.ClientCapabilities{},
			ClientInfo: mcpgo.Implementation{
				Name:    "yaraflow",
				Version: "1.0.0",
			},
		},
	}
	initCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := client.Initialize(initCtx, initReq); err != nil {
		client.Close()
		return nil, fmt.Errorf("MCP 握手失败: %w", err)
	}
	return client, nil
}

// listTools 拉取服务器全部工具（自动跟分页）。
func (m *Manager) listTools(ctx context.Context, client mcpclient.MCPClient) ([]mcpgo.Tool, error) {
	res, err := client.ListTools(ctx, mcpgo.ListToolsRequest{})
	if err != nil {
		return nil, err
	}
	return res.Tools, nil
}

// ---- 辅助比较工具 ----

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		if vb, ok := b[k]; !ok || vb != va {
			return false
		}
	}
	return true
}

func stringsEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
