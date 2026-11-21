package logger

import "testing"

func TestTruncateContent_Short(t *testing.T) {
	result := TruncateContent("短消息", 50)
	if result != "短消息" {
		t.Errorf("短内容不应被截断, 实际 %q", result)
	}
}

func TestTruncateContent_Long(t *testing.T) {
	longContent := "这是一段很长的消息内容需要被截断处理以避免日志中记录过多用户隐私信息"
	result := TruncateContent(longContent, 10)
	if result == longContent {
		t.Error("长内容应被截断")
	}
}

func TestTruncateContent_DefaultMaxLen(t *testing.T) {
	short := "短消息"
	result := TruncateContent(short, 0)
	if result != short {
		t.Errorf("短内容不应被截断, 实际 %q", result)
	}
}
