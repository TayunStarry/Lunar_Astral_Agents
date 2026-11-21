package plugin

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/chat"
	"YaraFlow/internal/config"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/paths"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/plugin/ltp9"
)

// PluginStatus 插件运行时状态
type PluginStatus string

const (
	PluginStatusLoaded   PluginStatus = "loaded"   // 已加载并运行中
	PluginStatusUnloaded PluginStatus = "unloaded" // 已卸载
	PluginStatusError    PluginStatus = "error"    // 加载或运行出错
	PluginStatusDisabled PluginStatus = "disabled" // 被配置禁用
)

// PluginInstance 单个插件的运行时实例，持有外部运行时、清单与状态。
// LTP9 宿主模式下 Runtime 为 ltp9 facade 运行时（真实加载/执行交给 internal/plugin/ltp9 引擎）。
type PluginInstance struct {
	Runtime  *GojaRuntime
	Manifest *PluginManifest
	Dir      string
	Status   PluginStatus
	Error    string
	LoadTime time.Time
	// session 当前命令/工具执行上下文对应的聊天会话（供 engine.send 统一记录，见 SetSessionForPlugin）
	session *chat.ChatSession
}

// PluginManager 插件管理器：LTP9 宿主 facade。
// 插件发现/加载/执行统一委托给 internal/plugin/ltp9 引擎（metadata.json + LTP9 标签 + execute.js +
// permissions.key），本结构仅负责对外契约的聚合展示与白名单认证，并同步 ltp9.PluginStates() 到 plugins map。
type PluginManager struct {
	plugins            map[string]*PluginInstance
	mu                 sync.RWMutex
	pluginsDir         string
	disabledList       map[string]bool
	allPluginManifests map[string]*PluginManifest // 所有已发现插件（含禁用）
	dirNamesByID       map[string]string          // 插件 ID → 目录名映射
	pluginAuthCache    map[string]*PluginAuthConfig
	cachedCmdProc      CommandRegistrar
	cachedSendFn       func(platform.Message) error
	// notifyHandler 插件异步结果通报的接收函数（宿主侧路由到知悉通知/失败唤醒）
	notifyHandler func(n PluginNotification)
	ipcPlugins    map[string]*IPCPluginWrapper
	ltpStarted    bool
}

// DefaultPluginManager 默认插件管理器单例，由 InitPluginManager 设置
var DefaultPluginManager *PluginManager

// InitPluginManager 创建并初始化插件管理器，设置全局 DefaultPluginManager。
// pluginsDir 为插件根目录，为空时默认使用 ./plugins。
func InitPluginManager(pluginsDir string) *PluginManager {
	if pluginsDir == "" {
		pluginsDir = "./plugins"
	}

	absDir, err := filepath.Abs(pluginsDir)
	if err != nil {
		absDir = pluginsDir
	}

	pm := &PluginManager{
		plugins:            make(map[string]*PluginInstance),
		pluginsDir:         absDir,
		disabledList:       make(map[string]bool),
		allPluginManifests: make(map[string]*PluginManifest),
		dirNamesByID:       make(map[string]string),
		pluginAuthCache:    make(map[string]*PluginAuthConfig),
		ipcPlugins:         make(map[string]*IPCPluginWrapper),
	}

	if err := os.MkdirAll(absDir, 0755); err != nil {
		logger.Sugar.Warnw("Failed to create plugins directory", "error", err)
	}

	DefaultPluginManager = pm
	return pm
}

// SetImageCacheFn 设置图片缓存读取回调。LTP9 引擎无对应注入点，保留以兼容既有契约（no-op）。
func (pm *PluginManager) SetImageCacheFn(fn func(string) (string, error)) {}

// ensureLTP 确保 LTP9 引擎已初始化（幂等）：设置运行时数据根目录并调用 ltp9.Init() 扫描加载插件。
// 注意：不能在持有 pm.mu 期间调用 ltp9.Init()。Init 执行插件 execute.js 顶层时，
// 若插件 engine.command.register，会同步回调 commandSyncFn（SetTransport.func1）再次获取 pm.mu，
// 锁不可重入且 Init 要等该回调返回才释放——从而死锁。因此本函数只在读锁内查状态，
// 实际 Init 在锁外执行（ltp9.Init 内部有 Engine 判空防重入，并发调用安全）。
func (pm *PluginManager) ensureLTP() {
	pm.mu.RLock()
	started := pm.ltpStarted
	pm.mu.RUnlock()
	if started {
		return
	}
	ltp9.SetDisabledProvider(pm.isDisabled)
	ltp9.SetRootOverride(pm.pluginsDir)
	ltp9.SetLocalDir(paths.Shared())
	_ = ltp9.Init()
	pm.mu.Lock()
	pm.ltpStarted = true
	pm.mu.Unlock()
	logger.Sugar.Infow("[Plugin] LTP9 引擎已就绪", "root", pm.pluginsDir)
}

// rebuildFromLTP 同步 ltp9.PluginStates() 到本 facade 的 plugins map / 清单映射。
// 需在 ltp9 引擎初始化后调用（LoadAll / Load / Reload / WatchPlugins 等）。
func (pm *PluginManager) rebuildFromLTP() {
	states := ltp9.PluginStates()
	pm.mu.Lock()
	newPlugins := make(map[string]*PluginInstance, len(states))
	for _, st := range states {
		manifest := pm.synthesizedManifest(st.ID, st.Title)
		pm.allPluginManifests[st.ID] = manifest
		pm.dirNamesByID[st.ID] = st.ID
		if pm.disabledList[st.ID] {
			continue
		}
		status := PluginStatusUnloaded
		errStr := ""
		if st.Loaded {
			status = PluginStatusLoaded
		} else if st.Error != "" {
			status = PluginStatusError
			errStr = st.Error
		}
		lt := time.Time{}
		if status == PluginStatusLoaded {
			lt = time.Now()
		}
		newPlugins[st.ID] = &PluginInstance{
			Runtime:  NewLTP9Runtime(st.ID, manifest),
			Manifest: manifest,
			Dir:      filepath.Join(pm.pluginsDir, st.ID),
			Status:   status,
			Error:    errStr,
			LoadTime: lt,
		}
	}
	pm.plugins = newPlugins
	pm.mu.Unlock()
}

// synthesizedManifest 依据 ltp9 包元数据合成对外 PluginManifest。
// 插件存活时以 config.yaml 作为配置文件，供白名单认证节（auth.allowed_groups 等）加载。
func (pm *PluginManager) synthesizedManifest(id, title string) *PluginManifest {
	name := title
	if name == "" {
		name = id
	}
	return &PluginManifest{
		ManifestVersion: 1,
		ID:              id,
		Name:            name,
		Version:         "0.0.0",
		Main:            ltp9.DefaultMain,
		PluginType:      "ltp9",
		Description:     "LTP9 插件",
		Config:          &PluginConfigDef{Type: "yaml", ConfigFile: "config.yaml"},
	}
}

// syncDisabledFromConfig 从插件配置文件读取 enabled 字段，同步到 disabledList（兼容旧行为）。
func (pm *PluginManager) syncDisabledFromConfig(manifest *PluginManifest, pluginDir string) {
	if manifest.Config == nil || manifest.Config.ConfigFile == "" {
		return
	}
	configPath := filepath.Join(pluginDir, manifest.Config.ConfigFile)
	data, err := os.ReadFile(configPath)
	if err != nil {
		return
	}
	var configMap map[string]any
	format := manifest.Config.Type
	if format == "" {
		format = "yaml"
	}
	switch format {
	case "yaml", "yml":
		if err := parseYAML(data, &configMap); err != nil {
			return
		}
	case "toml":
		if err := parseTOML(data, &configMap); err != nil {
			return
		}
	case "json":
		if err := json.Unmarshal(data, &configMap); err != nil {
			return
		}
	default:
		return
	}
	if configMap == nil {
		return
	}
	enabled := true
	if pluginSection, ok := configMap["plugin"].(map[string]any); ok {
		if v, ok := pluginSection["enabled"].(bool); ok {
			enabled = v
		}
	} else if v, ok := configMap["enabled"].(bool); ok {
		enabled = v
	}
	if !enabled {
		pm.mu.Lock()
		pm.disabledList[manifest.ID] = true
		pm.mu.Unlock()
	}
}

// isDisabled 供 ltp9 引擎查询插件是否被禁用（引擎据此跳过加载）。须在无 pm.mu 持有时调用。
func (pm *PluginManager) isDisabled(pluginID string) bool {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	return pm.disabledList[pluginID]
}

// syncDisabledFromDisk 扫描插件根目录，读取各插件 config.yaml 的 plugin.enabled，
// 回填 disabledList（enabled=false → 禁用），并把全部 LTP9 包登记进清单/目录映射，
// 使禁用的插件也能在 WebUI 列表中展示并可再次启用。启动/全量加载时调用。
func (pm *PluginManager) syncDisabledFromDisk() {
	entries, err := os.ReadDir(pm.pluginsDir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		dirPath := filepath.Join(pm.pluginsDir, ent.Name())
		id, title, ok := readLTP9Meta(dirPath)
		if !ok {
			continue
		}
		if id == "" {
			id = ent.Name()
		}
		manifest := pm.synthesizedManifest(id, title)
		pm.mu.Lock()
		pm.allPluginManifests[id] = manifest
		pm.dirNamesByID[id] = ent.Name()
		pm.mu.Unlock()
		pm.syncDisabledFromConfig(manifest, dirPath)
	}
}

// readLTP9Meta 读取插件目录 metadata.json 的 id/title；非 LTP9 包返回 ok=false。
func readLTP9Meta(dir string) (id, title string, ok bool) {
	raw, err := os.ReadFile(filepath.Join(dir, "metadata.json"))
	if err != nil {
		return "", "", false
	}
	var m struct {
		ID    string   `json:"id"`
		Title string   `json:"title"`
		Tags  []string `json:"tags"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return "", "", false
	}
	for _, t := range m.Tags {
		if strings.EqualFold(t, ltp9.LTP9Tag) {
			return m.ID, m.Title, true
		}
	}
	return "", "", false
}

// Discover 扫描插件目录，返回所有 plugin.json 清单。兼容保留（LTP9 以 metadata.json 加载，此处仅兜底）。
func (pm *PluginManager) Discover() ([]*PluginManifest, error) {
	entries, err := os.ReadDir(pm.pluginsDir)
	if err != nil {
		return nil, fmt.Errorf("failed to read plugins directory: %w", err)
	}
	var manifests []*PluginManifest
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pluginDir := filepath.Join(pm.pluginsDir, entry.Name())
		// 兼容两种布局：旧版 plugin.json，以及 LTP9 现在用的 metadata.json。
		// 只认 plugin.json 的话，LTP9 插件会被全部漏掉（WebUI 插件列表变成空的）。
		if _, err := os.Stat(filepath.Join(pluginDir, "plugin.json")); os.IsNotExist(err) {
			if m := loadLTP9MetadataManifest(pluginDir); m != nil {
				manifests = append(manifests, m)
			}
			continue
		}
		manifest, err := LoadManifest(pluginDir)
		if err != nil {
			logger.Sugar.Warnw("[Plugin] failed to load manifest", "path", entry.Name(), "error", err)
			continue
		}
		manifests = append(manifests, manifest)
	}
	sort.Slice(manifests, func(i, j int) bool { return manifests[i].ID < manifests[j].ID })
	return manifests, nil
}

// loadLTP9MetadataManifest 从 LTP9 的 metadata.json 合成一份清单；不是 LTP9 包则返回 nil。
func loadLTP9MetadataManifest(pluginDir string) *PluginManifest {
	raw, err := os.ReadFile(filepath.Join(pluginDir, "metadata.json"))
	if err != nil {
		return nil
	}
	var meta struct {
		ID          string   `json:"id"`
		Title       string   `json:"title"`
		Version     string   `json:"version"`
		Description string   `json:"description"`
		Main        string   `json:"main"`
		Type        string   `json:"type"`
		Tags        []string `json:"tags"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil || meta.ID == "" {
		return nil
	}
	isLTP9 := false
	for _, t := range meta.Tags {
		if strings.EqualFold(t, "LTP9") {
			isLTP9 = true
			break
		}
	}
	if !isLTP9 {
		return nil
	}
	return &PluginManifest{
		ID:          meta.ID,
		Name:        meta.Title,
		Version:     meta.Version,
		Description: meta.Description,
		Main:        meta.Main,
		PluginType:  meta.Type,
	}
}

// Load 启用指定插件。LTP9 引擎自动加载，此处刷新对账并重建 facade 状态。
func (pm *PluginManager) Load(pluginID string) error {
	pm.ensureLTP()
	pm.mu.Lock()
	delete(pm.disabledList, pluginID)
	pm.mu.Unlock()
	ltp9.Rescan()
	// 为未发现的禁用项补齐清单映射，便于后续 GetPluginManifest/GetPluginDir
	pm.ensureManifestFor(pluginID)
	pm.rebuildFromLTP()
	pm.LoadPluginAuth(pluginID)
	return nil
}

// ensureManifestFor 若 LTP9 未加载该插件（未出现在 PluginStates），尝试按目录名合成清单并登记。
func (pm *PluginManager) ensureManifestFor(pluginID string) {
	pm.mu.RLock()
	_, ok := pm.allPluginManifests[pluginID]
	pm.mu.RUnlock()
	if ok {
		return
	}
	manifest := pm.synthesizedManifest(pluginID, pluginID)
	pm.mu.Lock()
	pm.allPluginManifests[pluginID] = manifest
	pm.dirNamesByID[pluginID] = pluginID
	pm.mu.Unlock()
}

// LoadAll 加载全部 LTP9 插件：初始化 ltp9 引擎并同步 facade 状态。
func (pm *PluginManager) LoadAll() error {
	pm.mu.Lock()
	pm.dirNamesByID = make(map[string]string)
	pm.mu.Unlock()
	// 先回填禁用状态并登记全部插件的清单/目录映射（含禁用插件），再让引擎按名单加载
	pm.syncDisabledFromDisk()
	pm.ensureLTP()
	ltp9.Rescan()
	pm.rebuildFromLTP()
	pm.LoadAllPluginAuth()
	return nil
}

// LoadFromDir 兼容保留：LTP9 统一走 Load/LoadAll，此处委托 Load。
func (pm *PluginManager) LoadFromDir(dirName string, pluginDir string, manifest *PluginManifest) error {
	return pm.Load(manifest.ID)
}

// GetPlugin 获取指定 ID 的插件实例（线程安全）
func (pm *PluginManager) GetPlugin(pluginID string) *PluginInstance {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	return pm.plugins[pluginID]
}

// SetSessionForPlugin 设置指定插件当前命令/工具执行上下文对应的聊天会话。
// 该会话供 engine.send 统一记录（[发出]日志 + 聊天历史持久化）使用。
func (pm *PluginManager) SetSessionForPlugin(pluginID string, session *chat.ChatSession) {
	pm.mu.Lock()
	if inst := pm.plugins[pluginID]; inst != nil {
		inst.session = session
	}
	pm.mu.Unlock()
}

// ClearSessionForPlugin 清除指定插件缓存的聊天会话。
func (pm *PluginManager) ClearSessionForPlugin(pluginID string) {
	pm.mu.Lock()
	if inst := pm.plugins[pluginID]; inst != nil {
		inst.session = nil
	}
	pm.mu.Unlock()
}

// pluginSession 返回指定插件缓存的聊天会话（可能为 nil）。
func (pm *PluginManager) pluginSession(pluginID string) *chat.ChatSession {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	if inst := pm.plugins[pluginID]; inst != nil {
		return inst.session
	}
	return nil
}

// Unload 卸载指定插件：从 facade 状态中移除（ltp9 引擎对账移除）。
func (pm *PluginManager) Unload(pluginID string) error {
	pm.mu.Lock()
	instance, ok := pm.plugins[pluginID]
	if wrapper, ipcOk := pm.ipcPlugins[pluginID]; ipcOk {
		wrapper.Close()
		delete(pm.ipcPlugins, pluginID)
	}
	if !ok {
		pm.mu.Unlock()
		return fmt.Errorf("plugin %s not found", pluginID)
	}
	instance.Status = PluginStatusUnloaded
	delete(pm.plugins, pluginID)
	pm.mu.Unlock()
	// 触发对账以让 ltp9 引擎感知（若磁盘上插件仍存在则会重新加载，符合"禁用"语义由 disable 列表兜底）
	logger.Sugar.Infow("[Plugin] unloaded", "id", pluginID)
	return nil
}

// UnloadAll 卸载所有已加载插件
func (pm *PluginManager) UnloadAll() {
	pm.mu.Lock()
	pm.plugins = make(map[string]*PluginInstance)
	pm.pluginAuthCache = make(map[string]*PluginAuthConfig)
	pm.mu.Unlock()
	logger.Info("[Plugin] all plugins unloaded")
}

// Reload 重载指定插件
func (pm *PluginManager) Reload(pluginID string) error {
	resolvedID := pm.resolvePluginID(pluginID)
	// 不存在的插件要明确报错，不能静默重扫一遍就当成功（调用方会误以为已经生效）。
	pm.mu.RLock()
	_, known := pm.allPluginManifests[resolvedID]
	_, inst := pm.plugins[resolvedID]
	pm.mu.RUnlock()
	if !known && !inst {
		if _, err := os.Stat(filepath.Join(pm.pluginsDir, resolvedID)); os.IsNotExist(err) {
			return fmt.Errorf("插件不存在: %s", pluginID)
		}
	}
	_ = pm.Unload(resolvedID)
	ltp9.Rescan()
	if err := pm.Load(resolvedID); err != nil {
		return fmt.Errorf("failed to reload plugin %s: %w", resolvedID, err)
	}
	pm.LoadPluginAuth(resolvedID)
	logger.Sugar.Infow("[Plugin] reloaded", "id", resolvedID)
	return nil
}

// RefreshConfig 热更新已加载插件的内存配置（外部改写 config.yaml 后调用，无需重载插件）。
func (pm *PluginManager) RefreshConfig(pluginID string) error {
	return ltp9.RefreshPluginConfig(pm.resolvePluginID(pluginID))
}

// resolvePluginID 将目录名或插件ID统一解析为实际插件ID
func (pm *PluginManager) resolvePluginID(input string) string {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	if _, ok := pm.allPluginManifests[input]; ok {
		return input
	}
	for id, dirName := range pm.dirNamesByID {
		if dirName == input {
			return id
		}
	}
	return input
}

// ReloadAll 重载全部插件
func (pm *PluginManager) ReloadAll() {
	pm.UnloadAll()
	_ = pm.LoadAll()
}

// SetTransport 设置命令处理器与消息发送函数。
// 发送函数接入 ltp9.SetSendInvoker 透传；命令处理器（CommandRegistrar）用于镜像登记 LTP9
// 插件 engine.command.register 的命令，使主程序消息管线（FindCommand→ExecuteCommand→ltp9.Command）能命中。
func (pm *PluginManager) SetTransport(cmdProcessor any, sendFn func(platform.Message) error) {
	pm.mu.Lock()
	if cp, ok := cmdProcessor.(CommandRegistrar); ok {
		pm.cachedCmdProc = cp
	}
	if sendFn != nil {
		pm.cachedSendFn = sendFn
	}
	pm.mu.Unlock()

	// LTP9 命令镜像登记：插件 engine.command.register 时同步到主程序命令处理器（先注销旧条目保证重载幂等）。
	ltp9.SetCommandSync(func(pluginID, name, pattern string) {
		pm.mu.Lock()
		cp := pm.cachedCmdProc
		pm.mu.Unlock()
		if cp == nil {
			return
		}
		key := pluginID + "." + name
		cp.UnregisterCommand(key)
		if err := cp.RegisterCommand(key, pattern, pluginID); err != nil {
			logger.Sugar.Warnw("[Plugin] LTP9 命令登记失败", "plugin", pluginID, "command", name, "error", err)
		}
	})

	if sendFn != nil {
		ltp9.SetSendInvoker(func(pluginID, kind, target string, payload any) error {
			msg := platform.Message{GroupID: target}
			if key, ok := targetKey(target); ok {
				msg.GroupID = key
			}
			switch kind {
			case "image":
				if b64, ok := payload.(string); ok && b64 != "" {
					msg.HasImage = true
					msg.Images = []platform.ImageInfo{{URL: b64, Type: platform.ImageTypeNormal}}
				} else {
					msg.Content = fmt.Sprint(payload)
				}
			case "card":
				// 卡片：只发图片帧，跳过统一识图闸口（图片内容由插件自己生成，无需 VLM 再识别一次）；
				// text 作为机器人自己的发言记入聊天历史，但不发到群里。
				card, _ := payload.(map[string]any)
				b64, _ := card["image"].(string)
				recordText, _ := card["text"].(string)
				if b64 == "" {
					return fmt.Errorf("card 缺少 image")
				}
				msg.HasImage = true
				msg.SkipVision = true
				msg.RecordText = recordText
				msg.Images = []platform.ImageInfo{{URL: b64, Type: platform.ImageTypeNormal}}
			case "hybrid":
				// 图文混合：提取文本与图片段
				if segs, ok := payload.([]any); ok {
					for _, seg := range segs {
						if m, ok := seg.(map[string]any); ok {
							switch m["type"] {
							case "text":
								msg.Content += fmt.Sprintf("%v", m["content"])
							case "image":
								// LTP9 插件约定图片段字段为 content（yara 时代沿用的 {type:"image", content:b64}）；
								// 同时兼容 content 缺省时用 image 字段的写法。
								var b64 string
								if b, ok := m["content"].(string); ok && b != "" {
									b64 = b
								} else if b, ok := m["image"].(string); ok && b != "" {
									b64 = b
								}
								if b64 != "" {
									msg.HasImage = true
									msg.Images = append(msg.Images, platform.ImageInfo{URL: b64, Type: platform.ImageTypeNormal})
								}
							}
						}
					}
					if msg.Content == "" && !msg.HasImage {
						return nil
					}
				} else {
					msg.Content = fmt.Sprint(payload)
				}
			default: // text
				msg.Content = fmt.Sprint(payload)
			}
			if err := sendFn(msg); err != nil {
				return err
			}
			// 统一发送记录：与 bot 普通回复一致（[发出]日志 + 聊天历史 + 数据库持久化），
			// 走命令/工具执行时为插件缓存好的当前会话。
			// 卡片模式发的是图片、群里没有文字，故按 RecordText 记录文字版内容（证明机器人发过什么）。
			record := msg.Content
			if msg.RecordText != "" {
				record = msg.RecordText
			}
			if record != "" {
				if session := pm.pluginSession(pluginID); session != nil {
					session.RecordBotReply(record, msg.GroupID, "lunar")
				}
			}
			return nil
		})
	}
}

// PluginNotification 插件后台任务异步结果的规范化通报（协议解析后交宿主消费）。
// 字段约定见 SetPluginNotificationHandler。
type PluginNotification struct {
	PluginID string // 上报的插件 ID（引擎侧带出，插件无法伪造）
	Tool     string // 上报的工具名，缺省回退为插件 ID
	GroupID  string // 目标群；为空时无法定位会话，宿主应忽略
	OK       bool   // 后台任务是否成功
	Text     string // 给用户看的结论文案
}

// SetPluginNotificationHandler 设置插件异步结果通报的接收函数（宿主侧决定怎么用）。
// 插件用 engine.signal 上报一个对象，协议：
//
//	{ tool: "工具名", groupId: "群ID", ok: true|false, text: "给用户看的文案" }
//
// 是否属于本协议由引擎侧写入的 notifyKind 标记判定（见 ltp9.NotifyKindKey），插件无法伪造；
// 非本协议或字段缺失的广播一律忽略——插件通报是"锦上添花"，不该影响主链路。
// 宿主按 ADR-003 分层处理（见 GroupProcessor.HandlePluginNotification）：
// ok=true 只写一条知悉通知；ok=false 额外注入合成事件唤醒一轮规划。
func (pm *PluginManager) SetPluginNotificationHandler(fn func(n PluginNotification)) {
	pm.mu.Lock()
	pm.notifyHandler = fn
	pm.mu.Unlock()

	// 引擎侧出口：engine.signal / engine.event.publish 都会走到这里；
	// SetOutbound 支持延迟注入（可在引擎 Init 之前调用），故与宿主启动顺序无关。
	ltp9.SetOutbound(func(pluginID, topic string, payload any) {
		m, ok := payload.(map[string]any)
		if !ok {
			return
		}
		if kind, _ := m[ltp9.NotifyKindKey].(string); kind != ltp9.NotifyKindAsyncResult {
			return
		}
		n := PluginNotification{PluginID: pluginID}
		// tool 缺省时回退为插件 ID：失败唤醒的文案里至少要有个可辨认的来源
		if tool, _ := m["tool"].(string); tool != "" {
			n.Tool = tool
		} else {
			n.Tool = pluginID
		}
		n.GroupID, _ = m["groupId"].(string)
		n.OK, _ = m["ok"].(bool)
		n.Text, _ = m["text"].(string)
		if n.GroupID == "" || n.Text == "" {
			logger.Sugar.Warnw("[Plugin] 异步结果通报字段缺失，已忽略", "plugin", pluginID, "payload", m)
			return
		}
		pm.mu.RLock()
		h := pm.notifyHandler
		pm.mu.RUnlock()
		if h == nil {
			return
		}
		// 在调用方（插件任务 goroutine）同步执行，不做额外排队：
		// 接收端只写内存通知 + 投一条群消息队列，都是非阻塞操作。
		h(n)
	})
}

// GetLLMProviders LTP9 模式无 yara LLM Provider 注册表，返回空（兼容保留）。
func (pm *PluginManager) GetLLMProviders() map[string]llmProviderEntry {
	return map[string]llmProviderEntry{}
}

// CallPluginAPI 跨插件 API 调用。LTP9 插件经 engine.call 内部互通，此处委托 ltp9.Call。
func (pm *PluginManager) CallPluginAPI(qualifiedName string, params map[string]any) (any, error) {
	parts := strings.SplitN(qualifiedName, ".", 2)
	if len(parts) != 2 {
		return nil, fmt.Errorf("invalid api qualified name: %s (expected pluginId.apiName)", qualifiedName)
	}
	pluginID, apiName := parts[0], parts[1]
	return ltp9.Call(pluginID, apiName, []any{params})
}

// LoadConfig 依据配置更新插件根目录。
func (pm *PluginManager) LoadConfig(cfg *config.Config) {
	if cfg.Goja.ScriptPath != "" {
		if absDir, err := filepath.Abs(cfg.Goja.ScriptPath); err == nil {
			pm.mu.Lock()
			pm.pluginsDir = absDir
			pm.mu.Unlock()
		}
	}
}

// Shutdown 关闭插件管理器：关闭 IPC 插件并关闭 LTP9 引擎。
func (pm *PluginManager) Shutdown() {
	pm.ShutdownIPC()
	pm.UnloadAll()
	ltp9.Close()
}

// LoadedCount 返回当前已加载插件数
func (pm *PluginManager) LoadedCount() int {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	count := 0
	for _, instance := range pm.plugins {
		if instance.Status == PluginStatusLoaded {
			count++
		}
	}
	return count
}

// PluginCount 返回当前管理器中的插件实例总数（含已卸载/出错的）
func (pm *PluginManager) PluginCount() int {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	return len(pm.plugins)
}

// IsLoaded 判断指定插件是否处于已加载状态
func (pm *PluginManager) IsLoaded(pluginID string) bool {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	instance, ok := pm.plugins[pluginID]
	return ok && instance.Status == PluginStatusLoaded
}

// GetPluginStatus 返回指定插件的当前状态（含禁用判断）
func (pm *PluginManager) GetPluginStatus(pluginID string) PluginStatus {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	if pm.disabledList[pluginID] {
		return PluginStatusDisabled
	}
	instance, ok := pm.plugins[pluginID]
	if !ok {
		return PluginStatusUnloaded
	}
	return instance.Status
}

// DisablePlugin 将指定插件加入禁用列表，并触发引擎对账卸载它、刷新 facade 状态
func (pm *PluginManager) DisablePlugin(pluginID string) {
	pm.mu.Lock()
	pm.disabledList[pluginID] = true
	pm.mu.Unlock()
	ltp9.Rescan()
	pm.rebuildFromLTP()
}

// EnablePlugin 将指定插件从禁用列表移除
func (pm *PluginManager) EnablePlugin(pluginID string) {
	pm.mu.Lock()
	delete(pm.disabledList, pluginID)
	pm.mu.Unlock()
}

// GetDisabledList 返回禁用插件 ID 集合的副本
func (pm *PluginManager) GetDisabledList() map[string]bool {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	result := make(map[string]bool, len(pm.disabledList))
	for k, v := range pm.disabledList {
		result[k] = v
	}
	return result
}

// GetPluginIDs 返回当前管理器中所有插件实例的 ID（已排序）
func (pm *PluginManager) GetPluginIDs() []string {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	ids := make([]string, 0, len(pm.plugins))
	for id := range pm.plugins {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// GetAllPluginIDs 返回所有已发现插件 ID（含禁用）
func (pm *PluginManager) GetAllPluginIDs() []string {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	ids := make([]string, 0, len(pm.allPluginManifests))
	for id := range pm.allPluginManifests {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// GetPluginManifest 获取插件清单（含禁用插件）
func (pm *PluginManager) GetPluginManifest(pluginID string) *PluginManifest {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	return pm.allPluginManifests[pluginID]
}

// GetPluginConfigSchema 返回插件自声明的配置 schema（engine.config.registerSchema，LTP9 插件）。
// 插件未声明时返回 nil，宿主 WebUI 回退按值推断。
func (pm *PluginManager) GetPluginConfigSchema(pluginID string) []ltp9.ConfigSectionDef {
	return ltp9.PluginConfigSchema(pluginID)
}

// GetPluginDir 返回插件目录的绝对路径（含禁用插件）
func (pm *PluginManager) GetPluginDir(pluginID string) string {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	if inst, ok := pm.plugins[pluginID]; ok {
		return inst.Dir
	}
	if dirName, ok := pm.dirNamesByID[pluginID]; ok {
		return filepath.Join(pm.pluginsDir, dirName)
	}
	return ""
}

// GetPluginsDir 返回插件目录的绝对路径
func (pm *PluginManager) GetPluginsDir() string {
	return pm.pluginsDir
}

// WatchPlugins 启动热加载监听。LTP9 引擎自带周期对账（热加载/卸载），此处仅为保持契约的 no-op。
func (pm *PluginManager) WatchPlugins() error {
	pm.ensureLTP()
	return nil
}

// ─── 工具定义汇总（数据源：ltp9.PluginToolDefs） ───

// ltp9ToolDefs 读取 ltp9 各插件工具定义，映射为 []config.ToolDefData。
func (pm *PluginManager) ltp9ToolDefs() []config.ToolDefData {
	defs := ltp9.PluginToolDefs()
	if len(defs) == 0 {
		return nil
	}
	var allTools []config.ToolDefData
	pluginIDs := make([]string, 0, len(defs))
	for id := range defs {
		pluginIDs = append(pluginIDs, id)
	}
	sort.Strings(pluginIDs)
	for _, id := range pluginIDs {
		for _, t := range defs[id] {
			var params []config.ToolParamData
			for _, raw := range t.Parameters {
				pm, _ := raw.(map[string]any)
				name, _ := pm["name"].(string)
				typ, _ := pm["type"].(string)
				desc, _ := pm["description"].(string)
				req, _ := pm["required"].(bool)
				params = append(params, config.ToolParamData{Name: name, Type: typ, Description: desc, Required: req})
			}
			allTools = append(allTools, config.ToolDefData{
				Name:        t.Name,
				Description: t.Description,
				Parameters:  params,
				Visibility:  ToolVisibilityVisible,
				ToolType:    ToolTypeAgent,
			})
		}
	}
	return allTools
}

// GetAllToolDefinitions 收集所有已加载 LTP9 插件的工具定义
func (pm *PluginManager) GetAllToolDefinitions() []config.ToolDefData {
	return pm.ltp9ToolDefs()
}

// GetAllToolDefinitionsForLocal 返回本地私聊可见的插件工具定义。
// 插件未配置 auth 或 allowed_private 非空即可用；只排除显式声明为群专用的插件
// （allowed_groups 非空且 allowed_private 为空）。
func (pm *PluginManager) GetAllToolDefinitionsForLocal() []config.ToolDefData {
	toolToPlugin := pm.buildToolToPluginMap()
	var out []config.ToolDefData
	for _, tool := range pm.ltp9ToolDefs() {
		if pluginID, ok := toolToPlugin[tool.Name]; ok {
			auth := pm.GetPluginAuth(pluginID)
			if auth != nil && len(auth.AllowedGroups) > 0 && len(auth.AllowedPrivate) == 0 {
				continue
			}
		}
		out = append(out, tool)
	}
	return out
}

// ─── 插件白名单认证 ───

// LoadPluginAuth 从插件配置文件中加载认证配置，缓存到 pluginAuthCache
func (pm *PluginManager) LoadPluginAuth(pluginID string) {
	manifest := pm.GetPluginManifest(pluginID)
	if manifest == nil || manifest.Config == nil || manifest.Config.ConfigFile == "" {
		return
	}
	pluginDir := pm.GetPluginDir(pluginID)
	if pluginDir == "" {
		return
	}
	configPath := filepath.Join(pluginDir, manifest.Config.ConfigFile)
	data, err := os.ReadFile(configPath)
	if err != nil {
		return
	}

	format := manifest.Config.Type
	if format == "" {
		format = "yaml"
	}

	var configMap map[string]any
	switch format {
	case "yaml", "yml":
		if err := parseYAML(data, &configMap); err != nil {
			return
		}
	case "toml":
		if err := parseTOML(data, &configMap); err != nil {
			return
		}
	case "json":
		if err := json.Unmarshal(data, &configMap); err != nil {
			return
		}
	default:
		return
	}
	if configMap == nil {
		return
	}

	authRaw, ok := configMap["auth"]
	if !ok {
		return
	}
	authMap, ok := authRaw.(map[string]any)
	if !ok {
		return
	}

	auth := &PluginAuthConfig{}
	if groupsRaw, ok := authMap["allowed_groups"]; ok {
		if groups, ok := groupsRaw.([]any); ok {
			for _, g := range groups {
				if s, ok := g.(string); ok {
					auth.AllowedGroups = append(auth.AllowedGroups, s)
				}
			}
		}
	}
	if privateRaw, ok := authMap["allowed_private"]; ok {
		if privates, ok := privateRaw.([]any); ok {
			for _, p := range privates {
				if s, ok := p.(string); ok {
					auth.AllowedPrivate = append(auth.AllowedPrivate, s)
				}
			}
		}
	}

	pm.mu.Lock()
	pm.pluginAuthCache[pluginID] = auth
	pm.mu.Unlock()
	logger.Sugar.Infow("[Plugin] auth config loaded", "id", pluginID, "allowed_groups", auth.AllowedGroups, "allowed_private", auth.AllowedPrivate)
}

// LoadAllPluginAuth 加载所有已发现插件的认证配置
func (pm *PluginManager) LoadAllPluginAuth() {
	pm.mu.RLock()
	ids := make([]string, 0, len(pm.allPluginManifests))
	for id := range pm.allPluginManifests {
		ids = append(ids, id)
	}
	pm.mu.RUnlock()
	for _, id := range ids {
		pm.LoadPluginAuth(id)
	}
}

// GetPluginAuth 获取插件的认证配置（线程安全）
func (pm *PluginManager) GetPluginAuth(pluginID string) *PluginAuthConfig {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	return pm.pluginAuthCache[pluginID]
}

// IsPluginAuthorizedForContext 检查插件在当前会话上下文中是否已授权
func (pm *PluginManager) IsPluginAuthorizedForContext(pluginID, platform, groupID string) bool {
	auth := pm.GetPluginAuth(pluginID)
	if auth == nil {
		return true
	}
	isGroup := groupID != ""
	// 本地聊天默认宽松：未配置 auth 或 allowed_private 非空即视为可用；
	// 只有“仅声明 allowed_groups、完全没声明 allowed_private”的插件才排除。
	if !isGroup && strings.EqualFold(platform, "local") {
		return !(len(auth.AllowedGroups) > 0 && len(auth.AllowedPrivate) == 0)
	}
	return auth.IsAuthorized(platform, groupID, isGroup)
}

// GetVisibleToolDefinitionsForContext 返回对 LLM 可见且当前会话已授权的工具定义
func (pm *PluginManager) GetVisibleToolDefinitionsForContext(platform, groupID string) []config.ToolDefData {
	toolToPlugin := pm.buildToolToPluginMap()
	var visible []config.ToolDefData
	for _, tool := range pm.ltp9ToolDefs() {
		v, tt := tool.Visibility, tool.ToolType
		if v == "" {
			v = ToolVisibilityVisible
		}
		if tt == "" {
			tt = ToolTypeAgent
		}
		if v != ToolVisibilityVisible || tt == ToolTypeAutonomous {
			continue
		}
		if pluginID, ok := toolToPlugin[tool.Name]; ok {
			if !pm.IsPluginAuthorizedForContext(pluginID, platform, groupID) {
				continue
			}
		}
		visible = append(visible, tool)
	}
	return visible
}

// GetAllToolDefinitionsForContext 返回当前会话上下文中所有工具定义（含 deferred/hidden），按认证过滤
func (pm *PluginManager) GetAllToolDefinitionsForContext(platform, groupID string) []config.ToolDefData {
	toolToPlugin := pm.buildToolToPluginMap()
	var filtered []config.ToolDefData
	for _, tool := range pm.ltp9ToolDefs() {
		if pluginID, ok := toolToPlugin[tool.Name]; ok {
			if !pm.IsPluginAuthorizedForContext(pluginID, platform, groupID) {
				continue
			}
		}
		filtered = append(filtered, tool)
	}
	return filtered
}

// buildToolToPluginMap 构建工具名 → 插件ID 的映射
func (pm *PluginManager) buildToolToPluginMap() map[string]string {
	mapping := make(map[string]string)
	for id, tools := range ltp9.PluginToolDefs() {
		for _, t := range tools {
			mapping[t.Name] = id
		}
	}
	return mapping
}

// PluginIDForTool 返回工具所属插件 ID；未找到时 ok=false。
func (pm *PluginManager) PluginIDForTool(toolName string) (string, bool) {
	toolName = strings.TrimSpace(toolName)
	if toolName == "" {
		return "", false
	}
	pluginID, ok := pm.buildToolToPluginMap()[toolName]
	return pluginID, ok
}

// GetVisibleToolDefinitions 返回对 LLM 可见的工具定义（visible 且非 autonomous 类型）
func (pm *PluginManager) GetVisibleToolDefinitions() []config.ToolDefData {
	var visible []config.ToolDefData
	for _, tool := range pm.ltp9ToolDefs() {
		v, tt := tool.Visibility, tool.ToolType
		if v == "" {
			v = ToolVisibilityVisible
		}
		if tt == "" {
			tt = ToolTypeAgent
		}
		if v == ToolVisibilityVisible && tt != ToolTypeAutonomous {
			visible = append(visible, tool)
		}
	}
	return visible
}

// GetAgentToolDefinitions 获取所有 Agent 可调用的工具（用于 LLM Function Calling）
func (pm *PluginManager) GetAgentToolDefinitions() []config.ToolDefData {
	return pm.GetVisibleToolDefinitions()
}

// GetAutonomousToolDefinitions 获取所有自主运行的工具（不可被 Agent 调用）
func (pm *PluginManager) GetAutonomousToolDefinitions() []config.ToolDefData {
	var autonomous []config.ToolDefData
	for _, tool := range pm.ltp9ToolDefs() {
		if tool.ToolType == ToolTypeAutonomous {
			autonomous = append(autonomous, tool)
		}
	}
	return autonomous
}

// GetToolDefinitionsByType 按工具类型获取工具定义
func (pm *PluginManager) GetToolDefinitionsByType(toolType string) []config.ToolDefData {
	var filtered []config.ToolDefData
	for _, tool := range pm.ltp9ToolDefs() {
		tt := tool.ToolType
		if tt == "" {
			tt = ToolTypeAgent
		}
		if tt == toolType {
			filtered = append(filtered, tool)
		}
	}
	return filtered
}

// GetToolDefinitionsByVisibility 按可见性获取工具定义
func (pm *PluginManager) GetToolDefinitionsByVisibility(visibility string) []config.ToolDefData {
	var filtered []config.ToolDefData
	for _, tool := range pm.ltp9ToolDefs() {
		v := tool.Visibility
		if v == "" {
			v = ToolVisibilityVisible
		}
		if v == visibility {
			filtered = append(filtered, tool)
		}
	}
	return filtered
}

// SearchTools 按名称/描述关键词搜索工具
func (pm *PluginManager) SearchTools(query string) []config.ToolDefData {
	queryLower := strings.ToLower(query)
	var results []config.ToolDefData
	for _, tool := range pm.ltp9ToolDefs() {
		if strings.Contains(strings.ToLower(tool.Name), queryLower) || strings.Contains(strings.ToLower(tool.Description), queryLower) {
			results = append(results, tool)
		}
	}
	return results
}

// FindPluginByToolName 查找注册指定工具名的插件 ID
func (pm *PluginManager) FindPluginByToolName(toolName string) (string, error) {
	if id, ok := ltp9.FindPluginByToolName(toolName); ok {
		return id, nil
	}
	return "", fmt.Errorf("tool %s not found in any loaded plugin", toolName)
}

// IsAsyncTool 判断工具是否声明为异步（插件注册时传 async=true）。
// 异步工具由宿主放到后台执行，调用方立即拿到"任务已启动"，完成后再通知 Planner，
// 避免生图这类耗时工具阻塞规划循环、并在超出预算时产生"超时失败但实际成功"的矛盾结果。
func (pm *PluginManager) IsAsyncTool(toolName string) bool {
	return ltp9.IsToolAsync(toolName)
}

// ExecuteTool 在指定插件中执行工具调用（委托 ltp9.CallTool）
func (pm *PluginManager) ExecuteTool(pluginID string, toolName string, params map[string]any, context map[string]any) (any, error) {
	pm.mu.RLock()
	instance, ok := pm.plugins[pluginID]
	status := PluginStatusUnloaded
	if ok {
		status = instance.Status
	}
	pm.mu.RUnlock()

	if !ok {
		return nil, fmt.Errorf("plugin %s not found", pluginID)
	}
	if status != PluginStatusLoaded || instance.Runtime == nil {
		return nil, fmt.Errorf("plugin %s is not loaded", pluginID)
	}
	return ltp9.CallToolWithContext(pluginID, toolName, params, context)
}

// ExecuteAutonomousTool 执行自主运行工具（委托 ltp9.CallTool，参数携带消息上下文）
func (pm *PluginManager) ExecuteAutonomousTool(pluginID string, toolName string, message *platform.Message, context map[string]any) (any, error) {
	params := map[string]any{
		"message": jsifyMessageSlim(message),
		"context": context,
	}
	return pm.ExecuteTool(pluginID, toolName, params, nil)
}

// NotifyConfigReload 通知插件配置已变更：刷新认证缓存并重载（LTP9 引擎对账感知配置变化）。
func (pm *PluginManager) NotifyConfigReload(pluginID string) {
	pm.LoadPluginAuth(pluginID)
	// 配置变更（含白名单）触发对账重载，保证 config.yaml 变更生效
	ltp9.Rescan()
	pm.rebuildFromLTP()
}

// jsifyMessageSlim 将平台消息转为供插件读取的 map（ExecuteAutonomousTool 用）。
func jsifyMessageSlim(msg *platform.Message) map[string]any {
	if msg == nil {
		return nil
	}
	return map[string]any{
		"id":         msg.ID,
		"senderId":   msg.SenderID,
		"senderName": msg.SenderName,
		"groupId":    msg.GroupID,
		"content":    msg.Content,
		"isAtMe":     msg.IsAtMe,
		"hasImage":   msg.HasImage,
		"timestamp":  msg.Timestamp,
		"platform":   msg.Platform,
	}
}

// targetKey 从 send 目标串解析出群 ID（形如 "group:xxx" 或纯 xxx，最多去掉常见前缀）。
func targetKey(target string) (string, bool) {
	if strings.Contains(target, ":") {
		parts := strings.SplitN(target, ":", 2)
		if parts[0] != "" {
			return parts[1], true
		}
	}
	return "", false
}
