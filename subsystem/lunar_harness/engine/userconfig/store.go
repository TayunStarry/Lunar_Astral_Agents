package userconfig

// store.go 统一用户配置的读写：local_data/config/user.yaml。
//
// 属于配置而不是记忆库数据，与 general.yaml / models.yaml 同级；
// 写入顺序：进程内互斥 → 读全量 → 改目标段 → 临时文件 → rename 原子替换，
// 保证用户信息、头像映射、悬浮窗参数三个写入方不会互相覆盖。
// 旧文件内容损坏时改名备份（*.corrupt-<时间戳>）后按默认值继续。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/internal/textutil"
)

// Path 返回统一用户配置的完整路径。
func Path() string {
	return filepath.Join(config.ConfigDir(), FileName)
}

// EnsureReady 创建配置目录。
func EnsureReady() error {
	mu.Lock()
	defer mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(Path()), 0o755); err != nil {
		return fmt.Errorf("创建配置目录失败: %w", err)
	}
	return nil
}

// Load 读取整份配置（缺失文件返回默认文档）。
func Load() (Document, error) {
	mu.Lock()
	defer mu.Unlock()
	return readLocked()
}

// Update 以「读 → 改 → 写」的方式更新配置；回调返回错误时放弃写入。
func Update(change func(*Document) error) error {
	mu.Lock()
	defer mu.Unlock()
	doc, err := readLocked()
	if err != nil {
		return err
	}
	if err := change(&doc); err != nil {
		return err
	}
	return writeLocked(doc)
}

// ProfileName 读取实例名；未配置时返回空串。
func ProfileName() string {
	doc, err := Load()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(doc.Profile.Name)
}

// SetProfileName 写入实例名。
func SetProfileName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("用户名不能为空")
	}
	if !textutil.ValidUserName(name) {
		return fmt.Errorf("用户名包含非法字符或过长")
	}
	return Update(func(doc *Document) error {
		doc.Profile.Name = name
		doc.Profile.UpdatedAt = time.Now().Unix()
		return nil
	})
}

// Avatars 返回头像映射副本。
func Avatars() (map[string]string, error) {
	doc, err := Load()
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(doc.Avatars.Entries))
	for name, url := range doc.Avatars.Entries {
		out[name] = url
	}
	return out, nil
}

// SetAvatar 写入或覆盖单个头像地址；地址为空等价于删除。
func SetAvatar(name, url string) error {
	name = strings.TrimSpace(name)
	url = strings.TrimSpace(url)
	if name == "" {
		return fmt.Errorf("用户名不能为空")
	}
	if url == "" {
		return RemoveAvatar(name)
	}
	return Update(func(doc *Document) error {
		doc.Avatars.Entries[name] = url
		doc.Avatars.UpdatedAt = time.Now().Unix()
		return nil
	})
}

// RemoveAvatar 删除单个头像定义；本就不存在时视为成功。
func RemoveAvatar(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("用户名不能为空")
	}
	return Update(func(doc *Document) error {
		if _, ok := doc.Avatars.Entries[name]; !ok {
			return nil
		}
		delete(doc.Avatars.Entries, name)
		doc.Avatars.UpdatedAt = time.Now().Unix()
		return nil
	})
}

// PetSize 读取悬浮窗边长；未配置时返回 0。
func PetSize() int {
	doc, err := Load()
	if err != nil {
		return 0
	}
	return doc.Desktoppet.Size
}

// SetPetSize 写入悬浮窗边长。
func SetPetSize(size int) error {
	if size <= 0 || size > MaxPetSize {
		return fmt.Errorf("悬浮窗尺寸不合法: %d", size)
	}
	return Update(func(doc *Document) error {
		doc.Desktoppet.Size = size
		return nil
	})
}

// Validate 校验整份配置（供配置写回与琉璃配置工具调用）。
func Validate(raw []byte) error {
	var doc Document
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("不是合法的 JSON: %w", err)
	}
	for name, url := range doc.Avatars.Entries {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("存在空用户名")
		}
		if strings.TrimSpace(url) == "" {
			return fmt.Errorf("用户名 %s 的头像地址为空", name)
		}
	}
	if doc.Desktoppet.Size < 0 || doc.Desktoppet.Size > MaxPetSize {
		return fmt.Errorf("悬浮窗尺寸超出范围: %d", doc.Desktoppet.Size)
	}
	return nil
}

// defaultDocument 返回空配置（所有段存在，避免下游判空）。
func defaultDocument() Document {
	return Document{
		Profile:    Profile{Version: DocumentVersion},
		Avatars:    AvatarSet{Version: DocumentVersion, Entries: map[string]string{}},
		Desktoppet: Desktoppet{},
	}
}

// readLocked 读取整份配置（调用方必须持有锁）。
func readLocked() (Document, error) {
	path := Path()
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return defaultDocument(), nil
		}
		return Document{}, fmt.Errorf("读取用户配置 %s 失败: %w", FileName, err)
	}
	doc := defaultDocument()
	jsonData, err := config.YAMLToJSON(raw)
	if err != nil {
		return quarantine(path, err)
	}
	if err := json.Unmarshal(jsonData, &doc); err != nil {
		return quarantine(path, err)
	}
	normalize(&doc)
	return doc, nil
}

// quarantine 把损坏文件改名备份后按默认值继续，避免每次读写都失败。
func quarantine(path string, cause error) (Document, error) {
	backup := fmt.Sprintf("%s%s%d", path, corruptMarker, time.Now().Unix())
	if err := os.Rename(path, backup); err != nil {
		return Document{}, fmt.Errorf("解析用户配置 %s 失败: %w（备份失败: %v）", FileName, cause, err)
	}
	logger.Warn("UserConfig", "[用户配置] %s 内容损坏，已备份到 %s: %v", FileName, filepath.Base(backup), cause)
	return defaultDocument(), nil
}

// normalize 补齐空段与非空映射，丢弃空地址条目。
func normalize(doc *Document) {
	if doc.Avatars.Entries == nil {
		doc.Avatars.Entries = map[string]string{}
	}
	for name, url := range doc.Avatars.Entries {
		if strings.TrimSpace(url) == "" {
			delete(doc.Avatars.Entries, name)
		}
	}
}

// writeLocked 原子写入整份配置（调用方必须持有锁）。
func writeLocked(doc Document) error {
	normalize(&doc)
	doc.Profile.Version = DocumentVersion
	doc.Avatars.Version = DocumentVersion
	if doc.Profile.UpdatedAt <= 0 {
		doc.Profile.UpdatedAt = time.Now().Unix()
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("序列化用户配置失败: %w", err)
	}
	yamlDoc, err := config.JSONToYAML(raw)
	if err != nil {
		return fmt.Errorf("序列化用户配置失败: %w", err)
	}
	yamlDoc, err = config.AnnotateYAML(FileName, yamlDoc)
	if err != nil {
		return fmt.Errorf("序列化用户配置失败: %w", err)
	}
	path := Path()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("创建配置目录失败: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, yamlDoc, 0o644); err != nil {
		return fmt.Errorf("写入用户配置失败: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("替换用户配置失败: %w", err)
	}
	return nil
}
