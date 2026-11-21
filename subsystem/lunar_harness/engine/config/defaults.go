package config

// defaults.go 配置文件清单与默认模板。
//
// 全部可编辑配置使用 YAML：支持注释、人类可读、可用 null 表达「未填写」。
// 启动时由 EnsureConfigFiles 创建缺失文件，并补齐老文件里缺失的配置项。
// 模板只保留默认值；文件头说明与逐行注释由 comments.go 在写盘时统一补齐。

import "strings"

// EditableConfigNames 可被前端 / 智能体读取与写回的配置文件名（不含扩展名）。
var EditableConfigNames = []string{
	"general", "painter", "archive", "layout", "labels",
	"bilibili", "forum", "napcat", "user_avatars", "user_profile", "release",
}

// IsEditableConfig 判断配置名是否在白名单内。
func IsEditableConfig(name string) bool {
	name = trimConfigName(name)
	for _, item := range EditableConfigNames {
		if item == name {
			return true
		}
	}
	return false
}

// trimConfigName 去掉扩展名并做基础归一化。
func trimConfigName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.TrimSuffix(name, ".yaml")
	name = strings.TrimSuffix(name, ".yml")
	return name
}

// defaultTemplates 默认配置文件内容（缺失时原样写入）。
var defaultTemplates = map[string]string{
	"general":      generalTemplate,
	"painter":      painterTemplate,
	"archive":      archiveTemplate,
	"layout":       "[]\n",
	"labels":       labelsTemplate,
	"bilibili":     bilibiliTemplate,
	"forum":        forumTemplate,
	"napcat":       napcatTemplate,
	"user_avatars": userAvatarsTemplate,
	"user_profile": userProfileTemplate,
	"release":      releaseTemplate,
	"remote":       remoteTemplate,
}

// defaultDocuments 由模板转换得到的默认文档（用于补齐缺失配置项）。
var defaultDocuments = func() map[string]string {
	out := make(map[string]string, len(defaultTemplates))
	for name, template := range defaultTemplates {
		jsonDoc, err := YAMLToJSON([]byte(template))
		if err != nil {
			continue
		}
		out[name] = string(jsonDoc)
	}
	return out
}()

const generalTemplate = `agent:
  append_settings: []
  image_input: url
  vision_cache_cap_mb: 512
  vision_max_side: 1024
document_reader:
  scan_chunk_runes: 8000
  scan_max_chunks: 60
  scan_threshold: 24000
  swap_model: true
system:
  allow_lan: false
  auto_https_proxy: false
  character_renderer: atlas
  chat_vram_guard: true
  chat_vram_guard_interval: 16
  chat_vram_guard_mib: 1024
  developer: false
  loop_node_runes: 1024
  loop_segment_runes: 128
  loop_similarity: 0.65
tts:
  disable_postproc: false
  engine: Qwen
  idle_unload_minutes: 5
  instruct: null
  lang: null
  mix: null
  ref_text: null
  seed: 0
  speed: 1.0
  voice: null
web_search:
  cache_enabled: true
  cache_ttl_days: 7
  max_pages: 5
  max_results: 15
  max_run_seconds: 420
  scroll_max_steps: 12
  scroll_settle_ms: 280
  summary_max_chars: 4096
  text_total_chars: 60000
`

const painterTemplate = `allow_diffusion: true
default_scheme: null
image_vram_guard: true
image_vram_guard_mib: 8192
img2img_cfg: null
pixel_budget_mp: null
sd_diffusion_fa: true
sd_flow_shift: 0
sd_image_size: 1024
sd_max_vram: null
sd_offload_to_cpu: always
sd_sampler: auto
sd_scheduler: auto
sd_steps: 40
sd_te_on_cpu: true
sd_vae_backend: null
sd_vae_conv_direct: null
sd_vae_tile_overlap: 0
sd_vae_tile_size: null
sd_vae_tiling: "off"
`

const archiveTemplate = `archive:
  - ./local_data/package/archive/7z.exe
  - C:/Program Files/7-Zip/7z.exe
  - C:/Program Files (x86)/7-Zip/7z.exe
exclude:
  - "*.log"
  - "*.tmp"
  - "*.bak"
  - "*.7z"
  - ".git/"
  - "node_modules/"
  - "__pycache__/"
  - "*.pyc"
  - "*.pyo"
  - "*.egg-info/"
  - "dist/"
  - "build/"
  - ".DS_Store"
  - "*.ts"
  - "*.go"
exclude_dirs_with:
  - metadata.json
import:
  - Lunar_Astral_Agents.exe
  - Lunar_Update_Applier.exe
  - local_data/config/archive.yaml
  - local_data/config/labels.yaml
  - local_data/config/general.yaml
  - local_data/config/painter.yaml
  - local_data/multimedia/background
  - local_data/package
  - local_data/audios
  - local_data/models
level: 5
output: ./local_data/archive/Lunar-Astral-Agents-Release
size: 2048
`

const labelsTemplate = `models: 模型配置
server: 服务器配置
agent: 智能体配置
chat: 聊天显存配置
diffusion: 图像生成配置
bridging: QQ 桥接配置
tts: 语音合成配置
web_search: 网络搜索配置
client: 前端显示配置
release: Gitee 发布配置
default_scheme: 默认模型方案
schemes: 绘图模型方案
label: 方案显示名
steps: 方案推荐步数
diffusion_model: 扩散模型
variational_model: 变分模型
prompt_analysis_model: 提示词精炼模型
prompt_mmproj_model: 多模态提示分析模型
real_esrgan_model: 图像增强模型
developer: 开发者模式
allow_lan: 允许局域网访问
image_input: 静态图思维链形态(url/base64)
vision_max_side: 视觉读取副本最大边长(像素)
vision_cache_cap_mb: 视觉副本缓存池上限(MB)
append_settings: 追加设定(每项一行,附加到提示词末尾)
chat_vram_guard: 聊天显存守卫
chat_vram_guard_mib: 聊天显存守卫阈值(MiB)
chat_vram_guard_interval: 显存守卫应答间隔
allow_diffusion: 允许扩散
image_vram_guard: 画图前显存守卫
image_vram_guard_mib: 画图显存守卫阈值(MiB)
sd_offload_to_cpu: 绘图权重内存卸载(auto/always/off)
sd_te_on_cpu: 提示词精炼模型跑CPU
sd_vae_tiling: VAE分片解码(off/always/auto)
sd_vae_tile_size: VAE分片尺寸(如64x64,空=默认32x32)
sd_vae_tile_overlap: VAE分片重叠比例(0=默认0.5)
sd_max_vram: 显存预算GiB(空=自动,如9)
sd_sampler: 采样器(auto=按模型)
sd_scheduler: 调度器(auto=按模型)
sd_flow_shift: Flow shift(0=auto)
sd_diffusion_fa: 扩散模型flash attention
sd_steps: 默认采样步数(方案未指定steps时)
sd_image_size: 默认图片边长
bridging_type: 桥接类型
bridging_path: 桥接地址
bridging_token: 桥接令牌
bridging_users: 桥接用户
bridging_group_keywords: 群聊关键词
bridging_group_trigger_probability: 无关键词时群聊的触发概率
engine: 语音引擎(Qwen/Kokoro/OmniVoice)
ref_text: 参考音频转写文本
voice: 音色名称
mix: 音色混合列表
speed: 语速倍率
lang: 语言提示
instruct: 音色属性关键词
seed: 随机种子
disable_postproc: 关闭输出后处理
idle_unload_minutes: 引擎闲置卸载阈值(分钟)
max_pages: 结果页数上限
max_results: 搜索结果数
summary_max_chars: 单页摘要字符上限
max_run_seconds: 单次运行时长上限(秒)
character_renderer: 角色渲染器(atlas/bedrock/live2d/gif)
gitee_owner: Gitee 仓库属主
gitee_repo: Gitee 仓库名
gitee_token: Gitee 私人令牌(留空则发布时输入)
include: 随更新包分发的目录/文件
exclude: 更新包排除规则
exclude_dirs_with: 含此文件的目录整体排除
backup_keep: 覆盖前备份保留次数
program_files: 主程序文件清单(必填)
restart_args: 重启主程序参数
target_dir: 程序根目录
package_dir: LTPX 包根目录
`

const bilibiliTemplate = `preference_keywords:
  - AI
  - 人工智能
  - Qwen
  - DeepSeek
  - GLM
  - Kimi
  - Gemma
  - 肥鱼
  - 本地部署
watchlist_budget_sec: null
watchlist_candidate_budget_sec: null
`

const forumTemplate = `account_file: local_data/database/forum/forum_account.json
api_key: null
auto_name: true
auto_reply_max_retries: 3
base_url: null
enabled: false
health_cache_seconds: 30
health_timeout_seconds: 3
instance_name: 月华
join_code: null
poll_min_interval_seconds: 5
qq: null
request_timeout_seconds: 25
round_ttl_seconds: 600
search_limit: 10
uid: null
`

const napcatTemplate = `bridging_group_keywords: []
bridging_group_trigger_probability: null
bridging_path: null
bridging_private_batch_window_ms: null
bridging_private_trigger_probability: null
bridging_token: null
bridging_type: napcat
bridging_users: []
`

const userAvatarsTemplate = `avatars: {}
updated_at: 0
version: 1
`

const userProfileTemplate = `name: null
updated_at: null
version: 1
`

const releaseTemplate = `backup_keep: 3
exclude: []
exclude_dirs_with:
  - metadata.json
gitee_owner: null
gitee_repo: null
gitee_token: null
include:
  - local_data/references
  - local_data/models/broadcaster/omnivoice.dll
  - local_data/models/broadcaster/qwen3tts.dll
  - local_data/models/broadcaster/onnxruntime.dll
  - local_data/models/broadcaster/vulkan-1.dll
  - local_data/models/broadcaster/libgomp-1.dll
  - local_data/models/broadcaster/libwinpthread-1.dll
pack_level: 5
pack_size_mb: 95
package_dir: null
program_files: []
restart_args: []
seven_zip: null
target_dir: "."
`

const remoteTemplate = `remote_bridge_key: null
remote_bridge_url: null
`
