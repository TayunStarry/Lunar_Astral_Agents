package extension

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/paths"
)

var (
	ErrModuleNotFound = errors.New("扩展模块未注册")
	ErrInvalidToken   = errors.New("令牌无效")
	ErrTokenExpired   = errors.New("令牌已过期")
	ErrModuleExists   = errors.New("扩展模块已注册")
)

// Manager 扩展模块管理器
// 负责模块的生命周期管理：注册、鉴权、状态追踪、工具注册
type Manager struct {
	mu      sync.RWMutex
	modules map[string]*ModuleInfo // moduleID -> info

	// 进程管理器（负责子进程的启动、监控、重启）
	pm *ProcessManager

	// 回调接口
	sendMessageFn   func(sessionID, groupID, msgType, content, filePath string) error // 发送消息到群聊（带会话，便于记录聊天历史）
	plannerNotifyFn func(sessionID, content string)
	tokenReportFn   func(moduleID, modelName string, promptTokens, completionTokens int)
	commandSyncFn   func(moduleID string, online bool, commands []CommandDef) // 命令动态注册/注销回调

	// 系统通知广播（用于前端 SSE 推送）
	notificationChans []chan SystemNotification
	notifyMu          sync.RWMutex
}

// SystemNotification 系统通知（纯内存，不落盘）
type SystemNotification struct {
	Type      string `json:"type"`      // "tool_result", "info", "warning"
	Content   string `json:"content"`   // 通知内容
	ModuleID  string `json:"module_id"` // 来源模块
	Timestamp string `json:"timestamp"` // 时间戳
}

// NewManager 创建扩展模块管理器
func NewManager() *Manager {
	return &Manager{
		modules: make(map[string]*ModuleInfo),
	}
}

// SetProcessManager 设置进程管理器并绑定回调
func (m *Manager) SetProcessManager(pm *ProcessManager) {
	m.mu.Lock()
	m.pm = pm
	m.mu.Unlock()

	// 状态变化回调：同步到模块列表
	pm.SetOnStatusChange(func(moduleID string, online bool, info *ProcessInfo) {
		m.mu.Lock()
		var mod *ModuleInfo
		var ok bool
		if mod, ok = m.modules[moduleID]; ok {
			if online {
				mod.Status = StatusOnline
				mod.Port = info.Port
				mod.LastSeenAt = timeNow()
			} else {
				mod.Status = StatusOffline
			}
		}
		m.mu.Unlock()

		// 扩展离线时注销其命令（防止命中已死模块的命令）
		syncFn := m.commandSyncFn
		if !online {
			if syncFn != nil {
				var cmds []CommandDef
				if ok && mod != nil {
					cmds = mod.Commands
				}
				syncFn(moduleID, false, cmds)
			}
		}
	})

	// 崩溃回调：广播系统通知 + 注入 Planner 上下文
	pm.SetOnCrashNotify(func(moduleID string, reason string) {
		// 广播前端通知
		m.BroadcastNotification(SystemNotification{
			Type:      "warning",
			Content:   reason,
			ModuleID:  moduleID,
			Timestamp: timeNow().Format(time.RFC3339),
		})
		// 注入 Planner 上下文（通知所有活跃会话，Planner 会自行判断相关性）
		m.NotifyPlanner("", reason)
	})
}

// SetSendMessageHandler 设置消息发送回调
func (m *Manager) SetSendMessageHandler(fn func(sessionID, groupID, msgType, content, filePath string) error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sendMessageFn = fn
}

// SetCommandSyncHandler 设置命令动态注册/注销回调
// 注册成功时调用 (online=true, commands)；离线/注销时调用 (online=false, commands=该模块此前注册的命令)
func (m *Manager) SetCommandSyncHandler(fn func(moduleID string, online bool, commands []CommandDef)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.commandSyncFn = fn
}

// SetPlannerNotifyHandler 设置 Planner 通知回调
func (m *Manager) SetPlannerNotifyHandler(fn func(sessionID, content string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.plannerNotifyFn = fn
}

// SetTokenReportHandler 设置 Token 上报回调
func (m *Manager) SetTokenReportHandler(fn func(moduleID, modelName string, promptTokens, completionTokens int)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tokenReportFn = fn
}

// SendMessage 发送消息到群聊（供扩展模块调用）
func (m *Manager) SendMessage(sessionID, groupID, msgType, content, filePath string) error {
	m.mu.RLock()
	fn := m.sendMessageFn
	m.mu.RUnlock()
	if fn == nil {
		return errors.New("消息发送回调未设置")
	}
	return fn(sessionID, groupID, msgType, content, filePath)
}

// NotifyPlanner 向 Planner 会话注入上下文通知（纯内存，不落盘）
func (m *Manager) NotifyPlanner(sessionID, content string) {
	m.mu.RLock()
	fn := m.plannerNotifyFn
	m.mu.RUnlock()
	if fn != nil {
		fn(sessionID, content)
	}
}

// SubscribeNotifications 订阅系统通知（返回 channel，用于 SSE 推送）
func (m *Manager) SubscribeNotifications() <-chan SystemNotification {
	ch := make(chan SystemNotification, 16)
	m.notifyMu.Lock()
	m.notificationChans = append(m.notificationChans, ch)
	m.notifyMu.Unlock()
	return ch
}

// UnsubscribeNotifications 取消订阅
func (m *Manager) UnsubscribeNotifications(ch <-chan SystemNotification) {
	m.notifyMu.Lock()
	defer m.notifyMu.Unlock()
	for i, c := range m.notificationChans {
		if c == ch {
			m.notificationChans = append(m.notificationChans[:i], m.notificationChans[i+1:]...)
			close(c)
			return
		}
	}
}

// BroadcastNotification 广播系统通知给所有前端订阅者
func (m *Manager) BroadcastNotification(notif SystemNotification) {
	m.notifyMu.RLock()
	defer m.notifyMu.RUnlock()
	for _, ch := range m.notificationChans {
		select {
		case ch <- notif:
		default:
			// 订阅者消费太慢，跳过
		}
	}
}

// ReportToken 上报 Token 消耗
func (m *Manager) ReportToken(moduleID, modelName string, promptTokens, completionTokens int) {
	m.mu.RLock()
	fn := m.tokenReportFn
	m.mu.RUnlock()
	if fn != nil {
		fn(moduleID, modelName, promptTokens, completionTokens)
	}
}

// RegisterModule 注册扩展模块
// 首次注册时 secretKey 为空，Manager 生成新密钥并返回
// 后续注册时携带已有密钥进行验证
func (m *Manager) RegisterModule(req RegistrationRequest) (*RegistrationResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	logger.Sugar.Infow("[Extension] 收到注册请求",
		"module_id", req.ModuleID, "name", req.Name, "port", req.Port,
		"button_icon", req.ButtonIcon, "button_label", req.ButtonLabel)

	// 检查是否已有记录
	existing, exists := m.modules[req.ModuleID]

	// 本次是否新生成密钥（新生成时需要随响应返回给扩展持久化）
	generatedSecret := ""

	if exists {
		// 已有记录，验证密钥
		if req.SecretKey == "" || req.SecretKey != existing.SecretKey {
			logger.Sugar.Warnw("[Extension] 注册被拒：密钥验证失败",
				"module_id", req.ModuleID)
			return &RegistrationResponse{
				Success: false,
				Message: "密钥验证失败，模块未授权",
			}, nil
		}
	} else {
		// 内存中无记录：
		// 1) 携带密钥 → 恢复注册，必须与主程序持久化密钥一致（重启后仍能互认）；
		// 2) 密钥为空 → 首次注册，生成新密钥（随响应返回给扩展持久化）。
		secretKey := req.SecretKey
		if secretKey != "" {
			stored, err := readPersistedSecretKey(req.ModuleID)
			if err != nil || stored == "" || stored != secretKey {
				logger.Sugar.Warnw("[Extension] 注册被拒：主程序不认可该模块密钥",
					"module_id", req.ModuleID)
				return &RegistrationResponse{
					Success: false,
					Message: "密钥验证失败，模块未授权",
				}, nil
			}
		} else {
			secretKey = generateSecretKey()
			generatedSecret = secretKey
		}

		existing = &ModuleInfo{
			ID:          req.ModuleID,
			Name:        req.Name,
			Description: req.Description,
			Version:     req.Version,
			Port:        req.Port,
			SecretKey:   secretKey,
		}
		m.modules[req.ModuleID] = existing

		// 持久化密钥
		saveSecretKey(req.ModuleID, secretKey)
	}

	// 生成 JWT 令牌
	token, err := generateJWT(req.ModuleID, existing.SecretKey, 24*3600*1e9) // 24h
	if err != nil {
		return &RegistrationResponse{
			Success: false,
			Message: "令牌生成失败: " + err.Error(),
		}, nil
	}

	existing.Token = token
	existing.Status = StatusOnline
	existing.Port = req.Port
	existing.Name = req.Name
	existing.Description = req.Description
	existing.Version = req.Version
	existing.ButtonIcon = req.ButtonIcon
	existing.ButtonLabel = req.ButtonLabel
	existing.PanelTitle = req.PanelTitle
	// 工具与使用策略随注册/重注册刷新
	existing.Tools = req.Tools
	existing.Commands = req.Commands
	existing.AllowedGroups = req.AllowedGroups
	existing.AllowedUsers = req.AllowedUsers
	existing.StopKeywords = req.StopKeywords
	existing.LastSeenAt = timeNow()

	logger.Sugar.Infow("[Extension] 注册成功",
		"module_id", req.ModuleID, "name", req.Name, "port", req.Port,
		"icon", req.ButtonIcon, "label", req.ButtonLabel,
		"tools", len(req.Tools), "commands", len(req.Commands),
		"groups", len(req.AllowedGroups), "users", len(req.AllowedUsers))

	// 命令动态注册：通知上层（ChatBot）把本模块声明的命令挂到命令处理器；
	// 回调不访问 extension 内部锁，且只处理命令注册，与注册流程解耦。
	if fn := m.commandSyncFn; fn != nil {
		fn(req.ModuleID, true, req.Commands)
	}

	resp := &RegistrationResponse{
		Success:   true,
		Token:     token,
		ExpiresIn: 86400, // 24h
		SecretKey: generatedSecret,
		Message:   "注册成功",
	}
	return resp, nil
}

// readPersistedSecretKey 读取主程序持久化的模块密钥
func readPersistedSecretKey(moduleID string) (string, error) {
	data, err := os.ReadFile(filepath.Join(secretKeyDir, moduleID+".key"))
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// VerifyToken 验证扩展模块携带的 JWT 令牌
func (m *Manager) VerifyToken(token string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	// 遍历所有模块，找到匹配的
	for _, mod := range m.modules {
		moduleID, err := verifyJWT(token, mod.SecretKey)
		if err == nil {
			return moduleID, nil
		}
	}
	return "", ErrInvalidToken
}

// GetModule 获取已注册模块信息
func (m *Manager) GetModule(moduleID string) (*ModuleInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	mod, ok := m.modules[moduleID]
	if !ok {
		return nil, ErrModuleNotFound
	}
	return mod, nil
}

// FindModuleByToolName 根据工具名查找注册了该工具的模块（供决策链执行扩展工具）
func (m *Manager) FindModuleByToolName(toolName string) *ModuleInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, mod := range m.modules {
		if mod.Status != StatusOnline {
			continue
		}
		for _, t := range mod.Tools {
			if t.Name == toolName {
				clone := *mod
				clone.SecretKey = ""
				clone.Token = ""
				return &clone
			}
		}
	}
	return nil
}

// ExtensionToolDefs 返回所有在线模块的可用工具（供决策链可见性过滤）
func (m *Manager) ExtensionToolDefs() []ExtensionToolInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var result []ExtensionToolInfo
	for _, mod := range m.modules {
		if mod.Status != StatusOnline {
			continue
		}
		for _, t := range mod.Tools {
			result = append(result, ExtensionToolInfo{
				ModuleID:      mod.ID,
				Tool:          t,
				AllowedGroups: mod.AllowedGroups,
				AllowedUsers:  mod.AllowedUsers,
			})
		}
	}
	return result
}

// ExtensionToolInfo 扩展工具与其使用策略（白名单随注册上报）
type ExtensionToolInfo struct {
	ModuleID      string
	Tool          ToolDef
	AllowedGroups []string
	AllowedUsers  []string
}

// DiscoveredModule 已安装模块的展示信息（含未启动的），供前端扩展模块开关使用
type DiscoveredModule struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     string `json:"version"`
	AutoStart   bool   `json:"auto_start"`
	Running     bool   `json:"running"`
	Port        int    `json:"port"`
}

// DiscoverModules 列出 extensions/ 目录下所有已安装模块及其运行状态
func (m *Manager) DiscoverModules() []DiscoveredModule {
	m.mu.RLock()
	pm := m.pm
	ports := make(map[string]int, len(m.modules))
	for id, mod := range m.modules {
		ports[id] = mod.Port
	}
	m.mu.RUnlock()

	if pm == nil {
		return nil
	}
	manifests, err := pm.DiscoverModules()
	if err != nil {
		logger.Sugar.Warnw("[Extension] 扫描扩展目录失败", "error", err)
		return nil
	}

	result := make([]DiscoveredModule, 0, len(manifests))
	for _, manifest := range manifests {
		item := DiscoveredModule{
			ID:          manifest.ID,
			Name:        manifest.Name,
			Description: manifest.Description,
			Version:     manifest.Version,
			AutoStart:   manifest.ShouldAutoStart(),
			Running:     pm.IsOnline(manifest.ID),
		}
		if info := pm.GetProcessInfo(manifest.ID); info != nil {
			item.Port = info.Port
		} else {
			item.Port = ports[manifest.ID]
		}
		result = append(result, item)
	}
	return result
}

// StartModule 手动启动指定扩展模块
func (m *Manager) StartModule(moduleID string) error {
	m.mu.RLock()
	pm := m.pm
	m.mu.RUnlock()
	if pm == nil {
		return errors.New("扩展模块进程管理器未初始化")
	}
	return pm.StartByID(moduleID)
}

// StopModule 手动停止指定扩展模块
func (m *Manager) StopModule(moduleID string) error {
	m.mu.RLock()
	pm := m.pm
	m.mu.RUnlock()
	if pm == nil {
		return errors.New("扩展模块进程管理器未初始化")
	}
	return pm.StopExtension(moduleID)
}

// ListModules 列出所有已注册模块
func (m *Manager) ListModules() []*ModuleInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()

	result := make([]*ModuleInfo, 0, len(m.modules))
	for _, mod := range m.modules {
		// 从进程管理器同步在线状态
		if m.pm != nil {
			if m.pm.IsOnline(mod.ID) {
				mod.Status = StatusOnline
			} else if mod.Status == StatusOnline {
				mod.Status = StatusOffline
			}
		}
		// 返回副本，隐藏敏感信息
		clone := *mod
		clone.SecretKey = ""
		clone.Token = ""
		result = append(result, &clone)
	}
	return result
}

// UpdateModuleStatus 更新模块状态
func (m *Manager) UpdateModuleStatus(moduleID string, status ModuleStatus) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if mod, ok := m.modules[moduleID]; ok {
		mod.Status = status
		mod.LastSeenAt = timeNow()
	}
}

// GetOnlineModules 获取所有在线模块
func (m *Manager) GetOnlineModules() []*ModuleInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var result []*ModuleInfo
	for _, mod := range m.modules {
		if mod.Status == StatusOnline {
			clone := *mod
			clone.SecretKey = ""
			clone.Token = ""
			result = append(result, &clone)
		}
	}
	return result
}

// GetModuleFrontend 获取模块前端面板信息
func (m *Manager) GetModuleFrontend(moduleID string) (*FrontendManifest, error) {
	mod, err := m.GetModule(moduleID)
	if err != nil {
		return nil, err
	}

	icon := mod.ButtonIcon
	if icon == "" {
		icon = "🔌"
	}
	label := mod.ButtonLabel
	if label == "" {
		label = mod.Name
	}
	title := mod.PanelTitle
	if title == "" {
		title = mod.Name
	}

	return &FrontendManifest{
		ModuleID:    mod.ID,
		ButtonIcon:  icon,
		ButtonLabel: label,
		PanelTitle:  title,
		PanelURL:    "/api/extensions/" + mod.ID + "/panel",
		HasConfig:   true,
	}, nil
}

// secretKeyDir 密钥存储目录
var secretKeyDir = paths.Join("data", "extensions")

// saveSecretKey 持久化模块密钥
func saveSecretKey(moduleID, key string) {
	dir := secretKeyDir
	os.MkdirAll(dir, 0755)
	filePath := filepath.Join(dir, moduleID+".key")
	os.WriteFile(filePath, []byte(key), 0600)
}

// LoadSecretKeys 加载所有已持久化的密钥
func LoadSecretKeys() map[string]string {
	keys := make(map[string]string)
	entries, err := os.ReadDir(secretKeyDir)
	if err != nil {
		return keys
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".key" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(secretKeyDir, entry.Name()))
		if err != nil {
			continue
		}
		moduleID := entry.Name()[:len(entry.Name())-4] // 去掉 .key
		keys[moduleID] = string(data)
	}
	return keys
}

// timeNow 用于测试时替换的时间函数
var timeNow = func() time.Time {
	return time.Now()
}
