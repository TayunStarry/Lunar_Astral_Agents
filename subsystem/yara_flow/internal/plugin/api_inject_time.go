package plugin

import (
	"fmt"
	"time"

	"github.com/dop251/goja"
)

// TimeInjector 向 JS 插件注入 yara.time 对象，提供时间格式化与计算能力
// 纯计算，无副作用，无需网络或文件权限

type TimeInjector struct {
	ctx *InjectorContext
}

func NewTimeInjector(ctx *InjectorContext) *TimeInjector {
	return &TimeInjector{ctx: ctx}
}

func (ti *TimeInjector) APIName() string { return "time" }

func (ti *TimeInjector) Inject() error {
	if !ti.ctx.manifest.HasPermission("time.use") {
		return nil
	}

	timeAPI := map[string]any{
		"now":            ti.createNow(),
		"nowMs":          ti.createNowMs(),
		"format":         ti.createFormat(),
		"formatDuration": ti.createFormatDuration(),
		"parse":          ti.createParse(),
		"sleep":          ti.createSleep(),
	}

	ti.ctx.mergeIntoYara("time", timeAPI)
	return nil
}

func (ti *TimeInjector) createNow() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		return ti.ctx.sandbox.Runtime().ToValue(time.Now().Unix())
	}
}

func (ti *TimeInjector) createNowMs() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		return ti.ctx.sandbox.Runtime().ToValue(time.Now().UnixMilli())
	}
}

func (ti *TimeInjector) createFormat() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			panic(ti.ctx.sandbox.Runtime().NewTypeError("time.format(timestamp, layout) requires 2 arguments"))
		}
		ts := call.Arguments[0].ToInteger()
		layout := call.Arguments[1].String()
		t := time.Unix(ts, 0)
		return ti.ctx.sandbox.Runtime().ToValue(t.Format(layout))
	}
}

func (ti *TimeInjector) createFormatDuration() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(ti.ctx.sandbox.Runtime().NewTypeError("time.formatDuration(seconds) requires 1 argument"))
		}
		seconds := call.Arguments[0].ToInteger()
		if seconds < 0 {
			seconds = 0
		}

		d := time.Duration(seconds) * time.Second
		days := int(d.Hours()) / 24
		hours := int(d.Hours()) % 24
		minutes := int(d.Minutes()) % 60
		secs := int(d.Seconds()) % 60

		var result string
		if days > 0 {
			result += fmt.Sprintf("%d天", days)
		}
		if hours > 0 {
			result += fmt.Sprintf("%d小时", hours)
		}
		if minutes > 0 {
			result += fmt.Sprintf("%d分钟", minutes)
		}
		if secs > 0 || result == "" {
			result += fmt.Sprintf("%d秒", secs)
		}
		return ti.ctx.sandbox.Runtime().ToValue(result)
	}
}

func (ti *TimeInjector) createParse() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			panic(ti.ctx.sandbox.Runtime().NewTypeError("time.parse(str, layout) requires 2 arguments"))
		}
		str := call.Arguments[0].String()
		layout := call.Arguments[1].String()
		t, err := time.Parse(layout, str)
		if err != nil {
			panic(ti.ctx.sandbox.Runtime().NewTypeError("time.parse: " + err.Error()))
		}
		return ti.ctx.sandbox.Runtime().ToValue(t.Unix())
	}
}

// createSleep 同步睡眠指定毫秒数，用于延时操作（如延迟发送消息）。
// 可被插件的超时/中断打断（此时抛错，JS 执行被中断），避免永久卡死。
// JS: yara.time.sleep(ms)
func (ti *TimeInjector) createSleep() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(ti.ctx.sandbox.Runtime().NewTypeError("time.sleep(ms) requires 1 argument"))
		}
		ms := call.Arguments[0].ToInteger()
		if ms < 0 {
			ms = 0
		}
		timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
			return goja.Undefined()
		case <-ti.ctx.sandbox.InterruptCh():
			panic(ti.ctx.sandbox.Runtime().NewTypeError("time.sleep interrupted by sandbox timeout"))
		}
	}
}
