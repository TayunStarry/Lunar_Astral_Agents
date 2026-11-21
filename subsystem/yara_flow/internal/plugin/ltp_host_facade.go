package plugin

// ==== LTP9 宿主桥接（供 cmd/agent 初始化时调用） ====
// 这些是 internal/plugin 宿主 facade 对 LTP9 引擎的配置入口：
//   - SetLTPDeveloperMode：按 goja.developer_mode 决定权限密钥校验是否跳过（默认 false → 启用 permissions.key 校验）。
//   - InjectLTPModelPool：优先把主程序模型池（internal/llm）注入 LTP9 engine.llm；
//     检测到主程序模型池可用则注入（优先用我们自己的），否则不注入（LTP9 回退自带池/默认单模型路径）——仅在启动时检测一次。

import (
	"encoding/base64"
	"fmt"
	"strings"

	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/plugin/ltp9"
	"YaraFlow/internal/storage"
)

// SetLTPDeveloperMode 设置 LTP9 引擎的开发模式。
// 参数 on 默认 false：跳过权限密钥校验并授予全部 allow-* 权限；false 则启用 permissions.key 代码哈希校验。
func SetLTPDeveloperMode(on bool) {
	ltp9.SetDeveloperMode(on)
	logger.Sugar.Infow("[Plugin] LTP9 开发模式", "developer_mode", on)
}

// InjectLTPModelPool 把主程序模型池注入 LTP9 engine.llm（优先我们自己的，没有再回退）。
// 仅检测主程序 replyer 任务是否有可用模型配置；可用则注入主程序模型池调用，不可用则不注入由 LTP9 回退。
func InjectLTPModelPool() {
	if !mainModelPoolAvailable() {
		logger.Sugar.Info("[Plugin] 主程序模型池不可用，跳过注入，LTP9 engine.llm 使用自带池/默认单模型回退")
		return
	}
	ltp9.SetModelInvoker(ltpModelChat)
	ltp9.SetEmbedInvoker(ltpEmbed)
	ltp9.SetVisionInvoker(ltpVisionDescribe)
	logger.Sugar.Info("[Plugin] 已把主程序模型池注入 LTP9 engine.llm")
}

// mainModelPoolAvailable 检测主程序模型池是否可用（replyer 任务能取到模型配置即视为可用）。
func mainModelPoolAvailable() bool {
	_, provider, err := llm.GetModelConfig("replyer")
	if err != nil || provider == nil {
		return false
	}
	return true
}

// ltpModelChat engine.llm.chat 的主程序模型池实现。
// 优先顺序（与插件系统找模型的策略一致，未命中再回退）：
//  1. opts 自带模型配置（baseUrl + apiKey + model）→ 用 llm.NewOpenAIProvider 直连；
//  2. opts.taskType（replyer/planner/tool_use/vlm/voice）→ 主程序 NewRandomModelProvider + 选择策略；
//  3. 都不可用 → 返回错误，由 LTP9 引擎回退自带池/默认单模型路径。
func ltpModelChat(messages []any, opts map[string]any) (any, error) {
	chatMessages := chatMessagesFromList(messages)
	if len(chatMessages) == 0 {
		return map[string]any{"success": false, "error": "缺少 messages"}, nil
	}

	// 1) 插件显式指定模型配置：直连该后端（等价 yara.model.chatWithConfig）
	if opts != nil {
		baseURL, _ := opts["baseUrl"].(string)
		apiKey, _ := opts["apiKey"].(string)
		model, _ := opts["model"].(string)
		if baseURL != "" && model != "" {
			cfg := llm.ProviderConfig{
				BaseURL:      baseURL,
				APIKey:       apiKey,
				Model:        model,
				ModelName:    model,
				ProviderName: "插件自定义",
				TaskType:     "plugin",
				Temperature:  float32(0.7),
				Timeout:      120,
				MaxRetries:   2,
			}
			if t, ok := opts["temperature"].(float64); ok && t != 0 {
				cfg.Temperature = float32(t)
			}
			if to, ok := opts["timeout"].(float64); ok && to > 0 {
				cfg.Timeout = int(to)
			}
			resp, err := llm.NewOpenAIProvider(cfg).Chat(chatMessages)
			if err != nil {
				return map[string]any{"success": false, "error": err.Error()}, nil
			}
			return map[string]any{"success": true, "text": resp}, nil
		}
	}

	// 2) 按任务类型走主程序模型池
	taskType := "replyer"
	if tt, ok := opts["taskType"].(string); ok && tt != "" {
		taskType = tt
	}
	provider := llm.NewRandomModelProvider(taskType)
	resp, err := provider.Chat(chatMessages)
	if err != nil {
		return map[string]any{"success": false, "error": err.Error()}, nil
	}
	return map[string]any{"success": true, "text": resp}, nil
}

// ltpEmbed engine.llm.embed 的主程序实现：用 replyer 任务的模型配置走 OpenAI 兼容 embeddings。
func ltpEmbed(input any, opts map[string]any) (any, error) {
	texts := []string{}
	switch v := input.(type) {
	case string:
		texts = append(texts, v)
	case []any:
		for _, s := range v {
			if st, ok := s.(string); ok && st != "" {
				texts = append(texts, st)
			}
		}
	}
	if len(texts) == 0 && opts != nil {
		if t, ok := opts["text"].(string); ok && t != "" {
			texts = []string{t}
		}
	}
	if len(texts) == 0 {
		return map[string]any{"success": false, "error": "缺少待嵌入文本"}, nil
	}
	modelConfig, provider, err := llm.GetModelConfig("replyer")
	if err != nil || provider == nil {
		return map[string]any{"success": false, "error": "embedding 模型配置不可用"}, nil
	}
	embedModel := modelConfig.ModelIdentifier
	if embedModel == "" {
		embedModel = provider.Name
	}
	embeddings, err := callEmbeddingAPI(provider.BaseURL, provider.APIKey, embedModel, texts, modelConfig.Name, provider.Name)
	if err != nil {
		return map[string]any{"success": false, "error": err.Error()}, nil
	}
	if len(embeddings) == 1 {
		return map[string]any{"success": true, "embedding": embeddings[0]}, nil
	}
	return map[string]any{"success": true, "embeddings": embeddings}, nil
}

// ltpVisionDescribe engine.llm.vision 的主程序识图模型池实现。
// 走 vlm 任务池（默认 "vlm"），支持单图与多图；图片为 base64（可带 data URI 前缀），
// 体积/分辨率超限时由视觉模型 provider 自动压缩。
func ltpVisionDescribe(images []string, prompt, taskType string) (any, error) {
	if len(images) == 0 {
		return map[string]any{"success": false, "error": "缺少图片"}, nil
	}
	if strings.TrimSpace(prompt) == "" {
		return map[string]any{"success": false, "error": "缺少识图提示词"}, nil
	}
	const maxVisionImages = 6
	if len(images) > maxVisionImages {
		return map[string]any{"success": false, "error": fmt.Sprintf("一次最多分析 %d 张图片，收到 %d 张", maxVisionImages, len(images))}, nil
	}
	if taskType == "" {
		taskType = "vlm"
	}
	decoded := make([][]byte, 0, len(images))
	for i, raw := range images {
		dataURI := strings.TrimSpace(raw)
		if strings.HasPrefix(dataURI, "data:") {
			if idx := strings.Index(dataURI, ","); idx >= 0 {
				dataURI = dataURI[idx+1:]
			}
		}
		data, err := base64.StdEncoding.DecodeString(dataURI)
		if err != nil || len(data) == 0 {
			return map[string]any{"success": false, "error": fmt.Sprintf("第 %d 张图片 base64 解析失败", i+1)}, nil
		}
		decoded = append(decoded, data)
	}
	provider := llm.NewRandomVisionProvider(taskType)
	var text string
	var err error
	if len(decoded) == 1 {
		text, err = provider.DescribeImage(decoded[0], prompt)
	} else {
		text, err = provider.AnalyzeImagesWithPrompt(decoded, prompt)
	}
	if err != nil {
		logger.Sugar.Warnw("[Plugin] 插件识图失败", "task", taskType, "images", len(decoded), "error", err)
		return map[string]any{"success": false, "error": err.Error()}, nil
	}
	return map[string]any{"success": true, "text": text}, nil
}

// ==== 平台能力解析器（engine.platform） ====

// InjectLTPPlatformResolver 把主程序平台驱动接入 LTP9 engine.platform（getName/lookupUser/sendCommand）。
// 供 qingyan 等插件的禁言/撤回（sendCommand）与昵称反查（lookupUser）生效。
func InjectLTPPlatformResolver() {
	ltp9.SetPlatformResolver(ltpPlatformResolver)
	logger.Sugar.Info("[Plugin] 已把主程序平台驱动注入 LTP9 engine.platform")
}

// ltpPlatformResolver engine.platform.* 的真实实现：
//   - getName：返回平台驱动名；未接入回退 "qq"。
//   - getGroupId：LTP9 中群号由命令/工具 context 提供，此处无会话上下文，返回空。
//   - lookupUser：优先查 user_info 表（storage），回退内存成员缓存（platform.LookupUser）。
//   - sendCommand：分发到平台驱动 SendCommand（GROUP_BAN = group_id/qq_id/duration；DELETE_MSG = group_id/message_id）。
func ltpPlatformResolver(method string, args map[string]any) (any, error) {
	switch method {
	case "getName":
		if platform.DefaultPlatformDriver != nil {
			return platform.DefaultPlatformDriver.Name(), nil
		}
		return "qq", nil
	case "getGroupId":
		return "", nil
	case "lookupUser":
		groupID, _ := args["groupId"].(string)
		name, _ := args["name"].(string)
		platName := "qq"
		if platform.DefaultPlatformDriver != nil {
			platName = platform.DefaultPlatformDriver.Name()
		}
		if userID := storage.LookupUserByName(platName, name); userID != "" {
			return userID, nil
		}
		if userID := platform.LookupUser(groupID, name); userID != "" {
			return userID, nil
		}
		return nil, nil
	case "sendCommand":
		command, _ := args["command"].(string)
		cmdArgs, _ := args["args"].(map[string]any)
		if platform.DefaultPlatformDriver == nil {
			return map[string]any{"success": false, "error": "平台驱动不可用"}, nil
		}
		if err := platform.DefaultPlatformDriver.SendCommand(command, cmdArgs); err != nil {
			return map[string]any{"success": false, "error": err.Error()}, nil
		}
		return map[string]any{"success": true}, nil
	}
	return nil, fmt.Errorf("未知平台方法 %s", method)
}

// ==== 消息管线事件桥接（chat.receive.* → ltp9.Emit） ====

// BridgeMessageEvent 把主程序消息管线关键节点转发到 LTP9 事件总线。
// 插件订阅 chat.receive.before_process / after_process 并返回 { cancel:true } 即可拦截该条消息。
// 返回 canceled 表示是否有插件撤回事件；modified 为插件经 { modifiedData } 改写后的负载；
// logSuffix 为插件经 { return: { logSuffix: "..." } } 回传的日志后缀（如沉默插件的 "(窥屏ing)" 标记）。
func BridgeMessageEvent(topic string, payload map[string]any) (canceled bool, modified map[string]any, logSuffix string) {
	if ltp9.Engine == nil {
		return false, nil, ""
	}
	res := ltp9.Emit(topic, payload, "")
	if res.Summary.Canceled {
		return true, nil, ""
	}
	if res.Returned {
		if m, ok := res.Return.(map[string]any); ok {
			if s, ok2 := m["logSuffix"].(string); ok2 {
				logSuffix = s
			}
		}
	}
	if res.Modified && res.Data != nil {
		if m, ok := res.Data.(map[string]any); ok {
			return false, m, logSuffix
		}
	}
	return false, nil, logSuffix
}
