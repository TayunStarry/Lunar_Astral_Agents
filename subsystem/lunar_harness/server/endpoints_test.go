package server

// endpoints_test.go 统一路由注册表与推理引擎端点清单的一致性。
//
// 推理端点（/agent/* 与 /broadcaster/*）的实现与清单都归 SelenodeRuntime；
// 宿主只把它拼进注册表。这条测试守住两件事：引擎新增端点后宿主一定跟着暴露，
// 以及注册表里不会有重复路径（ServeMux 对重复模式会 panic）。

import (
	"testing"

	"LunarSubsystem/SelenodeRuntime/endpoints"
)

// TestSystemEndpointsIncludeSelenodeRoutes 引擎端点必须全部进入宿主注册表。
func TestSystemEndpointsIncludeSelenodeRoutes(t *testing.T) {
	registered := make(map[string]SystemEndpoint, len(SystemEndpoints))
	for _, endpoint := range SystemEndpoints {
		if endpoint.Path == "" || endpoint.Handler == nil {
			t.Fatalf("注册表存在空路径或空处理器: %+v", endpoint)
		}
		if previous, ok := registered[endpoint.Path]; ok {
			t.Fatalf("路由重复注册: %s（%s / %s）", endpoint.Path, previous.Description, endpoint.Description)
		}
		registered[endpoint.Path] = endpoint
	}
	for _, route := range endpoints.Routes {
		got, ok := registered[route.Path]
		if !ok {
			t.Fatalf("引擎端点没有进入宿主注册表: %s", route.Path)
		}
		if got.Method != route.Method || got.Description != route.Description {
			t.Fatalf("端点元信息与引擎清单不一致: %+v vs %+v", got, route)
		}
	}
}

// TestSelenodeEndpointsMappingKeepsHandler 映射只做结构转换，不替换处理器。
func TestSelenodeEndpointsMappingKeepsHandler(t *testing.T) {
	mapped := selenodeEndpoints()
	if len(mapped) != len(endpoints.Routes) {
		t.Fatalf("映射条数不对: %d vs %d", len(mapped), len(endpoints.Routes))
	}
	for i, route := range endpoints.Routes {
		if mapped[i].Path != route.Path || mapped[i].Handler == nil {
			t.Fatalf("第 %d 条映射不对: %+v", i, mapped[i])
		}
	}
}
