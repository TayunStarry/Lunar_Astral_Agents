package decision

import (
	"strings"
	"testing"
)

func TestExtractJSONBlock(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"纯 JSON", `{"kind":"reply","reason":"ok"}`, `{"kind":"reply","reason":"ok"}`},
		{"代码块", "```json\n{\"kind\":\"no_reply\",\"reason\":\"表情包\"}\n```", `{"kind":"no_reply","reason":"表情包"}`},
		{"正文夹 JSON", `好的，我来看看。{"kind":"reply","reason":"正常回"} 就这些。`, `{"kind":"reply","reason":"正常回"}`},
		{"多段 JSON 选带 kind 的", `先给个中间结果 {"foo":1} 然后最终决策 {"kind":"reply","reason":"最终"}`, `{"kind":"reply","reason":"最终"}`},
		{"字符串里有花括号", `{"kind":"reply","reason":"他说 {不是 json} 别当真"}`, `{"kind":"reply","reason":"他说 {不是 json} 别当真"}`},
		{"嵌套对象", `前缀 {"kind":"reply","extra":{"a":1}} 后缀`, `{"kind":"reply","extra":{"a":1}}`},
		{"没有 JSON", `就是一段普通聊天，没有决策`, ``},
	}
	for _, c := range cases {
		if got := extractJSONBlock(c.in); got != c.want {
			t.Fatalf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestParseFinalActionFromProse(t *testing.T) {
	actions, reason, _, _, replyNeeded, _ := parseFinalAction(`好的，我想了下：
{"kind":"reply","reason":"对方要文件，得动手","needs_action":true,"did_action":false}
就这样。`)
	if !replyNeeded || len(actions) != 1 || actions[0] != "reply" {
		t.Fatalf("动作解析不对: actions=%v replyNeeded=%v", actions, replyNeeded)
	}
	if !strings.Contains(reason, "对方要文件") {
		t.Fatalf("reason 被污染: %q", reason)
	}
	needs, did := parseActionFlags(`好的：{"kind":"reply","needs_action":true,"did_action":false}`)
	if !needs || did {
		t.Fatalf("标志位解析不对: needs=%v did=%v", needs, did)
	}
}
