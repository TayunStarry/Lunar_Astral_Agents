package tongshadow

import (
	crand "crypto/rand"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
)

// selfPortraitDescribePrompt 添加自画像时固定使用的外貌描述提示词
const selfPortraitDescribePrompt = "请详细描述图中人物的外貌特征：发型、发色、瞳色、脸型、服装风格、配饰、体型、气质。忽略背景和环境。用中文简短回答。"

// maxPortraits 瞳影只保留一张自画像
const maxPortraits = 1

// Manager 瞳影管理器：负责自画像的增删查，以及把自画像与外貌描述提供给视觉工具判断"是不是自己"。
type Manager struct {
	store   *Store
	vision  llm.VisionProvider
	enabled bool
}

// DefaultManager 全局默认瞳影管理器
var DefaultManager *Manager

// InitManager 初始化瞳影管理器。
// 无论开关是否打开都会初始化，保证瞳影页面始终能展示已保存的自画像；
// enabled 只控制"把外貌描述注入人设"和识图工具的自画像判断能力。
func InitManager(vision llm.VisionProvider, cfg config.TongShadowConfig) (*Manager, error) {
	mgr := &Manager{
		store:   NewStore(),
		vision:  vision,
		enabled: cfg.Enabled,
	}

	DefaultManager = mgr
	logger.Sugar.Infow("[瞳影] 管理器初始化完成", "enabled", cfg.Enabled)
	return mgr, nil
}

// AddPortrait 添加自画像（VLM 生成外貌描述后入库）
func (m *Manager) AddPortrait(imageData []byte, mimeType string) (*PortraitListItem, error) {
	if m.vision == nil {
		return nil, fmt.Errorf("视觉模型未配置，无法生成外貌描述")
	}

	// 1. 计算 SHA256 去重
	hash := fmt.Sprintf("%x", sha256.Sum256(imageData))

	existing, err := m.store.GetByHash(hash)
	if err != nil {
		return nil, fmt.Errorf("[瞳影] 检查重复失败: %w", err)
	}
	if existing != nil {
		return nil, fmt.Errorf("该图片已存在")
	}

	// 2. 数量上限检查（只保留一张）
	count, err := m.store.Count()
	if err != nil {
		return nil, fmt.Errorf("[瞳影] 查询数量失败: %w", err)
	}
	if count >= maxPortraits {
		return nil, fmt.Errorf("自画像只保留一张，请先删除现有的自画像")
	}

	// 3. VLM 生成外貌描述
	description, err := m.vision.DescribeImage(imageData, selfPortraitDescribePrompt)
	if err != nil {
		return nil, fmt.Errorf("外貌描述生成失败，请稍后重试: %w", err)
	}

	description = strings.TrimSpace(description)
	if description == "" {
		return nil, fmt.Errorf("外貌描述生成失败，VLM 返回空结果")
	}

	// 4. 写入数据库
	id := newID()
	now := time.Now()

	portrait := &Portrait{
		ID:          id,
		ImageData:   imageData,
		ImageHash:   hash,
		MimeType:    mimeType,
		Description: description,
		CreatedAt:   now,
	}

	if err := m.store.Add(portrait); err != nil {
		return nil, fmt.Errorf("[瞳影] 存储自画像失败: %w", err)
	}

	logger.Sugar.Infow("[瞳影] 自画像已添加",
		"id", id,
		"hash", hash[:16],
		"description", truncate(description, 50),
	)

	return &PortraitListItem{
		ID:          id,
		ImageHash:   hash,
		MimeType:    mimeType,
		Description: description,
		CreatedAt:   now,
	}, nil
}

// DeletePortrait 删除自画像
func (m *Manager) DeletePortrait(id string) error {
	if err := m.store.Delete(id); err != nil {
		return err
	}

	logger.Sugar.Infow("[瞳影] 自画像已删除", "id", id)
	return nil
}

// ListPortraits 列出所有自画像（不含原始图片）
func (m *Manager) ListPortraits() ([]*PortraitListItem, error) {
	return m.store.List()
}

// GetImageData 获取图片数据
func (m *Manager) GetImageData(id string) ([]byte, string, error) {
	return m.store.GetImageData(id)
}

// GetPortraitReferences 返回所有自画像的图片数据与外貌描述。
// 供 describe_image 判断"图中的形象是不是自己"时作为参考，不再做向量相似度匹配。
func (m *Manager) GetPortraitReferences() ([][]byte, []string, error) {
	portraits, err := m.store.GetAll()
	if err != nil {
		return nil, nil, err
	}

	images := make([][]byte, 0, len(portraits))
	descriptions := make([]string, 0, len(portraits))
	for _, p := range portraits {
		if len(p.ImageData) == 0 {
			continue
		}
		images = append(images, p.ImageData)
		descriptions = append(descriptions, p.Description)
	}
	return images, descriptions, nil
}

// GetSelfDescription 返回自我外貌描述，供回复人设自动引用。
// 仅当瞳影开启时才注入，关闭时页面仍可查看自画像，但不影响对话人设。
func (m *Manager) GetSelfDescription() string {
	if !m.enabled {
		return ""
	}

	p, err := m.store.GetLatest()
	if err != nil || p == nil {
		return ""
	}
	desc := strings.TrimSpace(p.Description)
	if desc == "" {
		return ""
	}
	return "你的外貌特征：" + desc
}

func truncate(s string, maxLen int) string {
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen]) + "..."
}

func newID() string {
	b := make([]byte, 16)
	crand.Read(b)
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
