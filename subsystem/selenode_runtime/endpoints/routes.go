// Package endpoints 是月枢统一推理引擎对外的 HTTP 端点清单。
//
// 端点与处理器都由本模块维护：宿主（LunarHarnessFlash）只在统一路由注册表里
// 引用 `Routes`，不再持有任何推理端点的路径与实现。独立编译引擎时同一个
// `Routes` 由引擎自己的服务端装载，两侧的端点集合因此不可能分叉。
package endpoints

import (
	"net/http"

	"LunarSubsystem/SelenodeRuntime/broadcaster"
	"LunarSubsystem/SelenodeRuntime/httpapi"
)

// Route 单条推理端点。
//
// 字段顺序与宿主的 SystemEndpoint 保持一致（Path / Handler / Method / Description），
// 端点自述文档生成器按字段名解析，两边可以直接对齐。
type Route struct {
	// Path 端点路径（ServeMux 模式）
	Path string
	// Handler 处理函数
	Handler http.HandlerFunc
	// Method 允许的方法（"GET"/"POST" 等，文档用途）
	Method string
	// Description 端点说明（供自述文档展示）
	Description string
}

// Routes 推理引擎对外端点（对话 / 嵌入 / 模型控制 / 图像 / 音乐 / 语音 / 播报）。
//
// 这里是引擎 HTTP 面的唯一登记处：新增端点只改这一份，宿主与独立引擎同时生效。
var Routes = []Route{
	// ==================== 推理端点 ====================
	{Path: "/agent/chat/completions", Handler: httpapi.ChatHandler, Method: "POST", Description: "对话补全（OpenAI v1 形状的超集：id/created/usage/finish_reason 齐全，stream: true 走 SSE；model 不填走主推理模型 default_reasoning，填了按用途名或物理 id 换模型并按槽位规则装载；扩展 thinking / reasoning_content / kv_cache，多模态：OpenAI 的 image_url 在入口折算为 image_static 信封（声明为 image/gif、image/apng 的动图直接 400），其余旧信封直接 400）"},
	{Path: "/agent/completions", Handler: httpapi.CompletionsHandler, Method: "POST", Description: "文本补全（OpenAI completions 兼容层：prompt 作为一条 user 消息走聊天模板，正文回 choices[].text；echo / suffix / best_of>1 / prompt 数组与 token 数组明确 400，thinking 缺省关闭）"},
	{Path: "/agent/embeddings", Handler: httpapi.EmbeddingHandler, Method: "POST", Description: "文本嵌入（OpenAI v1 形状；input 支持字符串与字符串数组；model 不填走 text_embedding，可绑定 embedding/tool 模型）"},
	{Path: "/agent/models", Handler: httpapi.ModelsHandler, Method: "GET", Description: "模型清单（OpenAI v1 list 形状 object:list + data[{id,object,created,owned_by}]，每条附 kind/slot/backend，顶层附 enabled/slots）"},
	{Path: "/agent/models/", Handler: httpapi.ModelRetrieveHandler, Method: "GET", Description: "单个模型检索（OpenAI v1 retrieve：/agent/models/{id}；未知 id 回 404 model_not_found，空 id 退化成清单）"},
	{Path: "/agent/models/load", Handler: httpapi.ModelActionHandler, Method: "POST", Description: "显式加载模型（body: model）"},
	{Path: "/agent/models/unload", Handler: httpapi.ModelActionHandler, Method: "POST", Description: "显式卸载模型（body: model）"},
	{Path: "/agent/status", Handler: httpapi.StatusHandler, Method: "GET", Description: "统一推理引擎运行状态"},
	{Path: "/agent/kv/caches", Handler: httpapi.KVCachesHandler, Method: "GET", Description: "HTTP 面 KV 缓存凭据观测（句柄数 / 覆盖 token / 命中次数），POST 释放单个或全部"},
	{Path: "/agent/audio/transcriptions", Handler: httpapi.TranscriptionsHandler, Method: "POST", Description: "语音转写（OpenAI v1 multipart：file/model/response_format；也接受 JSON audio_b64/input_audio；可绑定 asr/tool 模型）"},
	{Path: "/agent/tools/prior-routing", Handler: httpapi.PriorHandler, Method: "POST", Description: "工具模型统一入口（JSON 信封 {type,input,params,options}，显式 type 限定 asr/embed/reverse/spleeter；无自动路由、无抽象摘要、无 Engram；响应统一信封 {ok,type,requested_type,route,result,error,elapsed_ms}）"},
	{Path: "/agent/audio/alignments", Handler: httpapi.AlignmentsHandler, Method: "POST", Description: "歌词强制对齐（JSON：audio_b64/text；返回逐字时间戳与按行聚合，WAV 由原生层重采样到 16kHz）"},
	{Path: "/agent/audio/separations", Handler: httpapi.SeparationsHandler, Method: "POST", Description: "人声分离（JSON：audio_b64/name；返回 16kHz 人声 WAV 的 /file/read URL）"},
	{Path: "/agent/images/generations", Handler: httpapi.ImagesHandler, Method: "POST", Description: "图像生成（OpenAI images 兼容，扩展 model/negative_prompt/steps/cfg_scale/seed/init_image/strength；init_image 传原始 base64 PNG/JPEG）"},
	{Path: "/agent/videos/generations", Handler: httpapi.ImagesHandler, Method: "POST", Description: "音视频生成（OpenAI 风格响应；扩展 model/prompt/negative_prompt/width/height/frames/fps/steps/seed/init_image/end_image/ref_images/ref_audios/hires/scheduler/response_format）"},
	{Path: "/agent/images/upscales", Handler: httpapi.ImageUpscalesHandler, Method: "POST", Description: "图像超分放大（JSON：model/image 或 init_image；使用模型配置的 ESRGAN 放大链，返回文件 URL、输出尺寸与耗时）"},
	{Path: "/agent/music/generations", Handler: httpapi.MusicHandler, Method: "POST", Description: "整曲生成（JSON：model/caption/lyrics/duration/steps/seed 等；产物写入 multimedia/generated 并返回可播放 URL）"},
	// /agent/* 的兜底 404：静态前端挂在 "/" 上，不显式兜住这里，客户端打错路径会拿到 HTML。
	{Path: "/agent/", Handler: httpapi.APINotFoundHandler, Method: "GET", Description: "未知的 /agent/* 路径（JSON 404：error.type=invalid_request_error，code=unknown_url）"},

	// ==================== 语音播报（Broadcaster 统一链路） ====================
	{Path: "/broadcaster/synthesize", Handler: broadcaster.SynthesizeHandler, Method: "POST", Description: "语音合成统一入口（engine 参数选引擎 Qwen/QwenDesign/OmniVoice；参考音频可用 ref_audio_data 内联 base64 直接注入引擎，相同内容按哈希缓存）"},
	{Path: "/broadcaster/status", Handler: broadcaster.StatusHandler, Method: "GET", Description: "播报引擎槽位观测（在位引擎/状态机/切换次数；零副作用）"},
	{Path: "/broadcaster/activate", Handler: broadcaster.ActivateHandler, Method: "POST", Description: "显式激活播报引擎（预加载/切换槽位，body: engine）"},
	{Path: "/broadcaster/release", Handler: broadcaster.ReleaseHandler, Method: "POST", Description: "显式卸载在位播报引擎（幂等）"},
	{Path: "/broadcaster/capabilities", Handler: broadcaster.CapabilitiesHandler, Method: "GET", Description: "播报引擎能力矩阵（各引擎参数支持范围与专属端点声明）"},
	{Path: "/broadcaster/omnivoice/languages", Handler: broadcaster.OmniVoiceLanguagesHandler, Method: "GET", Description: "OmniVoice 支持的语言列表（自动激活 OmniVoice 槽位）"},
}
