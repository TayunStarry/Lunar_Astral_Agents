package assets

// background.go 内嵌背景图库的随机挑选。
//
// 随机背景随可执行文件发布，不读取 local_data/multimedia/background。
// 目录固定为 assets_embed 的 frontend/background，前端经 /background 端点取图。

import (
	"fmt"
	"io/fs"
	"math/rand"
	"path"
	"strings"

	"LunarSubsystem/AssetsEmbed"
)

// backgroundDir 内嵌背景图库在 frontend 域中的目录
const backgroundDir = "background"

// backgroundContentTypes 背景图库允许的扩展名及其响应类型
var backgroundContentTypes = map[string]string{
	".webp": "image/webp",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".gif":  "image/gif",
}

// RandomBackground 从内嵌背景图库随机挑选一张。
// 返回文件名、图像内容与 Content-Type。
func RandomBackground() (string, []byte, string, error) {
	entries, err := fs.ReadDir(assets_embed.FrontendFS(), backgroundDir)
	if err != nil {
		return "", nil, "", fmt.Errorf("读取内嵌背景图库失败: %w", err)
	}

	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if _, ok := backgroundContentTypes[strings.ToLower(path.Ext(name))]; !ok {
			continue
		}
		files = append(files, name)
	}
	if len(files) == 0 {
		return "", nil, "", fmt.Errorf("内嵌背景图库为空")
	}

	name := files[rand.Intn(len(files))]
	data, err := fs.ReadFile(assets_embed.FrontendFS(), backgroundDir+"/"+name)
	if err != nil {
		return "", nil, "", fmt.Errorf("读取内嵌背景图 %s 失败: %w", name, err)
	}
	return name, data, backgroundContentTypes[strings.ToLower(path.Ext(name))], nil
}
