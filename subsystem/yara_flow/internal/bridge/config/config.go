package config

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/bridge/logger"
	"YaraFlow/internal/bridge/types"
	"YaraFlow/internal/paths"

	"github.com/fsnotify/fsnotify"
)

var (
	AppConfig          types.Config
	GroupMembers       = make(map[int64]map[int64]string)
	GroupNames         = make(map[int64]string)
	NapcatConnected    bool
	LunarConnected     bool
	NapcatWasConnected bool
	LunarWasConnected  bool

	// ConfigChanged 配置变更信号通道，热重载时通知各模块
	ConfigChanged = make(chan struct{}, 1)
	configMu      sync.RWMutex
)

func GetGroupName(groupID int64) string {
	if name, ok := GroupNames[groupID]; ok {
		return name
	}
	return fmt.Sprintf("%d", groupID)
}

func LoadConfig() error {
	configFile := paths.Shared("lunar_config.json")

	configData, err := os.ReadFile(configFile)
	if err != nil {
		return fmt.Errorf("读取配置文件失败: %w", err)
	}

	if err := json.Unmarshal(configData, &AppConfig); err != nil {
		return fmt.Errorf("解析配置文件失败: %w", err)
	}

	logger.Info("配置文件加载完成")
	return nil
}

// GetNapcatHTTPBaseURL 把配置里的 NapCat WS 地址转换为 HTTP API 基地址。
// 正确解析 ws/wss 与 host:port/path，避免简单字符串替换破坏 wss:// 或带路径的地址。
func GetNapcatHTTPBaseURL() string {
	raw := strings.TrimSpace(AppConfig.QQAdapter.NapcatWsServer)
	if raw == "" {
		return ""
	}

	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" {
		// 没写协议时按 ws:// 补全，保持原有容错。
		parsed, err = url.Parse("ws://" + strings.TrimPrefix(raw, "//"))
		if err != nil {
			logger.Warn("NapCat 地址解析失败，回落到字符串替换: %v", err)
			return strings.Replace(raw, "ws://", "http://", 1)
		}
	}

	switch parsed.Scheme {
	case "ws":
		parsed.Scheme = "http"
	case "wss":
		parsed.Scheme = "https"
	case "http", "https":
		// 已经是 HTTP 地址，保持原样
	default:
		parsed.Scheme = "http"
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""

	return strings.TrimSuffix(parsed.String(), "/")
}

func StringToInt64(s string) int64 {
	val, _ := strconv.ParseInt(s, 10, 64)
	return val
}

// IsBlockedUser 检查用户是否在全局黑名单中
func IsBlockedUser(userID int64) bool {
	for _, id := range AppConfig.QQAdapter.BlockedUserIDs {
		if StringToInt64(id) == userID {
			return true
		}
	}
	return false
}

// IsInGroupList 检查群组是否在群聊名单中（根据白名单/黑名单模式）
func IsInGroupList(groupID int64) bool {
	list := AppConfig.QQAdapter.GroupList
	if len(list) == 0 {
		// 名单为空：白名单模式不处理任何群，黑名单模式处理所有群
		return AppConfig.QQAdapter.GroupListType == "blacklist"
	}
	inList := false
	for _, id := range list {
		if StringToInt64(id) == groupID {
			inList = true
			break
		}
	}
	if AppConfig.QQAdapter.GroupListType == "blacklist" {
		return !inList
	}
	return inList
}

// IsInPrivateList 检查用户是否在私聊名单中（根据白名单/黑名单模式）
func IsInPrivateList(userID int64) bool {
	list := AppConfig.QQAdapter.PrivateList
	if len(list) == 0 {
		// 名单为空：白名单模式不处理任何私聊，黑名单模式处理所有私聊
		return AppConfig.QQAdapter.PrivateListType == "blacklist"
	}
	inList := false
	for _, id := range list {
		if StringToInt64(id) == userID {
			inList = true
			break
		}
	}
	if AppConfig.QQAdapter.PrivateListType == "blacklist" {
		return !inList
	}
	return inList
}

// GetUserName 返回群成员昵称；没有缓存时回退到 QQ 号。
func GetUserName(groupID int64, userID int64) string {
	nickname := ""
	if groupID > 0 && userID > 0 {
		if members, ok := GroupMembers[groupID]; ok {
			if name, ok := members[userID]; ok {
				nickname = name
			}
		}
	}
	if nickname == "" {
		nickname = fmt.Sprintf("%d", userID)
	}
	return nickname
}

// ReloadConfig 重新加载配置文件（热重载）
func ReloadConfig() error {
	configFile := paths.Shared("lunar_config.json")

	configData, err := os.ReadFile(configFile)
	if err != nil {
		return fmt.Errorf("读取配置文件失败: %w", err)
	}

	var newConfig types.Config
	if err := json.Unmarshal(configData, &newConfig); err != nil {
		return fmt.Errorf("解析配置文件失败: %w", err)
	}

	configMu.Lock()
	AppConfig = newConfig
	configMu.Unlock()

	logger.Info("[热重载] 配置文件已重新加载")

	// 清空群成员/群名缓存；bridge.Start 收到 ConfigChanged 后会调用 FetchGroupMembers 重新拉取。
	GroupMembers = make(map[int64]map[int64]string)
	GroupNames = make(map[int64]string)

	// 通知各模块配置已变更
	select {
	case ConfigChanged <- struct{}{}:
	default:
	}

	return nil
}

// WatchConfig 监听配置文件变更，自动热重载
func WatchConfig() {
	configFile := paths.Shared("lunar_config.json")

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		logger.Warn("[热重载] 创建文件监听器失败: %v", err)
		return
	}

	if err := watcher.Add(configFile); err != nil {
		logger.Warn("[热重载] 监听配置文件失败: %v", err)
		watcher.Close()
		return
	}

	logger.Info("[热重载] 配置文件监听已启动: %s", configFile)

	go func() {
		defer watcher.Close()

		var debounceTimer *time.Timer
		for {
			select {
			case event, ok := <-watcher.Events:
				if !ok {
					return
				}
				if event.Has(fsnotify.Write) || event.Has(fsnotify.Create) || event.Has(fsnotify.Rename) {
					// 防抖：300ms 内多次写入只触发一次重载
					if debounceTimer != nil {
						debounceTimer.Stop()
					}
					debounceTimer = time.AfterFunc(300*time.Millisecond, func() {
						logger.Info("[热重载] 检测到配置文件变更，正在重新加载...")
						if err := ReloadConfig(); err != nil {
							logger.Error("[热重载] 配置重载失败: %v", err)
						}
						// ReloadConfig 成功后会发送 ConfigChanged 信号，
						// main.go 监听该信号执行：断开旧 WS + 刷新群成员，
						// ConnectToNapcatWebSocket/ConnectToLunarWebSocket 的 for 循环会自动用新配置重连
					})
				}
			case err, ok := <-watcher.Errors:
				if !ok {
					return
				}
				logger.Error("[热重载] 文件监听错误: %v", err)
			}
		}
	}()
}
