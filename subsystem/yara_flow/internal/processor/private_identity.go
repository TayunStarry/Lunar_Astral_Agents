package processor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/paths"
	"YaraFlow/internal/webui"
)

var localChatIdentityPath = paths.Join("data", "local_chat_identity.json")

// privateChatIdentity 本地聊天的用户身份自定义。
// 助手人设只来自配置文件，这里不保存任何助手名字/风格字段。
// 空字段表示沿用配置默认值，保证老配置不改也能正常工作。
type privateChatIdentity struct {
	UserNickname string `json:"user_nickname"`
	UserAddress  string `json:"user_address"`
}

type privateIdentityStore struct {
	mu     sync.RWMutex
	once   sync.Once
	path   string
	values privateChatIdentity
}

func newPrivateIdentityStore(path string) *privateIdentityStore {
	return &privateIdentityStore{path: path}
}

func (s *privateIdentityStore) load() {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if !os.IsNotExist(err) {
			logger.Sugar.Warnw("[本地私聊] 身份配置读取失败", "path", s.path, "error", err)
		}
		return
	}
	var values privateChatIdentity
	if err := json.Unmarshal(data, &values); err != nil {
		logger.Sugar.Warnw("[本地私聊] 身份配置解析失败", "path", s.path, "error", err)
		return
	}
	s.mu.Lock()
	s.values = values
	s.mu.Unlock()
}

func (s *privateIdentityStore) raw() privateChatIdentity {
	s.once.Do(s.load)
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.values
}

func (s *privateIdentityStore) save(values privateChatIdentity) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return fmt.Errorf("创建身份配置目录失败: %w", err)
	}
	payload, err := json.MarshalIndent(values, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化身份配置失败: %w", err)
	}
	if err := os.WriteFile(s.path, payload, 0o644); err != nil {
		return fmt.Errorf("写入身份配置失败: %w", err)
	}
	s.mu.Lock()
	s.values = values
	s.mu.Unlock()
	return nil
}

func (bot *ChatBot) privateIdentityDefaults() privateChatIdentity {
	user := strings.TrimSpace(bot.config.LocalChat.UserNickname)
	if user == "" {
		user = strings.TrimSpace(bot.config.LocalChat.UserName)
	}
	if user == "" {
		user = "用户"
	}
	address := strings.TrimSpace(bot.config.LocalChat.UserAddress)
	if address == "" {
		address = user
	}
	return privateChatIdentity{
		UserNickname: user,
		UserAddress:  address,
	}
}

func (bot *ChatBot) privateIdentitySnapshot() privateChatIdentity {
	defaults := bot.privateIdentityDefaults()
	if bot.privateIdentity == nil {
		return defaults
	}
	values := bot.privateIdentity.raw()
	if strings.TrimSpace(values.UserNickname) == "" {
		values.UserNickname = defaults.UserNickname
	}
	if strings.TrimSpace(values.UserAddress) == "" {
		values.UserAddress = defaults.UserAddress
	}
	values.UserNickname = strings.TrimSpace(values.UserNickname)
	values.UserAddress = strings.TrimSpace(values.UserAddress)
	return values
}

func (bot *ChatBot) localChatIdentity() webui.LocalChatIdentity {
	effective := bot.privateIdentitySnapshot()
	defaults := bot.privateIdentityDefaults()
	stored := privateChatIdentity{}
	if bot.privateIdentity != nil {
		stored = bot.privateIdentity.raw()
	}
	return webui.LocalChatIdentity{
		UserNickname:        effective.UserNickname,
		UserAddress:         effective.UserAddress,
		StoredUserNickname:  strings.TrimSpace(stored.UserNickname),
		StoredUserAddress:   strings.TrimSpace(stored.UserAddress),
		DefaultUserNickname: defaults.UserNickname,
		DefaultUserAddress:  defaults.UserAddress,
	}
}

// LocalChatIdentity 实现 webui.LocalChatProvider 接口。
func (bot *ChatBot) LocalChatIdentity(_ context.Context) (webui.LocalChatIdentity, error) {
	return bot.localChatIdentity(), nil
}

// SetLocalChatIdentity 实现 webui.LocalChatProvider 接口。
func (bot *ChatBot) SetLocalChatIdentity(_ context.Context, req webui.LocalChatIdentity) (webui.LocalChatIdentity, error) {
	return bot.setLocalChatIdentity(req)
}

func (bot *ChatBot) setLocalChatIdentity(req webui.LocalChatIdentity) (webui.LocalChatIdentity, error) {
	next := privateChatIdentity{
		UserNickname: strings.TrimSpace(req.UserNickname),
		UserAddress:  strings.TrimSpace(req.UserAddress),
	}
	if len([]rune(next.UserNickname)) > 24 {
		return webui.LocalChatIdentity{}, fmt.Errorf("用户昵称过长（最多 24 字）")
	}
	if len([]rune(next.UserAddress)) > 24 {
		return webui.LocalChatIdentity{}, fmt.Errorf("用户称呼过长（最多 24 字）")
	}
	if bot.privateIdentity == nil {
		return webui.LocalChatIdentity{}, fmt.Errorf("本地聊天身份存储未初始化")
	}
	if err := bot.privateIdentity.save(next); err != nil {
		return webui.LocalChatIdentity{}, err
	}
	effective := bot.privateIdentitySnapshot()
	logger.Sugar.Infow("[本地私聊] 用户身份已更新",
		"user_nickname", effective.UserNickname,
		"user_address", effective.UserAddress)
	return bot.localChatIdentity(), nil
}
