package plugin

import (
	"github.com/dop251/goja"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/storage"
)

// PlatformInjector 注入 yara.platform API，让插件可以发送平台级命令
type PlatformInjector struct {
	ctx *InjectorContext
}

func NewPlatformInjector(ctx *InjectorContext) *PlatformInjector {
	return &PlatformInjector{ctx: ctx}
}

func (pi *PlatformInjector) APIName() string { return "platform" }

func (pi *PlatformInjector) Inject() error {
	if !pi.ctx.manifest.HasPermission("platform.command") {
		return nil
	}

	platformAPI := map[string]any{
		"sendCommand": pi.createSendCommand(),
		"getName":     pi.createGetName(),
		"getGroupId":  pi.createGetGroupId(),
		"lookupUser":  pi.createLookupUser(),
	}

	pi.ctx.mergeIntoYara("platform", platformAPI)
	return nil
}

func (pi *PlatformInjector) createSendCommand() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			panic(pi.ctx.sandbox.Runtime().NewTypeError("platform.sendCommand(commandName, args) requires 2 arguments"))
		}
		commandName := call.Arguments[0].String()
		argsRaw := call.Arguments[1].Export()
		args, ok := argsRaw.(map[string]any)
		if !ok {
			panic(pi.ctx.sandbox.Runtime().NewTypeError("platform.sendCommand: args must be an object"))
		}

		driver := platform.DefaultPlatformDriver
		if driver == nil {
			logger.Sugar.Warnw("[Plugin] platform.sendCommand: 平台驱动不可用", "id", pi.ctx.pluginID)
			return pi.ctx.sandbox.Runtime().ToValue(map[string]any{
				"success": false,
				"error":   "平台驱动不可用",
			})
		}

		err := driver.SendCommand(commandName, args)
		if err != nil {
			logger.Sugar.Warnw("[Plugin] platform.sendCommand failed", "id", pi.ctx.pluginID, "command", commandName, "error", err)
			return pi.ctx.sandbox.Runtime().ToValue(map[string]any{
				"success": false,
				"error":   err.Error(),
			})
		}

		return pi.ctx.sandbox.Runtime().ToValue(map[string]any{
			"success": true,
		})
	}
}

func (pi *PlatformInjector) createGetName() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if platform.DefaultPlatformDriver != nil {
			return pi.ctx.sandbox.Runtime().ToValue(platform.DefaultPlatformDriver.Name())
		}
		return pi.ctx.sandbox.Runtime().ToValue("unknown")
	}
}

func (pi *PlatformInjector) createGetGroupId() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		// 从当前会话上下文获取群组ID
		session := pi.ctx.GetSession()
		if session != nil {
			return pi.ctx.sandbox.Runtime().ToValue(session.GroupID)
		}
		return pi.ctx.sandbox.Runtime().ToValue("")
	}
}

func (pi *PlatformInjector) createLookupUser() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			panic(pi.ctx.sandbox.Runtime().NewTypeError("platform.lookupUser(groupId, displayName) requires 2 arguments"))
		}
		groupID := call.Arguments[0].String()
		displayName := call.Arguments[1].String()

		// 优先从数据库查（user_info 表，每条消息自动维护）
		platName := "qq"
		if platform.DefaultPlatformDriver != nil {
			platName = platform.DefaultPlatformDriver.Name()
		}
		userID := storage.LookupUserByName(platName, displayName)
		if userID != "" {
			return pi.ctx.sandbox.Runtime().ToValue(userID)
		}

		// 数据库未命中，回退到内存缓存（桥接适配器推送的成员列表）
		userID = platform.LookupUser(groupID, displayName)
		if userID == "" {
			return pi.ctx.sandbox.Runtime().ToValue(nil)
		}
		return pi.ctx.sandbox.Runtime().ToValue(userID)
	}
}
