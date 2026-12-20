package assets_embed

import (
	"bytes"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"strings"
)

// 本文件是各资源域的标准访问器：调用方按下表取资源，不再关心目录与文件名常量散落在哪。
//
// 约定：访问器返回的 fs.FS 都是**只读子树**，调用方不得假设它可写；
// 返回字节的访问器一律给出原始内容，不做解码或转码。
//
// 每个访问器直接引用自己的 embed 变量，使链接器能够按二进制实际用到的域裁剪资源。

// ---- 前端公共资源 ----

// FrontendFS 返回前端公共资源树（挂载于 /assets/，三端与扩展包共用一份）。
func FrontendFS() fs.FS { return mustSubEmbed(frontendAssets, "assets/frontend") }

// ---- 六个前端站点 ----

// 客户端站点名（clients/ 下的子树名）。
const (
	ClientCrystal  = "crystal"
	ClientLunar    = "lunar"
	ClientMobile   = "mobile"
	ClientLibrary  = "library"
	ClientMemory   = "memory"
	ClientDatabase = "database"
)

// ClientsFS 返回全部前端站点的父资源树。
func ClientsFS() fs.FS { return mustSubEmbed(clientsAssets, "assets/clients") }

// ClientFS 返回某个前端站点的静态资源树。
func ClientFS(name string) fs.FS {
	if name == "" || name != path.Base(name) {
		panic(fmt.Sprintf("assets_embed: 前端站点名非法: %q", name))
	}
	return mustSubEmbed(clientsAssets, path.Join("assets/clients", name))
}

// ---- 图标 ----

// 内嵌图标名（相对 icons 域根）。
const (
	// IconDefault 月华头像：主程序与所有 Web 应用窗口的图标。
	IconDefault = "icon.ico"
	// IconCrystal 琉璃头像：琉璃桌面窗口图标。
	IconCrystal = "icon_crystal.ico"
)

// IconsFS 返回图标资源树。
func IconsFS() fs.FS { return mustSubEmbed(iconsAssets, "assets/icons") }

// ReadIcon 返回内嵌图标的原始字节。
//
// 只接受 icons 域下的文件名，避免把资源树当成任意文件读取入口。
func ReadIcon(name string) ([]byte, error) {
	return readFlat(iconsAssets, DomainIcons, name, "内嵌图标")
}

// ---- 音频 ----

// 内嵌音频名（相对 voice 域根）。
const (
	// VoiceFailure 失败提示音。
	VoiceFailure = "cartoon-fail.mp3"
	// VoiceNotify 资源产出完成提示音。
	VoiceNotify = "prompt-tone.mp3"
	// VoiceCrystalTemplate 琉璃 TTS 参考音色。
	VoiceCrystalTemplate = "crystal-template.wav"
	// VoiceLunarTemplate 月华 TTS 默认参考音色（推理运行时未收到参考音频时使用）。
	VoiceLunarTemplate = "lunar-template.wav"
)

// VoiceFS 返回音频资源树。
func VoiceFS() fs.FS { return mustSubEmbed(voiceAssets, "assets/voice") }

// ReadVoice 返回内嵌音频的原始字节，只接受 voice 域下的文件名。
func ReadVoice(name string) ([]byte, error) {
	return readFlat(voiceAssets, DomainVoice, name, "内嵌音频")
}

// ---- 离线文档 ----

// ModelsGuideFile 模型下载指南在内嵌资源中的文件名。
const ModelsGuideFile = "models-guide.html"

// GuideFS 返回离线文档资源树。
func GuideFS() fs.FS { return mustSubEmbed(guideAssets, "assets/guide") }

// ModelsGuide 返回模型下载指南的 HTML 内容。
func ModelsGuide() string {
	data, err := readEmbedded(guideAssets, DomainGuide, ModelsGuideFile)
	if err != nil {
		panic(err)
	}
	return string(data)
}

// 端点自述文档在内嵌资源中的文件名（由 lunar_harness 的 cmd/endpointdocs 生成）。
const endpointDocsFile = "endpoint_docs.gen.json"

// EndpointDocs 返回端点自述文档 JSON。
func EndpointDocs() []byte {
	data, err := readEmbedded(serverAssets, DomainServer, endpointDocsFile)
	if err != nil {
		panic(err)
	}
	return data
}

// ---- 提示词 ----

// PromptsFS 返回全部提示词（*.md）的只读资源树。
func PromptsFS() fs.FS { return mustSubEmbed(promptsAssets, "assets/prompts") }

// ReadPrompt 读取提示词；name 可带 "prompts/" 前缀，调用方沿用历史写法即可。
func ReadPrompt(name string) ([]byte, error) {
	if name == "" {
		return nil, fmt.Errorf("assets_embed: 提示词名称为空")
	}
	base := strings.TrimPrefix(name, DomainPrompts+"/")
	data, err := readEmbedded(promptsAssets, DomainPrompts, base)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("assets_embed: 提示词 %s 为空", base)
	}
	return data, nil
}

// ---- 页面注入型智能体脚本 ----

// ScriptsFS 返回页面注入型智能体脚本树（ltpxhost/scripts）。
func ScriptsFS() fs.FS { return mustSubEmbed(ltpxAssets, "assets/ltpxhost/scripts") }

// ReadScript 读取注入型智能体脚本；name 可带 "agents/" 前缀。
func ReadScript(name string) ([]byte, error) {
	if name == "" {
		return nil, fmt.Errorf("assets_embed: 智能体脚本名称为空")
	}
	base := strings.TrimPrefix(name, "agents/")
	data, err := readEmbedded(ltpxAssets, path.Join(DomainLtpx, "scripts"), base)
	if err != nil {
		return nil, fmt.Errorf("读取内嵌智能体脚本 %s 失败: %w", base, err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("assets_embed: 内嵌智能体脚本 %s 为空", base)
	}
	return data, nil
}

// ---- 配置文件 ----

// ConfigFS 返回默认配置资源树（模板名与配置名一致）。
func ConfigFS() fs.FS { return mustSubEmbed(configAssets, "assets/config") }

// ---- 许可证 ----

// LicensesFS 返回项目许可证与第三方许可证全文资源树。
func LicensesFS() fs.FS { return mustSubEmbed(licensesAssets, "assets/licenses") }

// ReadLicense 返回内嵌许可证文件内容（name 相对 licenses 域根）。
func ReadLicense(name string) ([]byte, error) {
	if name == "" || !fs.ValidPath(name) {
		return nil, fmt.Errorf("assets_embed: 许可证名称非法: %q", name)
	}
	data, err := readEmbedded(licensesAssets, DomainLicenses, name)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("assets_embed: 许可证 %s 为空", name)
	}
	return data, nil
}

// ---- 版本管理器 ----

// VersionManagerWebFS 返回版本管理器界面静态资源树（web/：index.html、assets/、backgrounds/）。
func VersionManagerWebFS() fs.FS {
	return mustSubEmbed(versionManagerAssets, "assets/version_manager/web")
}

// VersionManagerCatalog 返回版本管理器内嵌模型链接表 YAML。
func VersionManagerCatalog() ([]byte, error) {
	data, err := readEmbedded(versionManagerAssets, DomainVersionManager, "catalog/models.yaml")
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("assets_embed: 版本管理器模型链接表为空")
	}
	return data, nil
}

// VersionManagerBackground 读取版本管理器内置背景图。
// 星月之树两张主推背景与主程序共用 frontend/background 中的资源，其余预设位于本域 web/backgrounds。
func VersionManagerBackground(name string) ([]byte, error) {
	if name == "" || name != path.Base(name) {
		return nil, fmt.Errorf("assets_embed: 背景名称非法: %q", name)
	}
	data, err := readEmbedded(versionManagerAssets, path.Join(DomainVersionManager, "web"), path.Join("backgrounds", name))
	if err == nil {
		return data, nil
	}
	if name == "tree-water.webp" || name == "tree-fire.webp" {
		return readEmbedded(frontendTreeAssets, path.Join(DomainFrontend, "background"), name)
	}
	return nil, err
}

// readFlat 读取某个 embed 变量中域根下的单层文件，拒绝任何带目录成分的名字。
func readFlat(src embed.FS, domain, name, label string) ([]byte, error) {
	if name == "" || name != path.Base(name) {
		return nil, fmt.Errorf("assets_embed: %s名称非法: %q", label, name)
	}
	data, err := readEmbedded(src, domain, name)
	if err != nil {
		return nil, fmt.Errorf("%s %s 不存在: %w", label, name, err)
	}
	return data, nil
}
