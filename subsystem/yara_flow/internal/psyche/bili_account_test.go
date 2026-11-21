package psyche

import (
	"strings"
	"testing"

	"YaraFlow/internal/config"
)

func TestParseCookieHeader(t *testing.T) {
	got := parseCookieHeader(" SESSDATA=a%2Cb ; bili_jct=xyz; buvid3=; =bad; token=a=b ")
	if got["SESSDATA"] != "a%2Cb" {
		t.Fatalf("SESSDATA 解析不对: %+v", got)
	}
	if got["bili_jct"] != "xyz" {
		t.Fatalf("bili_jct 解析不对: %+v", got)
	}
	if _, ok := got["buvid3"]; ok {
		t.Fatalf("空值不应进 map: %+v", got)
	}
}

func TestSetAccountCookieOverridesSingleFields(t *testing.T) {
	c := NewBiliClient(1)
	c.SetAccount(config.PsycheBilibiliAccountConfig{
		SESSData:   "old",
		BiliJct:    "old-jct",
		DedeUserID: "1",
		Buvid3:     "old-b3",
		Cookie:     "SESSDATA=new; bili_jct=new-jct; DedeUserID=2; buvid3=new-b3; buvid4=new-b4; b_nut=99",
	})
	c.mu.Lock()
	sess, jct, mid, b3, b4 := c.sessdata, c.biliJct, c.dedeUserID, c.buvid3, c.buvid4
	c.mu.Unlock()
	if sess != "new" || jct != "new-jct" || mid != "2" || b3 != "new-b3" || b4 != "new-b4" {
		t.Fatalf("整段 cookie 应覆盖单项: %q %q %q %q %q", sess, jct, mid, b3, b4)
	}
	header := c.CookieHeader()
	for _, want := range []string{"SESSDATA=new", "buvid4=new-b4", "b_nut=99"} {
		if !strings.Contains(header, want) {
			t.Fatalf("CookieHeader 缺 %q: %s", want, header)
		}
	}
}
