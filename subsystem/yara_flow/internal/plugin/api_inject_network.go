package plugin

import (
	"github.com/dop251/goja"

	"YaraFlow/internal/plugin/network"
)

// ─── NetworkInjector ───
// 向 JS 插件注入 yara.network 对象，提供通用 TCP/UDP 通信和 DNS 解析能力

type NetworkInjector struct {
	ctx *InjectorContext
}

func NewNetworkInjector(ctx *InjectorContext) *NetworkInjector {
	return &NetworkInjector{ctx: ctx}
}

func (ni *NetworkInjector) APIName() string { return "network" }

func (ni *NetworkInjector) Inject() error {
	// 至少需要 tcp 或 udp 权限之一
	if !ni.ctx.manifest.HasPermission("network.tcp") && !ni.ctx.manifest.HasPermission("network.udp") {
		return nil
	}

	networkAPI := map[string]any{
		"resolveDNS": ni.createResolveDNS(),
		"resolveSRV": ni.createResolveSRV(),
	}

	if ni.ctx.manifest.HasPermission("network.tcp") {
		networkAPI["tcpConnect"] = ni.createTCPConnect()
	}

	if ni.ctx.manifest.HasPermission("network.udp") {
		networkAPI["udpConnect"] = ni.createUDPConnect()
		networkAPI["udpListen"] = ni.createUDPListen()
	}

	ni.ctx.mergeIntoYara("network", networkAPI)
	return nil
}

// ─── DNS 解析 ───

func (ni *NetworkInjector) createResolveDNS() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(ni.ctx.sandbox.Runtime().NewTypeError("network.resolveDNS(hostname, timeoutSec?) requires at least 1 argument"))
		}
		hostname := call.Arguments[0].String()
		timeoutSec := 5
		if len(call.Arguments) >= 2 {
			timeoutSec = int(call.Arguments[1].ToInteger())
		}

		addrs, err := network.ResolveDNS(hostname, timeoutSec)
		if err != nil {
			return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
				"error": err.Error(),
			})
		}

		return ni.ctx.sandbox.Runtime().ToValue(addrs)
	}
}

func (ni *NetworkInjector) createResolveSRV() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 3 {
			panic(ni.ctx.sandbox.Runtime().NewTypeError("network.resolveSRV(service, proto, hostname, timeoutSec?) requires at least 3 arguments"))
		}
		service := call.Arguments[0].String()
		proto := call.Arguments[1].String()
		hostname := call.Arguments[2].String()
		timeoutSec := 5
		if len(call.Arguments) >= 4 {
			timeoutSec = int(call.Arguments[3].ToInteger())
		}

		target, port, err := network.ResolveSRV(service, proto, hostname, timeoutSec)
		if err != nil {
			return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
				"error": err.Error(),
			})
		}

		return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
			"target": target,
			"port":   port,
		})
	}
}

// ─── TCP Socket ───

func (ni *NetworkInjector) createTCPConnect() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			panic(ni.ctx.sandbox.Runtime().NewTypeError("network.tcpConnect(host, port, timeoutSec?) requires at least 2 arguments"))
		}
		host := call.Arguments[0].String()
		port := int(call.Arguments[1].ToInteger())
		timeoutSec := 10
		if len(call.Arguments) >= 3 {
			timeoutSec = int(call.Arguments[2].ToInteger())
		}

		sock, err := network.DialTCP(host, port, timeoutSec)
		if err != nil {
			return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
				"error": err.Error(),
			})
		}

		// 返回一个 JS 对象，封装 TCP Socket 方法
		tcpObj := ni.buildTCPSocketJSObject(sock)
		return ni.ctx.sandbox.Runtime().ToValue(tcpObj)
	}
}

func (ni *NetworkInjector) buildTCPSocketJSObject(sock *network.TCPSocket) map[string]any {
	return map[string]any{
		"send": func(call goja.FunctionCall) goja.Value {
			if len(call.Arguments) < 1 {
				panic(ni.ctx.sandbox.Runtime().NewTypeError("socket.send(data) requires 1 argument"))
			}
			data := argToBytes(call.Arguments[0])
			if err := sock.Send(data); err != nil {
				return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
					"error": err.Error(),
				})
			}
			return ni.ctx.sandbox.Runtime().ToValue(map[string]any{"success": true})
		},
		"sendString": func(call goja.FunctionCall) goja.Value {
			if len(call.Arguments) < 1 {
				panic(ni.ctx.sandbox.Runtime().NewTypeError("socket.sendString(data) requires 1 argument"))
			}
			data := call.Arguments[0].String()
			if err := sock.SendString(data); err != nil {
				return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
					"error": err.Error(),
				})
			}
			return ni.ctx.sandbox.Runtime().ToValue(map[string]any{"success": true})
		},
		"receive": func(call goja.FunctionCall) goja.Value {
			timeoutSec := 10
			if len(call.Arguments) >= 1 {
				timeoutSec = int(call.Arguments[0].ToInteger())
			}
			data, err := sock.ReceiveInts(timeoutSec)
			if err != nil {
				return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
					"error": err.Error(),
				})
			}
			return ni.ctx.sandbox.Runtime().ToValue(data)
		},
		"receiveString": func(call goja.FunctionCall) goja.Value {
			timeoutSec := 10
			if len(call.Arguments) >= 1 {
				timeoutSec = int(call.Arguments[0].ToInteger())
			}
			data, err := sock.ReceiveString(timeoutSec)
			if err != nil {
				return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
					"error": err.Error(),
				})
			}
			return ni.ctx.sandbox.Runtime().ToValue(data)
		},
		"close": func(call goja.FunctionCall) goja.Value {
			if err := sock.Close(); err != nil {
				return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
					"error": err.Error(),
				})
			}
			return ni.ctx.sandbox.Runtime().ToValue(map[string]any{"success": true})
		},
	}
}

// ─── UDP Socket ───

func (ni *NetworkInjector) createUDPConnect() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			panic(ni.ctx.sandbox.Runtime().NewTypeError("network.udpConnect(host, port, timeoutSec?) requires at least 2 arguments"))
		}
		host := call.Arguments[0].String()
		port := int(call.Arguments[1].ToInteger())
		timeoutSec := 10
		if len(call.Arguments) >= 3 {
			timeoutSec = int(call.Arguments[2].ToInteger())
		}

		sock, err := network.DialUDP(host, port, timeoutSec)
		if err != nil {
			return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
				"error": err.Error(),
			})
		}

		udpObj := ni.buildUDPSocketJSObject(sock, true)
		return ni.ctx.sandbox.Runtime().ToValue(udpObj)
	}
}

func (ni *NetworkInjector) createUDPListen() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		host := "0.0.0.0"
		port := 0
		if len(call.Arguments) >= 1 {
			host = call.Arguments[0].String()
		}
		if len(call.Arguments) >= 2 {
			port = int(call.Arguments[1].ToInteger())
		}

		sock, err := network.ListenUDP(host, port)
		if err != nil {
			return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
				"error": err.Error(),
			})
		}

		udpObj := ni.buildUDPSocketJSObject(sock, false)
		udpObj["localAddr"] = sock.LocalAddr()
		return ni.ctx.sandbox.Runtime().ToValue(udpObj)
	}
}

func (ni *NetworkInjector) buildUDPSocketJSObject(sock *network.UDPSocket, isConnected bool) map[string]any {
	obj := map[string]any{
		"send": func(call goja.FunctionCall) goja.Value {
			if len(call.Arguments) < 1 {
				panic(ni.ctx.sandbox.Runtime().NewTypeError("socket.send(data) requires 1 argument"))
			}
			data := argToBytes(call.Arguments[0])
			if err := sock.Send(data); err != nil {
				return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
					"error": err.Error(),
				})
			}
			return ni.ctx.sandbox.Runtime().ToValue(map[string]any{"success": true})
		},
		"sendString": func(call goja.FunctionCall) goja.Value {
			if len(call.Arguments) < 1 {
				panic(ni.ctx.sandbox.Runtime().NewTypeError("socket.sendString(data) requires 1 argument"))
			}
			data := call.Arguments[0].String()
			if err := sock.SendString(data); err != nil {
				return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
					"error": err.Error(),
				})
			}
			return ni.ctx.sandbox.Runtime().ToValue(map[string]any{"success": true})
		},
		"sendTo": func(call goja.FunctionCall) goja.Value {
			if len(call.Arguments) < 3 {
				panic(ni.ctx.sandbox.Runtime().NewTypeError("socket.sendTo(data, host, port) requires 3 arguments"))
			}
			data := argToBytes(call.Arguments[0])
			host := call.Arguments[1].String()
			port := int(call.Arguments[2].ToInteger())
			if err := sock.SendTo(data, host, port); err != nil {
				return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
					"error": err.Error(),
				})
			}
			return ni.ctx.sandbox.Runtime().ToValue(map[string]any{"success": true})
		},
		"sendToString": func(call goja.FunctionCall) goja.Value {
			if len(call.Arguments) < 3 {
				panic(ni.ctx.sandbox.Runtime().NewTypeError("socket.sendToString(data, host, port) requires 3 arguments"))
			}
			data := call.Arguments[0].String()
			host := call.Arguments[1].String()
			port := int(call.Arguments[2].ToInteger())
			if err := sock.SendToString(data, host, port); err != nil {
				return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
					"error": err.Error(),
				})
			}
			return ni.ctx.sandbox.Runtime().ToValue(map[string]any{"success": true})
		},
		"receive": func(call goja.FunctionCall) goja.Value {
			timeoutSec := 10
			if len(call.Arguments) >= 1 {
				timeoutSec = int(call.Arguments[0].ToInteger())
			}
			data, err := sock.ReceiveInts(timeoutSec)
			if err != nil {
				return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
					"error": err.Error(),
				})
			}
			return ni.ctx.sandbox.Runtime().ToValue(data)
		},
		"receiveString": func(call goja.FunctionCall) goja.Value {
			timeoutSec := 10
			if len(call.Arguments) >= 1 {
				timeoutSec = int(call.Arguments[0].ToInteger())
			}
			data, err := sock.ReceiveString(timeoutSec)
			if err != nil {
				return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
					"error": err.Error(),
				})
			}
			return ni.ctx.sandbox.Runtime().ToValue(data)
		},
		"receiveFrom": func(call goja.FunctionCall) goja.Value {
			timeoutSec := 10
			if len(call.Arguments) >= 1 {
				timeoutSec = int(call.Arguments[0].ToInteger())
			}
			data, host, port, err := sock.ReceiveFromInts(timeoutSec)
			if err != nil {
				return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
					"error": err.Error(),
				})
			}
			return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
				"data": data,
				"host": host,
				"port": port,
			})
		},
		"receiveFromString": func(call goja.FunctionCall) goja.Value {
			timeoutSec := 10
			if len(call.Arguments) >= 1 {
				timeoutSec = int(call.Arguments[0].ToInteger())
			}
			data, host, port, err := sock.ReceiveFromString(timeoutSec)
			if err != nil {
				return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
					"error": err.Error(),
				})
			}
			return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
				"data": data,
				"host": host,
				"port": port,
			})
		},
		"close": func(call goja.FunctionCall) goja.Value {
			if err := sock.Close(); err != nil {
				return ni.ctx.sandbox.Runtime().ToValue(map[string]any{
					"error": err.Error(),
				})
			}
			return ni.ctx.sandbox.Runtime().ToValue(map[string]any{"success": true})
		},
	}

	// 已连接的 UDP socket 不需要 sendTo/receiveFrom（用 send/receive 即可）
	// 但保留它们以便灵活使用
	_ = isConnected

	return obj
}

// ─── 工具函数 ───

// bytesToInts 将 []byte 转换为 []int（用于 goja JS 侧）
func bytesToInts(data []byte) []int {
	result := make([]int, len(data))
	for i, b := range data {
		result[i] = int(b)
	}
	return result
}

// ─── 确保 NetworkInjector 实现 APIInjector 接口 ───
var _ APIInjector = (*NetworkInjector)(nil)
