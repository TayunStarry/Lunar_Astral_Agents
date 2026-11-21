package psyche

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
)

// 仓库地图（注意力 P1）：用"符号定义 → 谁在引用它"的图做一次 PageRank，
// 再按 token 预算挑出最重要的文件与符号。
// 符号图 + 图排序 + token 预算，但**不引 tree-sitter**：
// 直接复用 codeIndex 已有的符号表，引用靠词法扫描，零新依赖。
const (
	repoSingleFileBytes = 32 << 10 // 单份原文缓存上限：够数标识符，不把大文件整份留内存
	repoMapBudgetRunes  = 2400     // 地图的行数预算（约 900 token）
	planningMapRunes    = 1200     // 规划阶段注入的地图预算（约 450 token）
	repoMapMaxFiles     = 200      // 参与排序的文件上限，超出按最近改动截断
	repoMapSymbolsEach  = 6        // 每个文件列几个最常被引用的符号
)

// planningMapHint 给规划阶段一份缩小版文件地图：先知道房间里有什么，少走试错。
// 读不到索引就返回空，规划照常进行。
func (r *WorkRunner) planningMapHint(box *Sandbox) string {
	if box == nil {
		return ""
	}
	idx, err := r.ensureCodeIndex(box, "")
	if err != nil || idx == nil {
		return ""
	}
	return r.repoMap(idx, planningMapRunes)
}

var identRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]{3,}`)

type scoredRepoFile struct {
	path  string
	score float64
}

// repoMap 生成按相关度排序的工作区结构；预算用完就停，并告诉模型还剩多少文件。
func (r *WorkRunner) repoMap(idx *codeIndex, budget int) string {
	if idx == nil || len(idx.files) == 0 {
		return ""
	}
	if budget <= 0 {
		budget = repoMapBudgetRunes
	}
	files := idx.files
	if len(files) > repoMapMaxFiles {
		// 大仓库先按最近改动挑 200 个：PageRank 的候选集本身就该偏近期工作。
		files = append([]string{}, files...)
		sort.SliceStable(files, func(i, j int) bool {
			mi, mj := idx.outlines[files[i]].ModAt, idx.outlines[files[j]].ModAt
			if mi != mj {
				return mi > mj
			}
			return files[i] < files[j]
		})
		files = files[:repoMapMaxFiles]
	}

	// 定义表：符号名 → 定义所在文件（同名多定义取第一个；太短/太通用的名字不参与，避免噪声边）。
	defs := map[string]string{}
	for _, f := range files {
		fo := idx.outlines[f]
		if fo == nil {
			continue
		}
		for _, s := range fo.Symbols {
			if len([]rune(s.Name)) < 4 || commonIdent(s.Name) {
				continue
			}
			if _, ok := defs[s.Name]; !ok {
				defs[s.Name] = f
			}
		}
	}

	// 引用边：扫一遍每个文件的标识符，命中别的文件定义的符号就记一条边（带次数）。
	refs := map[string]map[string]int{}
	symCount := map[string]int{}
	for _, f := range files {
		text := r.rawFor(idx, f)
		if text == "" {
			continue
		}
		for _, tok := range identRe.FindAllString(text, -1) {
			owner, ok := defs[tok]
			if !ok {
				continue
			}
			symCount[tok]++
			if owner == f {
				continue
			}
			if refs[f] == nil {
				refs[f] = map[string]int{}
			}
			refs[f][owner]++
		}
	}

	rank := pageRank(files, refs, 12)
	scored := make([]scoredRepoFile, 0, len(files))
	for _, f := range files {
		scored = append(scored, scoredRepoFile{path: f, score: rank[f]})
	}
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		return scored[i].path < scored[j].path
	})

	var b strings.Builder
	fmt.Fprintf(&b, "工作区结构（%d 个文件，按被引用程度排）：\n", len(idx.files))
	used := len([]rune(b.String()))
	shown := 0
	for _, sf := range scored {
		line := formatRepoMapLine(idx, sf.path, symCount)
		need := len([]rune(line)) + 1
		if used+need > budget {
			break
		}
		b.WriteString(line + "\n")
		used += need
		shown++
	}
	if shown < len(files) {
		fmt.Fprintf(&b, "· …还有 %d 个文件（要定位具体符号用 find_symbol / find_references）\n", len(files)-shown)
	}
	if idx.truncated {
		b.WriteString("（文件太多，只索引了前 600 个）\n")
	}
	return strings.TrimSpace(b.String())
}

// formatRepoMapLine 一个文件一行：路径（语言，行数）：最常被引用的符号。
func formatRepoMapLine(idx *codeIndex, rel string, symCount map[string]int) string {
	fo := idx.outlines[rel]
	if fo == nil {
		return "· " + rel
	}
	line := fmt.Sprintf("· %s（%s，%d 行）", rel, fo.Lang, fo.Lines)
	names := topSymbolsByRefs(fo.Symbols, symCount, repoMapSymbolsEach)
	if names != "" {
		line += "：" + names
	}
	return line
}

// topSymbolsByRefs 按"全局被引用次数"挑符号；次数一样就按声明顺序。
func topSymbolsByRefs(symbols []codeSymbol, symCount map[string]int, max int) string {
	if len(symbols) == 0 || max <= 0 {
		return ""
	}
	ranked := make([]codeSymbol, len(symbols))
	copy(ranked, symbols)
	sort.SliceStable(ranked, func(i, j int) bool {
		ci, cj := symCount[ranked[i].Name], symCount[ranked[j].Name]
		if ci != cj {
			return ci > cj
		}
		return ranked[i].Start < ranked[j].Start
	})
	var names []string
	for _, s := range ranked {
		if s.Name == "" {
			continue
		}
		names = append(names, s.Name)
		if len(names) >= max {
			break
		}
	}
	return strings.Join(names, ", ")
}

// rawFor 取一份文件原文（截断到 repoSingleFileBytes），优先用缓存，避免重复读盘。
func (r *WorkRunner) rawFor(idx *codeIndex, rel string) string {
	abs, err := idx.box.Resolve(rel)
	if err != nil {
		return ""
	}
	info, err := os.Stat(abs)
	if err != nil {
		return ""
	}
	key := fmt.Sprintf("%s|%d|%d", abs, info.ModTime().UnixNano(), info.Size())
	r.indexMu.Lock()
	if r.rawCache != nil {
		if text, ok := r.rawCache[key]; ok {
			r.indexMu.Unlock()
			return text
		}
	}
	r.indexMu.Unlock()

	raw, err := os.ReadFile(abs)
	if err != nil || looksBinaryBytes(raw) {
		return ""
	}
	if len(raw) > repoSingleFileBytes {
		raw = raw[:repoSingleFileBytes]
	}
	text := string(raw)
	r.indexMu.Lock()
	if r.rawCache == nil {
		r.rawCache = map[string]string{}
	}
	r.rawCache[key] = text
	r.indexMu.Unlock()
	return text
}

// pageRank 在"文件 → 被引用文件"的图上跑 PageRank；悬挂节点（没有被引用）均分权重，
// 避免小仓库里排序全挤在同一个值上。
func pageRank(files []string, refs map[string]map[string]int, iterations int) map[string]float64 {
	n := len(files)
	rank := make(map[string]float64, n)
	if n == 0 {
		return rank
	}
	base := 1.0 / float64(n)
	for _, f := range files {
		rank[f] = base
	}
	const damping = 0.85
	outWeight := func(f string) int {
		sum := 0
		for _, c := range refs[f] {
			if c > 3 {
				c = 3 // 一个词出现几十次也别把权重全冲过去
			}
			sum += c
		}
		return sum
	}
	for it := 0; it < iterations; it++ {
		next := make(map[string]float64, n)
		dangling := 0.0
		for _, f := range files {
			if outWeight(f) == 0 {
				dangling += rank[f]
			}
		}
		for _, f := range files {
			next[f] = (1-damping)/float64(n) + damping*dangling/float64(n)
		}
		for _, f := range files {
			w := outWeight(f)
			if w == 0 {
				continue
			}
			for owner, c := range refs[f] {
				if c > 3 {
					c = 3
				}
				next[owner] += damping * rank[f] * float64(c) / float64(w)
			}
		}
		rank = next
	}
	return rank
}

// commonIdent 太通用的名字不参与图排序：它们几乎每个文件都有，只会把边搅浑。
func commonIdent(name string) bool {
	switch strings.ToLower(name) {
	case "main", "init", "run", "get", "set", "new", "add", "test", "tests",
		"string", "error", "result", "value", "name", "data", "file", "line", "type":
		return true
	}
	return false
}
