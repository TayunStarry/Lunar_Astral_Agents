package DialogueBridging

// outbound.go 主动投递的桥接层入口：目标目录读取与就绪判定。
//
// 群/好友目录与文件/文本发送由 clients/napcat 负责；这里只保留「桥接器是否
// 已连接、能否投递」的业务语义。

import (
	"fmt"
	"math/rand"

	"LunarSubsystem/LunarHarness/clients/napcat"
)

// ==================== 目标目录 ====================

// QQTargets 读取群与好友目录（30 秒缓存，由 clients/napcat 维护）。
//
// 桥接器未连接时立即失败；群/好友接口允许部分成功（例如权限只开了群列表），
// 两个都失败才返回错误。返回的切片是缓存副本，调用方可安全读取。
func QQTargets() ([]napcat.QQGroup, []napcat.QQFriend, error) {
	if GetBridgeState() != BridgeConnected {
		return nil, nil, fmt.Errorf("QQ 桥接器未连接")
	}
	return napcat.Directory()
}

// BridgeReady 主动投递是否可用：连接成功 + 至少能解析出一个群/好友。
// 群列表或好友列表单独失败时，只要另一侧能解析出目标就算可用。
// 目录接口本身要求已登录，因此不再额外调用 get_login_info（避免每轮多一次接口）。
func BridgeReady() bool {
	if GetBridgeState() != BridgeConnected {
		return false
	}
	groups, friends, _ := QQTargets()
	return len(groups)+len(friends) > 0
}

// WhitelistTarget 一个可主动投递的白名单目标。
type WhitelistTarget struct {
	// Kind group / user
	Kind string
	// ID 群号 / QQ 号
	ID int64
	// Name 群名 / 好友名
	Name string
}

// RandomWhitelistTarget 从白名单里的群与好友中随机挑一个。
//
// 只返回 bridging_users 中的目标；桥接器未连接或白名单没有可用目标时返回 false。
func RandomWhitelistTarget() (WhitelistTarget, bool) {
	if GetBridgeState() != BridgeConnected {
		return WhitelistTarget{}, false
	}
	groups, friends, _ := QQTargets()
	targets := make([]WhitelistTarget, 0, len(groups)+len(friends))
	for _, group := range groups {
		if !isAllowedTarget(group.GroupID) {
			continue
		}
		targets = append(targets, WhitelistTarget{Kind: "group", ID: group.GroupID, Name: group.GroupName})
	}
	for _, friend := range friends {
		if !isAllowedTarget(friend.UserID) {
			continue
		}
		name := friend.Remark
		if name == "" {
			name = friend.Nickname
		}
		targets = append(targets, WhitelistTarget{Kind: "user", ID: friend.UserID, Name: name})
	}
	if len(targets) == 0 {
		return WhitelistTarget{}, false
	}
	return targets[rand.Intn(len(targets))], true
}
