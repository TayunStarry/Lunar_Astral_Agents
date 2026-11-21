package outbound

import "testing"

func TestEchoOverlapDetectsPrivateEcho(t *testing.T) {
	facts := []string{"哥哥的真实住址是朝阳区某某小区三号楼"}

	reason, hit := EchoOverlap("你之前说过住在朝阳区某某小区三号楼对吧", facts)
	if !hit {
		t.Fatal("与私聊事实高度重合时应命中")
	}
	if reason == "" {
		t.Fatal("命中时应给出原因")
	}

	if _, hit := EchoOverlap("今天天气不错，出去走走吗", facts); hit {
		t.Fatal("普通聊天不应命中")
	}
	if _, hit := EchoOverlap("在的", facts); hit {
		t.Fatal("短文本不应命中")
	}
	if _, hit := EchoOverlap("朝阳区", []string{"朝阳"}); hit {
		t.Fatal("过短的事实不应参与比较")
	}
}
