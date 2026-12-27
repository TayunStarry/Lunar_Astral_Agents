package httpapi

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/memory"
)

func TestValidateMemoryEntryRequest(t *testing.T) {
	valid := []memoryEntryRequest{
		{Collection: memory.EmojiPartition, URL: "/file/read/multimedia/memory/a.png"},
		{Collection: memory.EmojiPartition, Content: "可选备注", URL: "/file/read/multimedia/memory/a.png"},
		{Collection: "读书笔记", Content: "文本条目"},
	}
	for _, req := range valid {
		if err := validateMemoryEntryRequest(req); err != nil {
			t.Fatalf("合法请求被拒绝: %+v err=%v", req, err)
		}
	}
	invalid := []memoryEntryRequest{
		{Collection: memory.EmojiPartition},
		{Collection: "读书笔记"},
		{Collection: "读书笔记", Content: strings.Repeat("字", memory.MaxManagedContentRunes+1)},
	}
	for _, req := range invalid {
		if err := validateMemoryEntryRequest(req); err == nil {
			t.Fatalf("非法请求应被拒绝: %+v", req)
		}
	}
}
