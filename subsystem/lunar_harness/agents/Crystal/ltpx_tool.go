package Crystal

// ltpx_tool.go use_the_program 扩展应用工具：LTPX 调用的唯一收口点。
//
// 声明在启动装配阶段一次性固定：枚举值来自当时的 LTPX 应用清单，
// 之后包增删不再改变工具声明，保证同一智能体的提示词与工具 Schema 稳定、
// 引擎 KV 前缀快照可持续命中。执行仅经 protocol/ltpx 进程内协调层，
// 不依赖任何链包。月华不再直接持有这条调用路径。

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
	"LunarSubsystem/LunarHarness/protocol/ltpx"
	"LunarSubsystem/LunarHarness/protocol/toolreg"
)

// programRef 可调用应用（名称 + 能力描述）
type programRef struct {
	Name        string
	Description string
}

var (
	// programMu 保护应用清单缓存
	programMu sync.RWMutex
	// programOnce 保证应用清单只在启动时加载一次：之后包增删不再影响工具声明
	programOnce sync.Once
	// programTools 可调用应用清单
	programTools []programRef
	// programLoggedNames 上次打日志的应用名清单
	programLoggedNames []string
)

// FreezePrograms 在启动装配阶段固定扩展应用清单。
//
// 工具声明与 type 枚举由此刻的清单决定，运行期间不再重新扫描包目录；
// 新增或卸载扩展包需要重启后才会反映到工具列表，换取稳定的 KV 前缀缓存。
func FreezePrograms() {
	programOnce.Do(func() {
		if !syncLTPXPrograms() {
			logger.Warn(Module, "LTPX 工具链未就绪，扩展应用清单按空清单固定（重启后生效）")
		}
	})
}

// syncLTPXPrograms 读取进程内工具链并写入应用清单缓存；返回是否同步成功。
func syncLTPXPrograms() bool {
	broker := ltpx.GetBroker()
	if broker == nil {
		return false
	}
	status := broker.Status()
	if status.Tool == nil || status.Tool.Name == "" {
		return false
	}
	tools := make([]programRef, 0, len(status.Tools))
	names := make([]string, 0, len(status.Tools))
	for _, item := range status.Tools {
		if item.Name == "" {
			continue
		}
		tools = append(tools, programRef{Name: item.Name, Description: item.Description})
		names = append(names, item.Name)
	}
	programMu.Lock()
	programTools = tools
	if len(names) > 0 && !equalStrings(names, programLoggedNames) {
		programLoggedNames = names
		logger.Info(Module, "已同步 LTPX 工具: \n%s", strings.Join(names, "\n"))
	}
	programMu.Unlock()
	return true
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// programNames 取当前应用名清单。
func programNames() []string {
	programMu.RLock()
	defer programMu.RUnlock()
	names := make([]string, 0, len(programTools))
	for _, item := range programTools {
		names = append(names, item.Name)
	}
	return names
}

// programSchemas 读取扩展应用聚合工具声明（启动时固定的枚举）。
func programSchemas() []toolreg.Schema {
	FreezePrograms()
	names := programNames()
	branchDesc := "要使用的扩展应用名，只能取枚举值；只填本项表示打开该应用"
	if len(names) == 0 {
		branchDesc = "要使用的扩展应用名（当前没有可用应用）"
	}
	return []toolreg.Schema{{
		Name:        ToolUseTheProgram,
		Description: "调用星月智能的扩展应用：先按需查 details，再执行具体任务。",
		Parameters: agentdispatch.Schema(
			branchDesc,
			names,
			"打开应用后交给它执行的具体任务；只打开应用时省略",
			"该扩展应用需要的目标句柄（如 @D.012、@I.007）。",
		),
	}}
}

// queryProgramDetails 按应用名返回职能范围描述（名称取自启动时固定的清单）。
func queryProgramDetails(name string) (string, bool) {
	programMu.RLock()
	var found *programRef
	for i := range programTools {
		if programTools[i].Name == name {
			found = &programRef{Name: programTools[i].Name, Description: programTools[i].Description}
			break
		}
	}
	programMu.RUnlock()
	if found == nil {
		return "未找到应用 " + name + "；当前可用应用：" + strings.Join(programNames(), "、") + "。", false
	}
	description := found.Description
	if description == "" {
		description = "（该应用未提供说明）"
	}
	return "【" + found.Name + "】" + description + "\n\n用法：只打开该应用传 type=" + found.Name + "；要它执行任务再填 instruction。", true
}

// ProgramListText 返回当前可用扩展应用及职能说明（启动时固定的清单）。
func ProgramListText() string {
	FreezePrograms()
	programMu.RLock()
	defer programMu.RUnlock()
	if len(programTools) == 0 {
		return "当前没有可用的扩展应用。"
	}
	lines := make([]string, 0, len(programTools)+1)
	lines = append(lines, "可用扩展应用：")
	for _, item := range programTools {
		description := item.Description
		if description == "" {
			description = "（未提供说明）"
		}
		lines = append(lines, "- "+item.Name+"："+description)
	}
	return strings.Join(lines, "\n")
}

// callLTPXProgram 进程内调用工具并返回文本结果。
func callLTPXProgram(toolName, argumentsJSON string) (string, error) {
	broker := ltpx.GetBroker()
	if broker == nil {
		return "", &ltpxUnavailableError{tool: toolName}
	}
	var args map[string]any
	if strings.TrimSpace(argumentsJSON) != "" && argumentsJSON != "{}" {
		if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
			args = nil
		}
	}
	if args == nil {
		args = map[string]any{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), programCallTimeout)
	defer cancel()
	result, err := broker.Call(ctx, toolName, args)
	if err != nil {
		return "", err
	}
	if !result.Success {
		detail := strings.TrimSpace(result.Text)
		switch {
		case result.Error != "" && detail != "":
			return "", &ltpxToolError{message: "工具 " + toolName + " 执行失败: " + result.Error + "；已完成部分：" + detail}
		case result.Error != "":
			return "", &ltpxToolError{message: "工具 " + toolName + " 执行失败: " + result.Error}
		case detail != "":
			return "", &ltpxToolError{message: "工具 " + toolName + " 未成功完成；已完成部分：" + detail}
		default:
			return "", &ltpxToolError{message: "工具 " + toolName + " 执行失败"}
		}
	}
	if strings.TrimSpace(result.Text) == "" {
		return "工具 " + toolName + " 已执行完成（无文本结果）", nil
	}
	return result.Text, nil
}

type ltpxUnavailableError struct{ tool string }

func (err *ltpxUnavailableError) Error() string {
	return "LTPX 协调层未就绪，无法调用工具 " + err.tool
}

type ltpxToolError struct{ message string }

func (err *ltpxToolError) Error() string { return err.message }

// executeUseTheProgram use_the_program 工具处理函数。
// 输入严格使用统一原语 {type, instruction, handle, details}，输出统一为 {result, handle, error}。
func executeUseTheProgram(args map[string]any) agentdispatch.Result {
	call, err := agentdispatch.Parse(args)
	if err != nil {
		return agentdispatch.Failure(err.Error(), nil)
	}
	FreezePrograms()
	available := programNames()
	if !containsProgramName(available, call.Type) {
		names := strings.Join(available, "、")
		if names == "" {
			names = "无"
		}
		return agentdispatch.Failure("type 只能取以下应用名："+names, nil)
	}
	if call.Details {
		text, found := queryProgramDetails(call.Type)
		if !found {
			return agentdispatch.Failure(text, nil)
		}
		return agentdispatch.Success(text, nil)
	}
	argsJSON := safeJSON(map[string]any{
		"type":        call.Type,
		"instruction": call.Instruction,
		"handle":      call.Handle,
	}, "{}")
	// 扩展应用内部可能有多轮页面侧推理：直接同步等待其返回（含失败）。
	// 引擎直驱不受 Tick 约束，这里不再需要特许运行。
	text, err := callLTPXProgram(ToolUseTheProgram, argsJSON)
	if err != nil {
		return agentdispatch.Failure("【工具调用失败】"+err.Error(), call.Handle)
	}
	return agentdispatch.Success(text, call.Handle)
}

// containsProgramName 判断应用名是否在当前清单中（与枚举同源，避免大小写误判）。
func containsProgramName(names []string, target string) bool {
	for _, name := range names {
		if name == target {
			return true
		}
	}
	return false
}

// safeJSON 序列化参数；失败时回退到 fallback。
func safeJSON(value any, fallback string) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return fallback
	}
	return string(raw)
}
