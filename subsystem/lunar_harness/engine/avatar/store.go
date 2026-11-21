package avatar

// store.go 用户名到头像地址映射的读写：local_data/config/user_avatars.yaml。
//
// 属于配置而不是记忆库数据，与 general.yaml / painter.yaml 同级，因此琉璃的配置工具
// 也可以调控它。写入顺序：进程内互斥 → 临时文件 → rename 原子替换；旧文件内容损坏
// 时改名备份（*.corrupt-<时间戳>）后按空表继续，避免每次读写都失败。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
)

// Dir 返回映射文件所在目录（local_data/config）。
func Dir() string {
	if dirOverride != "" {
		return dirOverride
	}
	return filepath.Join(config.LocalDir, configDirName)
}

// Path 返回映射文件完整路径。
func Path() string {
	return filepath.Join(Dir(), FileName)
}

// EnsureReady 创建配置目录。
func EnsureReady() error {
	mu.Lock()
	defer mu.Unlock()
	if err := os.MkdirAll(Dir(), 0755); err != nil {
		return fmt.Errorf("创建配置目录失败: %w", err)
	}
	return nil
}

// List 返回全部「用户名 → 头像地址」映射（副本）。
func List() (map[string]string, error) {
	mu.Lock()
	defer mu.Unlock()
	book, err := readBookLocked()
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(book.Avatars))
	for name, url := range book.Avatars {
		out[name] = url
	}
	return out, nil
}

// Set 写入或覆盖单个用户名的头像地址；地址为空等价于删除该定义。
func Set(name, url string) error {
	name = strings.TrimSpace(name)
	url = strings.TrimSpace(url)
	if name == "" {
		return fmt.Errorf("用户名不能为空")
	}
	if len([]rune(name)) > NameMaxRunes {
		return fmt.Errorf("用户名过长（最多 %d 个字符）", NameMaxRunes)
	}
	if url == "" {
		return Remove(name)
	}
	// 本地图片一律先归入专用目录：前端上传与「让月华绘制」都只负责给出地址，
	// 是否落在可回收的内容仓库由这里纠正，避免头像被当成无引用媒体清理。
	if localized, moved := localizeImageURL(url); moved {
		url = localized
	}
	if len([]rune(url)) > URLMaxRunes {
		return fmt.Errorf("头像地址过长（最多 %d 个字符）", URLMaxRunes)
	}
	mu.Lock()
	defer mu.Unlock()
	book, err := readBookLocked()
	if err != nil {
		return err
	}
	book.Avatars[name] = url
	return writeBookLocked(book)
}

// Remove 删除单个用户名的头像定义；本就不存在时视为成功。
func Remove(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("用户名不能为空")
	}
	mu.Lock()
	defer mu.Unlock()
	book, err := readBookLocked()
	if err != nil {
		return err
	}
	if _, ok := book.Avatars[name]; !ok {
		return nil
	}
	delete(book.Avatars, name)
	return writeBookLocked(book)
}

// Validate 校验映射文件内容（供琉璃配置工具写回前调用）。
func Validate(raw []byte) error {
	var book Book
	if err := json.Unmarshal(raw, &book); err != nil {
		return fmt.Errorf("不是合法的 JSON: %w", err)
	}
	if book.Avatars == nil {
		return fmt.Errorf("缺少 avatars 映射对象")
	}
	for name, url := range book.Avatars {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("存在空用户名")
		}
		if strings.TrimSpace(url) == "" {
			return fmt.Errorf("用户名 %s 的头像地址为空", name)
		}
	}
	return nil
}

// readBookLocked 读取映射文件（调用方必须持有写锁）。
//
// 文件不存在返回空表；内容损坏时把原文件改名备份后按空表继续，保证后续写入可用。
func readBookLocked() (Book, error) {
	path := Path()
	empty := Book{Version: BookVersion, Avatars: map[string]string{}}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return empty, nil
		}
		return Book{}, fmt.Errorf("读取头像映射 %s 失败: %w", FileName, err)
	}
	book := empty
	jsonData, err := config.YAMLToJSON(raw)
	if err != nil {
		backup := fmt.Sprintf("%s%s%d", path, corruptMarker, time.Now().Unix())
		if renameErr := os.Rename(path, backup); renameErr != nil {
			return Book{}, fmt.Errorf("解析头像映射 %s 失败: %w（备份失败: %v）", FileName, err, renameErr)
		}
		logger.Warn("Avatar", "[头像映射] %s 内容损坏，已备份到 %s: %v", FileName, filepath.Base(backup), err)
		return empty, nil
	}
	if err := json.Unmarshal(jsonData, &book); err != nil {
		backup := fmt.Sprintf("%s%s%d", path, corruptMarker, time.Now().Unix())
		if renameErr := os.Rename(path, backup); renameErr != nil {
			return Book{}, fmt.Errorf("解析头像映射 %s 失败: %w（备份失败: %v）", FileName, err, renameErr)
		}
		logger.Warn("Avatar", "[头像映射] %s 内容损坏，已备份到 %s: %v", FileName, filepath.Base(backup), err)
		return empty, nil
	}
	if book.Avatars == nil {
		book.Avatars = map[string]string{}
	}
	// 空地址会让前端渲染成空白头像，读取时直接丢弃。
	for name, url := range book.Avatars {
		if strings.TrimSpace(url) == "" {
			delete(book.Avatars, name)
		}
	}
	return book, nil
}

// writeBookLocked 原子写入映射文件（调用方必须持有写锁）。
func writeBookLocked(book Book) error {
	path := Path()
	if err := os.MkdirAll(Dir(), 0755); err != nil {
		return fmt.Errorf("创建配置目录失败: %w", err)
	}
	book.Version = BookVersion
	book.UpdatedAt = time.Now().Unix()
	if book.Avatars == nil {
		book.Avatars = map[string]string{}
	}
	raw, err := json.Marshal(book)
	if err != nil {
		return fmt.Errorf("序列化头像映射失败: %w", err)
	}
	yamlDoc, err := config.JSONToYAML(raw)
	if err != nil {
		return fmt.Errorf("序列化头像映射失败: %w", err)
	}
	yamlDoc, err = config.AnnotateYAML(FileName, yamlDoc)
	if err != nil {
		return fmt.Errorf("序列化头像映射失败: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, yamlDoc, 0644); err != nil {
		return fmt.Errorf("写入头像映射失败: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("替换头像映射失败: %w", err)
	}
	return nil
}
