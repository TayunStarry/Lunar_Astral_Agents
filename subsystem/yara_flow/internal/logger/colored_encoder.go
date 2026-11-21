package logger

import (
	"strings"

	"go.uber.org/zap"
	"go.uber.org/zap/buffer"
	"go.uber.org/zap/zapcore"
)

const (
	ansiReset = "\033[0m"
	ansiDim   = "\033[2m"

	ansiFgRed    = "\033[31m"
	ansiFgGreen  = "\033[32m"
	ansiFgYellow = "\033[33m"
	ansiFgBlue   = "\033[34m"
	ansiFgCyan   = "\033[36m"
	ansiFgWhite  = "\033[37m"

	ansi256Orange   = "\033[38;5;208m"
	ansi256SkyBlue  = "\033[38;5;117m"
	ansi256Lime     = "\033[38;5;118m"
	ansi256Teal     = "\033[38;5;37m"
	ansi256Coral    = "\033[38;5;204m"
	ansi256Lavender = "\033[38;5;183m"
	ansi256Mint     = "\033[38;5;121m"
	ansi256Peach    = "\033[38;5;215m"
	ansi256Slate    = "\033[38;5;111m"
	ansi256Gold     = "\033[38;5;220m"
)

// 模块颜色 — 整行着色，不同模块一眼区分
var moduleColors = map[string]string{
	"消息":    ansi256SkyBlue,
	"决策":    ansiFgGreen,
	"回复":    ansi256Orange,
	"触发":    ansi256Teal,
	"发出":    ansiFgBlue,
	"LLM":   ansiFgYellow,
	"插件":    ansi256Coral,
	"工具":    ansiFgCyan,
	"记忆":    ansi256Mint,
	"黑话":    ansi256Gold,
	"规则":    ansi256Lavender,
	"表情":    ansi256Peach,
	"WebUI": ansi256Slate,
}

var moduleAliases = map[string]string{
	// 消息
	"[消息]": "消息",
	// 决策
	"[决策]":   "决策",
	"[规划器]":  "决策",
	"[多轮推理]": "决策",
	// 回复
	"[回复]":             "回复",
	"[生成]":             "回复",
	"[ReplyGenerator]": "回复",
	// 触发
	"[触发]": "触发",
	"[节奏]": "触发",
	// 发出
	"[发出]":   "发出",
	"[消息发送]": "发出",
	// LLM
	"[LLM]": "LLM",
	// 插件
	"[Plugin]":    "插件",
	"[Extension]": "插件",
	// 工具
	"[内置工具]": "工具",
	"[网页搜索]": "工具",
	"[下载]":   "工具",
	"[迅雷]":   "工具",
	// 记忆
	"[记忆]":                   "记忆",
	"[记忆系统]":                 "记忆",
	"[记忆清理]":                 "记忆",
	"[PeriodicMemoryWriter]": "记忆",
	// 其他
	"[预处理]":                 "预处理",
	"[备忘录]":                 "备忘录",
	"[图谱]":                  "图谱",
	"[画像同步]":                "画像",
	"[PersonFactWriter]":    "画像",
	"[黑话]":                  "黑话",
	"[规则引擎]":                "规则",
	"[规则]":                  "规则",
	"[GroupProcessor]":      "群处理",
	"[表情包]":                 "表情",
	"[表情]":                  "表情",
	"[WebUI]":               "WebUI",
	"[事件总线]":                "事件总线",
	"[配置]":                  "配置",
	"[追踪]":                  "追踪",
	"[PersonProfileSyncer]": "画像",
}

// coloredEncoder 自定义控制台编码器：整行着色 + 模块名提取。
// 注意：zap 的 ioCore.Write 不会为 Encoder 加锁（只锁输出写入器），
// 而 *zap.Logger 允许并发使用，因此 EncodeEntry 必须无共享可变状态，
// 每次调用都写入独立的池化缓冲区。
type coloredEncoder struct {
	zapcore.Encoder
}

func newColoredEncoder() zapcore.Encoder {
	encCfg := zap.NewDevelopmentEncoderConfig()
	encCfg.TimeKey = ""
	encCfg.LevelKey = ""
	encCfg.NameKey = ""
	encCfg.CallerKey = ""
	encCfg.MessageKey = ""
	encCfg.StacktraceKey = ""
	return &coloredEncoder{
		Encoder: zapcore.NewConsoleEncoder(encCfg),
	}
}

func (e *coloredEncoder) Clone() zapcore.Encoder {
	return &coloredEncoder{
		Encoder: e.Encoder.Clone(),
	}
}

func (e *coloredEncoder) EncodeEntry(ent zapcore.Entry, fields []zapcore.Field) (*buffer.Buffer, error) {
	// 直接写入本次调用独占的池化缓冲区（每次 Get 都拿到互不共享的 Buffer），
	// 避免多个 goroutine 并发写同一个 strings.Builder 导致切片头损坏 / panic。
	b := bufPool.Get()

	_, alias := resolveModule(ent.Message)
	moduleColor, hasColor := moduleColors[alias]

	// 整行着色：选模块色或默认色
	lineColor := ansiReset
	if hasColor {
		lineColor = moduleColor
	} else if ent.Level == zapcore.WarnLevel {
		lineColor = ansiFgYellow
	} else if ent.Level >= zapcore.ErrorLevel {
		lineColor = ansiFgRed
	}

	b.WriteString(lineColor)

	// 时间戳
	ts := ent.Time.Format("01-02 15:04:05")
	b.WriteString(ts)
	b.WriteString(" ")

	// 模块名
	if alias != "" {
		b.WriteString("[")
		b.WriteString(alias)
		b.WriteString("] ")
	}

	// 消息内容（去掉模块前缀）
	msg := ent.Message
	if module, _ := resolveModule(ent.Message); module != "" {
		msg = strings.TrimSpace(strings.TrimPrefix(ent.Message, module))
	}
	b.WriteString(msg)

	// 结构化字段：仅 DEBUG 级别显示详细字段，WARN/ERROR 加粗高亮
	if len(fields) > 0 && ent.Level == zapcore.DebugLevel {
		innerBuf, err := e.Encoder.EncodeEntry(zapcore.Entry{Message: ""}, fields)
		if err == nil && innerBuf.Len() > 0 {
			fieldStr := strings.TrimSpace(innerBuf.String())
			if fieldStr != "" {
				b.WriteString("  ")
				b.WriteString(fieldStr)
			}
			innerBuf.Free()
		}
	} else if len(fields) > 0 && ent.Level >= zapcore.WarnLevel {
		innerBuf, err := e.Encoder.EncodeEntry(zapcore.Entry{Message: ""}, fields)
		if err == nil && innerBuf.Len() > 0 {
			fieldStr := strings.TrimSpace(innerBuf.String())
			if fieldStr != "" {
				b.WriteString("  ")
				b.WriteString(ansiDim)
				b.WriteString(fieldStr)
				b.WriteString(ansiReset)
				b.WriteString(lineColor)
			}
			innerBuf.Free()
		}
	}

	b.WriteString(ansiReset)
	b.WriteString("\n")

	return b, nil
}

var bufPool = buffer.NewPool()

func resolveModule(msg string) (tag string, alias string) {
	if !strings.HasPrefix(msg, "[") {
		return "", ""
	}
	end := strings.Index(msg, "]")
	if end < 0 {
		return "", ""
	}
	tag = msg[:end+1]
	if a, ok := moduleAliases[tag]; ok {
		return tag, a
	}
	inner := tag[1 : len(tag)-1]
	return tag, inner
}
