package reply

import "YaraFlow/internal/expression"

// sanitizeRepetition 保留包内旧名字，实现统一放在 internal/expression，
// 回复器和心灵用同一份退化复读判定。
func sanitizeRepetition(text string) (cleaned string, degenerate bool) {
	return expression.SanitizeRepetition(text)
}
