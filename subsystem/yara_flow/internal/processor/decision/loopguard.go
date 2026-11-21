package decision

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
)

// 工具循环护栏阈值：同一「工具名 + 参数」出现到上限就介入，
// 并采用分级干预：先提示、后强制，给模型一次自我纠正的机会。
const (
	// toolLoopWarnAt 同一「工具名 + 参数」第 N 次出现：不再重复执行，回放上次结果并提示换策略。
	toolLoopWarnAt = 2
	// toolLoopAbortAt 同一调用第 N 次出现：判定死循环，硬停并强制收尾。
	toolLoopAbortAt = 3

	// contentStallRounds 连续多少轮正文一字不变仍没收敛 → 判定卡死，强制收尾。
	contentStallRounds = 3
)

// loopVerdict 护栏判定结果
type loopVerdict int

const (
	loopOK loopVerdict = iota
	loopWarn
	loopAbort
)

// toolCallRecord 单个指纹的调用记忆
type toolCallRecord struct {
	count  int
	result string // 上次执行结果，重复调用时直接回放
}

// toolLoopGuard 按「工具名 + 规范化参数」指纹统计调用次数。
// 只做会话内计数，不缓存业务语义：参数不同就是不同调用，不会被误判。
type toolLoopGuard struct {
	calls map[string]*toolCallRecord
}

func newToolLoopGuard() *toolLoopGuard {
	return &toolLoopGuard{calls: make(map[string]*toolCallRecord)}
}

// toolCallFingerprint 生成稳定指纹：json.Marshal 对 map 的 key 排序，
// 因此同一组参数无论字段顺序如何都得到同一个指纹。
func toolCallFingerprint(name string, args map[string]any) string {
	payload, err := json.Marshal(args)
	if err != nil {
		payload = []byte("\u0000unmarshalable")
	}
	sum := sha256.Sum256(append([]byte(name+"\x00"), payload...))
	return hex.EncodeToString(sum[:12])
}

// check 在真正执行工具之前调用，返回判定、累计次数与上次结果。
func (g *toolLoopGuard) check(name string, args map[string]any) (loopVerdict, int, string) {
	fp := toolCallFingerprint(name, args)
	rec, ok := g.calls[fp]
	if !ok {
		rec = &toolCallRecord{}
		g.calls[fp] = rec
	}
	rec.count++

	switch {
	case rec.count >= toolLoopAbortAt:
		return loopAbort, rec.count, rec.result
	case rec.count >= toolLoopWarnAt:
		return loopWarn, rec.count, rec.result
	default:
		return loopOK, rec.count, ""
	}
}

// recordResult 记录某次调用的结果，供后续重复调用回放。
func (g *toolLoopGuard) recordResult(name string, args map[string]any, result string) {
	if rec, ok := g.calls[toolCallFingerprint(name, args)]; ok {
		rec.result = result
	}
}

// loopWarnNotice 第 2 次重复调用时回给模型的提示（不执行工具，结果不会变）。
func loopWarnNotice(tool string, times int, cached string) string {
	msg := "【循环护栏】`" + tool + "` 用完全相同的参数已经调用过 " +
		strconv.Itoa(times) + " 次，本次未重复执行（结果不会变）。"
	if cached != "" {
		msg += "\n上次结果：\n" + cached
	}
	return msg + "\n请换一种做法：换工具、换参数，或直接输出决策 JSON 收尾。"
}

// loopAbortNotice 第 3 次重复调用时回给模型的硬停提示。
func loopAbortNotice(tool string, times int) string {
	return "【循环护栏·强制收尾】`" + tool + "` 已用相同参数重复调用 " + strconv.Itoa(times) +
		" 次且没有新结果，判定为死循环，本次调用已被拒绝。请立即停止调用工具，" +
		"基于已获得的信息直接输出决策 JSON；确实没有新信息可交付时用 no_reply。"
}
