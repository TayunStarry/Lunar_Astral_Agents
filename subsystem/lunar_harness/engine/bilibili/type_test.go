package bilibili

// type_test.go 校验数字 ID 在字符串 / 数值两种序列化下都能解析。

import (
	"encoding/json"
	"testing"
)

// TestFlexibleIDAcceptsStringAndNumber B 站部分接口把 member.mid 返回为字符串。
func TestFlexibleIDAcceptsStringAndNumber(t *testing.T) {
	var payload struct {
		Member struct {
			Mid FlexibleID `json:"mid"`
		} `json:"member"`
	}

	if err := json.Unmarshal([]byte(`{"member":{"mid":"184901"}}`), &payload); err != nil {
		t.Fatalf("字符串 ID 解析失败: %v", err)
	}
	if int64(payload.Member.Mid) != 184901 {
		t.Fatalf("字符串 ID 解析结果错误: %d", payload.Member.Mid)
	}

	if err := json.Unmarshal([]byte(`{"member":{"mid":184902}}`), &payload); err != nil {
		t.Fatalf("数值 ID 解析失败: %v", err)
	}
	if int64(payload.Member.Mid) != 184902 {
		t.Fatalf("数值 ID 解析结果错误: %d", payload.Member.Mid)
	}
}
