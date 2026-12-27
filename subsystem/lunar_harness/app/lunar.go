package app

import (
	"mime"
	"net/http"
	"os"
	"path/filepath"

	"LunarSubsystem/LunarHarness/agents/DialogueBridging"
	"LunarSubsystem/LunarHarness/chain/persona"
	"LunarSubsystem/LunarHarness/clients"
	"LunarSubsystem/LunarHarness/clients/napcat"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/mediaobject"
	image "LunarSubsystem/LunarHarness/engine/multimodal"
	"LunarSubsystem/LunarHarness/engine/runmode"
)

// assembleLunar 装配月华人格局的生产者部分：模型代理与 QQ 桥接。
// TTS 引擎由统一播报链路 selenode_runtime/broadcaster 单载槽位管理
// （首次合成请求时加载，5 分钟无调用自动卸载）。
// 月华的人格回合（200ms Tick）属消费层，由 startLunarPersona 在装配末段启动；
// 页面注入型 JavaScript 智能体不在此运行，由 server/ltpxhost 经 go:embed 单独下发。
func assembleLunar() error {
	// ==== MIME 类型映射 ====
	for ext, mimeType := range config.MimeMap {
		mime.AddExtensionType(ext, mimeType)
	}

	// ==== 本地数据目录 ====
	if err := os.MkdirAll(config.LocalDir, 0755); err != nil {
		return err
	}

	// ==== 推理后端：统一推理引擎（进程内） ====
	if err := assembleInfer(); err != nil {
		return err
	}

	// ==== 扩散生成任务协处理器 ====
	// Painter 与音乐 MV 分镜的出图请求都经 multimodal.TaskQueue 串行处理；
	// 没有消费者时任务只会进入缓冲而永不执行，调用方一直等待且 TUI 收不到采样进度。
	image.StartTaskProcessor()

	// ==== QQ 桥接适配器 ====
	initNapcatBridge()

	return nil
}

// startLunarPersona 启动月华的 Go 原生智能体（200ms Tick 驱动的人格回合）。
// 该循环一经启动即可能消费生活事件等任务，故必须排在全部服务层与琉璃消费层之后启动。
func startLunarPersona() error {
	return persona.Start()
}

// shutdownLunar 关闭月华人格局持有的资源
func shutdownLunar() {
	persona.Stop()
	DialogueBridging.StopBridge()
	stopSelenode()
}

// hostStaticRoot 月华主控端的静态资源根（clients/host 子树）。
func hostStaticRoot() http.FileSystem {
	return clients.HostFS()
}

// initNapcatBridge 初始化 QQ 桥接适配器并注册消息回调
func initNapcatBridge() {
	exePath, err := os.Executable()
	if err != nil {
		logger.Error("LunarHarness", "获取可执行文件路径失败: %v", err)
		return
	}
	exeDir := filepath.Dir(exePath)
	// QQ 桥接配置唯一来源是专用 config/napcat.yaml
	configPath := filepath.Join(exeDir, config.LocalDir, "config", "napcat.yaml")

	if err := DialogueBridging.LoadBridgingConfig(configPath); err != nil {
		logger.Error("LunarHarness", "加载桥接配置失败: %v", err)
		return
	}

	// NapCat 传输客户端由装配层构造并注入：端点与 token 来自桥接配置，
	// 连接状态、重连与业务语义仍归 DialogueBridging。
	endpoint, token := DialogueBridging.BridgingEndpoint()
	napcat.SetDefault(napcat.New(napcat.Config{Endpoint: endpoint, Token: token}))

	// QQ 消息（OpenAI 格式）按到达顺序推送到智能体统一未读队列
	DialogueBridging.SendMessageToAgent = func(messages []map[string]any) {
		if runmode.PureServerMode() {
			return
		}
		for _, msg := range messages {
			persona.EnqueueMessage(persona.PostMessage{
				Role:    "user",
				Content: msg["content"],
				Source:  "qq",
			})
		}
	}

	// 音频多模态对象按到达顺序写入统一未读队列
	DialogueBridging.SendAudioToAgent = func(objects []mediaobject.Object) {
		if runmode.PureServerMode() {
			return
		}
		for _, object := range objects {
			persona.EnqueueAudioObject(object, "qq")
		}
	}

	// 启动桥接连接（内部阻塞读取 WebSocket 消息，必须放到独立 goroutine）
	go DialogueBridging.StartBridgeScanner()
}
