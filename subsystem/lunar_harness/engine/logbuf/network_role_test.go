package logbuf

// network_role_test.go 「网络请求」条目的契约。
//
// 外部 HTTP 调用没有智能体 ID，运行时统一以 host.RoleNetwork 登记：实况屏必须
// 能看到它的思考与正文，且它不能改写智能体的 KV 快照统计。

import (
	"strings"
	"testing"

	"LunarSubsystem/SelenodeRuntime/host"
)

// TestNetworkTurnAppearsInLiveView HTTP 调用与智能体调用同屏，角色标签可区分。
func TestNetworkTurnAppearsInLiveView(t *testing.T) {
	ResetTurns()
	defer ResetTurns()

	StreamBegin(host.RoleNetwork)
	StreamModel(host.RoleNetwork, "primary_reasoning")
	StreamDelta(host.RoleNetwork, KindThink, "先判断请求类型")
	StreamDelta(host.RoleNetwork, KindContent, "这是 HTTP 侧的回答")
	StreamEnd(host.RoleNetwork)

	turns := GetTurns()
	if len(turns) != 1 {
		t.Fatalf("应只有 1 轮，实得 %d 轮", len(turns))
	}
	if turns[0].Role != host.RoleNetwork {
		t.Fatalf("角色标签不对: %q", turns[0].Role)
	}
	if !strings.Contains(turns[0].Thinking, "先判断请求类型") {
		t.Fatalf("思考没有进实况: %q", turns[0].Thinking)
	}
	if !strings.Contains(turns[0].Content, "这是 HTTP 侧的回答") {
		t.Fatalf("正文没有进实况: %q", turns[0].Content)
	}
	if turns[0].Model != "primary_reasoning" {
		t.Fatalf("模型名没有进实况: %q", turns[0].Model)
	}
	if info := GetTurnStoreInfo(); info.HasActive {
		t.Fatal("网络请求结束后不应残留进行中的轮次")
	}
}

// TestNetworkTurnDoesNotTouchAgentKV 网络请求不会改写 KV 快照统计的归属。
//
// 引擎的 KV 统计是进程级累计值，宿主只保留「最近一次回传」并带上智能体标识；
// 外部请求既不经过智能体的用量回传，也就不会把标识改成「网络请求」。
func TestNetworkTurnDoesNotTouchAgentKV(t *testing.T) {
	ResetTurns()
	defer ResetTurns()

	RecordKVCache("dialogue", KVStats{Entries: 1, ResidentMB: 64})
	StreamBegin(host.RoleNetwork)
	StreamDelta(host.RoleNetwork, KindContent, "外部请求")
	StreamEnd(host.RoleNetwork)

	_, agent, _, ok := KVCacheSnapshot()
	if !ok || agent != "dialogue" {
		t.Fatalf("KV 统计的归属被网络请求改写了: ok=%v agent=%q", ok, agent)
	}
}

// TestNetworkTurnIsolatedFromAgentTurn 两条时间线不会互相拼接。
func TestNetworkTurnIsolatedFromAgentTurn(t *testing.T) {
	ResetTurns()
	defer ResetTurns()

	StreamBegin("对话者")
	StreamDelta("对话者", KindContent, "人格回答")
	StreamEnd("对话者")
	StreamBegin(host.RoleNetwork)
	StreamDelta(host.RoleNetwork, KindContent, "HTTP 回答")
	StreamEnd(host.RoleNetwork)

	turns := GetTurns()
	if len(turns) != 2 {
		t.Fatalf("应各有 1 轮，实得 %d 轮", len(turns))
	}
	if turns[0].Content != "人格回答" || turns[1].Content != "HTTP 回答" {
		t.Fatalf("轮次串味: %+v", turns)
	}
}
