package persona

// bili_card.go 观影卡片的下一条消息捎带登记位。
//
// 观影是月华的动作：她看完一段，工具结果回到她自己手里，紧接着就是她开口。
// 这张卡片不单独占一条消息，而是挂在她这句话上一起推（PushContextData 的
// biliUrl / biliTitle），前端优先用这两个字段建卡，正文里不必再贴链接。

import (
	"sync"
	"time"
)

// biliCardTTL 待捎带卡片的有效期：观影结束后她马上就说话，
// 超过这个时限的卡片不再挂到下一条消息上，避免错挂到很久以后的发言。
const biliCardTTL = 2 * time.Minute

// biliCardSlot 待捎带的视频卡片（一次有效）
type biliCardSlot struct {
	mu    sync.Mutex
	url   string
	title string
	at    time.Time
}

var pendingBiliCard biliCardSlot

// SetPendingBiliCard 记下刚看完的视频，等月华下一条正式消息一起推送。
func SetPendingBiliCard(url, title string) {
	if url == "" {
		return
	}
	pendingBiliCard.mu.Lock()
	defer pendingBiliCard.mu.Unlock()
	pendingBiliCard.url = url
	pendingBiliCard.title = title
	pendingBiliCard.at = time.Now()
}

// takePendingBiliCard 取走待捎带的卡片；过期或没登记时返回空串。
func takePendingBiliCard(now time.Time) (string, string) {
	pendingBiliCard.mu.Lock()
	defer pendingBiliCard.mu.Unlock()
	url, title, at := pendingBiliCard.url, pendingBiliCard.title, pendingBiliCard.at
	pendingBiliCard.url, pendingBiliCard.title, pendingBiliCard.at = "", "", time.Time{}
	if url == "" || at.IsZero() || now.Sub(at) > biliCardTTL {
		return "", ""
	}
	return url, title
}
