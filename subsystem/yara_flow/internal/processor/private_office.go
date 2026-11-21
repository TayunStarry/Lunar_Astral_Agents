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
	"YaraFlow/internal/psyche"
	"YaraFlow/internal/webui"
)

var localChatOfficePath = paths.Join("data", "local_chat_office.json")

type privateOfficeSelection struct {
	Workspace string `json:"workspace"`
}

type privateOfficeStore struct {
	mu     sync.RWMutex
	once   sync.Once
	path   string
	values privateOfficeSelection
}

func newPrivateOfficeStore(path string) *privateOfficeStore {
	return &privateOfficeStore{path: path}
}

func (s *privateOfficeStore) load() {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if !os.IsNotExist(err) {
			logger.Sugar.Warnw("[本地私聊] 办公区配置读取失败", "path", s.path, "error", err)
		}
		return
	}
	var values privateOfficeSelection
	if err := json.Unmarshal(data, &values); err != nil {
		logger.Sugar.Warnw("[本地私聊] 办公区配置解析失败", "path", s.path, "error", err)
		return
	}
	s.mu.Lock()
	s.values = values
	s.mu.Unlock()
}

func (s *privateOfficeStore) raw() privateOfficeSelection {
	s.once.Do(s.load)
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.values
}

func (s *privateOfficeStore) save(values privateOfficeSelection) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return fmt.Errorf("创建办公区配置目录失败: %w", err)
	}
	payload, err := json.MarshalIndent(values, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化办公区配置失败: %w", err)
	}
	if err := os.WriteFile(s.path, payload, 0o644); err != nil {
		return fmt.Errorf("写入办公区配置失败: %w", err)
	}
	s.mu.Lock()
	s.values = values
	s.mu.Unlock()
	return nil
}

func (bot *ChatBot) privateOfficeDefaultWorkspace() string {
	if bot.privateOffice == nil {
		return ""
	}
	abs, err := bot.normalizeOfficeWorkspace(bot.config.LocalChat.OfficeWorkspace)
	if err != nil {
		return ""
	}
	return abs
}

// privateOfficeWorkspace 返回当前生效的办公区：本地选择优先，其次配置默认值。
func (bot *ChatBot) privateOfficeWorkspace() string {
	if bot.privateOffice == nil {
		return bot.privateOfficeDefaultWorkspace()
	}
	stored := strings.TrimSpace(bot.privateOffice.raw().Workspace)
	if stored == "" {
		return bot.privateOfficeDefaultWorkspace()
	}
	abs, err := bot.normalizeOfficeWorkspace(stored)
	if err != nil {
		logger.Sugar.Warnw("[本地私聊] 已选办公区不可用，回落到默认", "workspace", stored, "error", err)
		return bot.privateOfficeDefaultWorkspace()
	}
	return abs
}

func (bot *ChatBot) privateOfficeAllowed() []string {
	allowed := make([]string, 0, len(bot.config.LocalChat.OfficeWhitelist))
	for _, raw := range bot.config.LocalChat.OfficeWhitelist {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		// M1：白名单也走和执行侧同一套规范化，否则 junction/大小写会让两边口径不同。
		allowed = append(allowed, psyche.CanonicalPath(raw))
	}
	return allowed
}

// normalizeOfficeWorkspace 校验办公区：必须是已存在的目录。
// M1：用 psyche.CanonicalPath（EvalSymlinks + 绝对化）把 junction/符号链接解成真实目录，
// 和执行侧 NewWorkspaceSandbox 共用同一口径；持久化的也是规范化后的路径。
//
// 默认安全（可用配置回退）：
//   - 配置了白名单：必须在白名单内；
//   - 白名单为空：默认拒绝任意目录，仅临时目录直接放行；
//   - 用户个人目录（C:\Users\<name>）需要显式白名单或 office_allow_user_profile=true；
//   - office_allow_any_workspace=true 可恢复"白名单为空不限制"的旧行为。
func (bot *ChatBot) normalizeOfficeWorkspace(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	abs := psyche.CanonicalPath(raw)
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("办公区不存在: %s", abs)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("办公区不是目录: %s", abs)
	}
	allowed := bot.privateOfficeAllowed()
	if len(allowed) > 0 {
		inside := false
		for _, root := range allowed {
			if privatePathWithin(root, abs) {
				inside = true
				break
			}
		}
		if !inside {
			return "", fmt.Errorf("办公区不在白名单内: %s", abs)
		}
		return abs, nil
	}
	// 白名单为空：临时目录是安全的草稿区，始终允许；其余默认拒绝。
	if root := privateTempRoot(); root != "" && privatePathWithin(root, abs) {
		return abs, nil
	}
	safe := &bot.config.LocalChat
	if home := privateUserHomeRoot(); home != "" && privatePathWithin(home, abs) {
		if safe.OfficeAllowUserProfile {
			return abs, nil
		}
		return "", fmt.Errorf("默认不允许把用户目录当办公区: %s；如确需使用，请把该目录写进 local_chat.office_whitelist，或设置 local_chat.office_allow_user_profile: true", abs)
	}
	if !safe.OfficeAllowAnyWorkspace {
		return "", fmt.Errorf("未配置办公区白名单（local_chat.office_whitelist），默认拒绝选择任意目录: %s；临时目录仍允许。要放开请显式配置白名单，或设置 local_chat.office_allow_any_workspace: true（旧行为）", abs)
	}
	return abs, nil
}

// privateTempRoot 返回系统临时目录的规范路径（临时目录默认允许当办公区）。
func privateTempRoot() string {
	raw := strings.TrimSpace(os.TempDir())
	if raw == "" {
		return ""
	}
	return psyche.CanonicalPath(raw)
}

// privateUserHomeRoot 返回当前用户个人目录的规范路径（默认拒绝当办公区）。
func privateUserHomeRoot() string {
	raw, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	return psyche.CanonicalPath(raw)
}

func privatePathWithin(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != ".."
}

func (bot *ChatBot) localChatOffice() webui.LocalChatOffice {
	defaultWorkspace := ""
	if bot.privateOffice != nil {
		if abs, err := bot.normalizeOfficeWorkspace(bot.config.LocalChat.OfficeWorkspace); err == nil {
			defaultWorkspace = abs
		}
	}
	return webui.LocalChatOffice{
		Workspace: bot.privateOfficeWorkspace(),
		Default:   defaultWorkspace,
		Allowed:   bot.privateOfficeAllowed(),
	}
}

// privateOfficeToolResult 处理 office_workspace 工具：空参数=查看，传路径=切换。
func (bot *ChatBot) privateOfficeToolResult(workspace string) (string, bool) {
	if strings.TrimSpace(workspace) == "" {
		current := bot.privateOfficeWorkspace()
		if current == "" {
			return "当前使用心灵默认办公目录，没有单独选择办公区。", true
		}
		return "当前办公区：" + current, true
	}
	normalized, err := bot.normalizeOfficeWorkspace(workspace)
	if err != nil {
		return "切换失败：" + err.Error(), false
	}
	if bot.privateOffice == nil {
		return "切换失败：办公区存储未初始化", false
	}
	if err := bot.privateOffice.save(privateOfficeSelection{Workspace: normalized}); err != nil {
		return "切换失败：" + err.Error(), false
	}
	logger.Sugar.Infow("[本地私聊] 办公区已切换", "workspace", normalized)
	return "办公区已切换到：" + normalized, true
}

// LocalChatOffice 实现 webui.LocalChatProvider 接口。
func (bot *ChatBot) LocalChatOffice(_ context.Context) (webui.LocalChatOffice, error) {
	return bot.localChatOffice(), nil
}

// SetLocalChatOffice 实现 webui.LocalChatProvider 接口。
func (bot *ChatBot) SetLocalChatOffice(_ context.Context, req webui.LocalChatOffice) (webui.LocalChatOffice, error) {
	if bot.privateOffice == nil {
		return webui.LocalChatOffice{}, fmt.Errorf("本地聊天办公区存储未初始化")
	}
	workspace, err := bot.normalizeOfficeWorkspace(req.Workspace)
	if err != nil {
		return webui.LocalChatOffice{}, err
	}
	if err := bot.privateOffice.save(privateOfficeSelection{Workspace: workspace}); err != nil {
		return webui.LocalChatOffice{}, err
	}
	logger.Sugar.Infow("[本地私聊] 办公区已更新", "workspace", workspace)
	return bot.localChatOffice(), nil
}
