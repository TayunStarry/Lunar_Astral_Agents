package life

// bili_pull_test.go 拉取过滤：时间水位、消息去重、同一位用户只回一条。

import (
	"testing"

	"LunarSubsystem/LunarHarness/engine/bilibili"
)

func inboxItem(id string, mid int64, at int64, parent string) bilibili.InboxMessage {
	return bilibili.InboxMessage{
		Kind: "reply", Venue: "video", Type: 1, Oid: "100",
		SourceID: parent, RootID: parent, TargetID: parent,
		MessageID: id, User: "观众", Mid: mid, Message: "消息" + id, Time: at,
	}
}

// TestPickBiliCandidatesUsesRealUserName 发言人是消息中心给出的真实昵称；
// 昵称缺失时才退回固定兜底名。
func TestPickBiliCandidatesUsesRealUserName(t *testing.T) {
	fetched := []bilibili.InboxMessage{inboxItem("1", 11, 100, "s1")}
	fetched = append(fetched, bilibili.InboxMessage{
		Kind: "at", Venue: "video", Type: 1, Oid: "101", MessageID: "2",
		Mid: 12, Message: "没有昵称", Time: 200,
	})
	accepted, _, _ := pickBiliCandidates(fetched, map[string]bool{}, map[string]bool{},
		map[string]bool{}, map[string]bool{}, 0)
	if len(accepted) != 2 {
		t.Fatalf("两条消息都应入队，实际 %d 条", len(accepted))
	}
	byID := map[string]string{}
	for _, message := range accepted {
		byID[message.MessageID] = message.User
	}
	if byID["1"] != "观众" {
		t.Fatalf("应使用真实昵称，实际 %q", byID["1"])
	}
	if byID["2"] != biliFallbackUser {
		t.Fatalf("取不到昵称时应退回 %q，实际 %q", biliFallbackUser, byID["2"])
	}
}

// TestPickBiliCandidatesSkipsBeforeWatermark 早于水位的时间戳视为已经回应过。
func TestPickBiliCandidatesSkipsBeforeWatermark(t *testing.T) {
	fetched := []bilibili.InboxMessage{
		inboxItem("1", 11, 100, "s1"),
		inboxItem("2", 22, 200, "s2"),
	}
	accepted, seenIDs, newest := pickBiliCandidates(fetched, map[string]bool{}, map[string]bool{},
		map[string]bool{}, map[string]bool{}, 150)
	if len(accepted) != 1 || accepted[0].MessageID != "2" {
		t.Fatalf("只应投递水位之后的消息，实际 %+v", accepted)
	}
	if newest != 200 {
		t.Fatalf("最新时间应为 200，实际 %d", newest)
	}
	if len(seenIDs) != 1 || seenIDs[0] != "2" {
		t.Fatalf("应记录投递条目的 ID，实际 %v", seenIDs)
	}
}

// TestPickBiliCandidatesOnePerUser 同一批里每位用户只保留最新一条。
func TestPickBiliCandidatesOnePerUser(t *testing.T) {
	fetched := []bilibili.InboxMessage{
		inboxItem("old", 77, 100, "s1"),
		inboxItem("new", 77, 300, "s2"),
		inboxItem("other", 88, 200, "s3"),
	}
	accepted, seenIDs, _ := pickBiliCandidates(fetched, map[string]bool{}, map[string]bool{},
		map[string]bool{}, map[string]bool{}, 0)
	if len(accepted) != 2 {
		t.Fatalf("两位用户各一条，实际 %d 条", len(accepted))
	}
	ids := map[string]bool{}
	for _, message := range accepted {
		ids[message.MessageID] = true
	}
	if !ids["new"] || !ids["other"] || ids["old"] {
		t.Fatalf("同一位用户应只保留最新一条，实际 %v", ids)
	}
	found := false
	for _, id := range seenIDs {
		if id == "old" {
			found = true
		}
	}
	if !found {
		t.Fatalf("被折叠的旧消息也应记入已处理，实际 %v", seenIDs)
	}
}

// TestPickBiliCandidatesSkipsPendingUser 用户已有待投递消息时，新消息不再入队。
func TestPickBiliCandidatesSkipsPendingUser(t *testing.T) {
	fetched := []bilibili.InboxMessage{inboxItem("2", 77, 300, "s2")}
	accepted, seenIDs, _ := pickBiliCandidates(fetched, map[string]bool{}, map[string]bool{},
		map[string]bool{}, map[string]bool{biliUserKey(77, ""): true}, 0)
	if len(accepted) != 0 {
		t.Fatalf("该用户已有待投递消息，不应再入队，实际 %+v", accepted)
	}
	if len(seenIDs) != 1 {
		t.Fatalf("跳过的条目也应记入已处理，实际 %v", seenIDs)
	}
}

// TestPickBiliCandidatesSkipsRepliedCoordinate 已回过或已在队列里的评论坐标直接跳过。
func TestPickBiliCandidatesSkipsRepliedCoordinate(t *testing.T) {
	target := inboxItem("3", 99, 300, "s3")
	key := biliReplyKey(replyTargetOf(target))
	for _, ctx := range []struct {
		name    string
		replied map[string]bool
		pending map[string]bool
	}{
		{"已回过", map[string]bool{key: true}, map[string]bool{}},
		{"已在队列", map[string]bool{}, map[string]bool{key: true}},
	} {
		t.Run(ctx.name, func(t *testing.T) {
			accepted, seenIDs, _ := pickBiliCandidates([]bilibili.InboxMessage{target},
				map[string]bool{}, ctx.replied, ctx.pending, map[string]bool{}, 0)
			if len(accepted) != 0 {
				t.Fatalf("不应重复入队，实际 %+v", accepted)
			}
			if len(seenIDs) != 1 {
				t.Fatalf("应记入已处理，实际 %v", seenIDs)
			}
		})
	}
}

// TestPickBiliCandidatesSkipsSeenMessageID 已处理过的消息 ID 不再重复投递。
func TestPickBiliCandidatesSkipsSeenMessageID(t *testing.T) {
	fetched := []bilibili.InboxMessage{inboxItem("dup", 5, 300, "s5")}
	accepted, _, _ := pickBiliCandidates(fetched, map[string]bool{"dup": true}, map[string]bool{},
		map[string]bool{}, map[string]bool{}, 0)
	if len(accepted) != 0 {
		t.Fatalf("已处理过的消息不应再投递，实际 %+v", accepted)
	}
}
