package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// 事实 claim 的状态与基数。
// 无键陈述各自独立；单值槽位未明确取代时进入 conflicted；历史值只关闭不删除。
const (
	CardinalitySingle = "single"
	CardinalitySet    = "set"

	FactStatusActive     = "active"
	FactStatusConflicted = "conflicted"
	FactStatusSuperseded = "superseded"
	FactStatusExpired    = "expired"
)

// normalizeCardinality 只认 single；其余一律按多值处理，避免数据丢失。
func normalizeCardinality(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "single", "one", "单值", "唯一", "functional":
		return CardinalitySingle
	default:
		return CardinalitySet
	}
}

// factConflictGroup 计算“谁在跟谁抢同一个位置”。
// 单值：同 scope + 同键；多值：再加值本身。
func factConflictGroup(scopeID, key, cardinality, value string) string {
	parts := []string{strings.TrimSpace(scopeID), strings.TrimSpace(key)}
	if cardinality != CardinalitySingle {
		parts = append(parts, normalizeFactValue(value))
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:16])
}

// FactConflictGroup 供 WebUI 手工修正事实后重算冲突组。
func FactConflictGroup(scopeID, key, cardinality, value string) string {
	return factConflictGroup(scopeID, key, cardinality, value)
}

// statementKey 给没有明确键的陈述生成独立槽位，避免一堆残句挤进“陈述”。
func statementKey(msgID int64) string {
	if msgID <= 0 {
		return "statement:unknown"
	}
	return "statement:" + strconv.FormatInt(msgID, 10)
}

// relationKey 把关系绑定到具体对象：对同一个人只能有一个关系。
func relationKey(objectPersonID string) string {
	objectPersonID = strings.TrimSpace(objectPersonID)
	if objectPersonID == "" {
		return ""
	}
	return "关系:" + objectPersonID
}

func isRelationKey(key string) bool {
	return strings.HasPrefix(strings.TrimSpace(key), "关系:")
}

func isStatementKey(key string) bool {
	return strings.HasPrefix(strings.TrimSpace(key), "statement:")
}

// isRelationFactKey 识别模型给出的关系类键（关系、关系_家人、relationship...）。
func isRelationFactKey(key string) bool {
	k := strings.TrimSpace(key)
	if k == "" {
		return false
	}
	return strings.HasPrefix(k, "关系") || strings.HasPrefix(strings.ToLower(k), "relationship")
}
