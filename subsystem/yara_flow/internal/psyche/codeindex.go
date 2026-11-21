package psyche

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// codeSymbol 一份大纲里的一个"看得见的定义"：函数、类型、变量、标题、JSON 键。
// 这是"函数注意力/引用注意力"的最小实现：先让模型看到结构，再决定读哪几行。
type codeSymbol struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Path   string `json:"path"`
	Start  int    `json:"start"`
	End    int    `json:"end"`
	Parent string `json:"parent,omitempty"`
}

// fileOutline 一个文件的结构缓存。
type fileOutline struct {
	Path    string
	Lang    string
	Size    int64
	ModAt   int64
	Lines   int
	Symbols []codeSymbol
}

type codeIndex struct {
	box       *Sandbox
	root      string
	isFile    bool
	files     []string
	outlines  map[string]*fileOutline
	truncated bool
}

const (
	maxIndexFiles     = 600
	maxIndexFileBytes = 512 << 10
)

var (
	jsSymbolRe = regexp.MustCompile(`(?m)^[ \t]*(?:export[ \t]+)?(?:default[ \t]+)?(?:async[ \t]+)?(function|class)[ \t]+([A-Za-z_$][A-Za-z0-9_$]*)`)
	jsVarRe    = regexp.MustCompile(`(?m)^[ \t]*(?:export[ \t]+)?(?:const|let|var)[ \t]+([A-Za-z_$][A-Za-z0-9_$]*)[ \t]*=`)
	mdHeadRe   = regexp.MustCompile(`(?m)^(#{1,6})[ \t]+(.+)$`)
)

// ensureCodeIndex 扫描工作区并刷新结构缓存；只解析文本/代码，不碰下载和临时目录。
// 缓存键带 mtime+size，文件没变就不重新解析。
func (r *WorkRunner) ensureCodeIndex(box *Sandbox, scope string) (*codeIndex, error) {
	if box == nil {
		return nil, fmt.Errorf("文件生活未启用")
	}
	root, err := box.Resolve(scope)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("路径不存在: %w", err)
	}

	idx := &codeIndex{box: box, root: root, outlines: map[string]*fileOutline{}}
	if !info.IsDir() {
		rel := box.rel(root)
		fo, ferr := r.refreshOutlineFile(box, root, rel)
		if ferr != nil {
			return nil, ferr
		}
		idx.isFile = true
		idx.files = []string{rel}
		idx.outlines[rel] = fo
		return idx, nil
	}

	r.indexMu.Lock()
	defer r.indexMu.Unlock()
	if r.indexCache == nil {
		r.indexCache = map[string]*fileOutline{}
	}
	walkErr := filepath.WalkDir(root, func(path string, d os.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		if d.IsDir() {
			if path == root {
				return nil
			}
			if skipIndexDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if len(idx.files) >= maxIndexFiles {
			idx.truncated = true
			return filepath.SkipAll
		}
		rel := box.rel(path)
		if !indexableFile(rel) {
			return nil
		}
		fi, ierr := d.Info()
		if ierr != nil || fi.Size() > maxIndexFileBytes {
			return nil
		}
		fo, ferr := r.refreshOutlineFileLocked(box, path, rel, fi)
		if ferr != nil {
			return nil
		}
		idx.files = append(idx.files, rel)
		idx.outlines[rel] = fo
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	sort.Strings(idx.files)
	return idx, nil
}

// refreshOutlineFileLocked 调用方已持有 indexMu。
func (r *WorkRunner) refreshOutlineFileLocked(box *Sandbox, abs, rel string, info os.FileInfo) (*fileOutline, error) {
	if r.indexCache == nil {
		r.indexCache = map[string]*fileOutline{}
	}
	// 用绝对路径做键：不同任务工作区里的同名文件不能互相污染缓存。
	key := fmt.Sprintf("%s|%d|%d", abs, info.ModTime().UnixNano(), info.Size())
	if fo, ok := r.indexCache[key]; ok {
		return fo, nil
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	if looksBinaryBytes(raw) {
		return nil, fmt.Errorf("二进制文件")
	}
	fo := buildOutline(rel, raw)
	r.indexCache[key] = fo
	// 原文也留一份（截断），仓库地图的引用排序要用；不重复读盘。
	if r.rawCache == nil {
		r.rawCache = map[string]string{}
	}
	text := string(raw)
	if len(raw) > repoSingleFileBytes {
		text = string(raw[:repoSingleFileBytes])
	}
	r.rawCache[key] = text
	if len(r.rawCache) > 600 {
		for k := range r.rawCache {
			delete(r.rawCache, k)
			if len(r.rawCache) <= 500 {
				break
			}
		}
	}
	// 缓存只留最近 1200 个键，避免长期运行越积越多。
	if len(r.indexCache) > 1200 {
		for k := range r.indexCache {
			delete(r.indexCache, k)
			if len(r.indexCache) <= 1000 {
				break
			}
		}
	}
	return fo, nil
}

func (r *WorkRunner) refreshOutlineFile(box *Sandbox, abs, rel string) (*fileOutline, error) {
	info, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	r.indexMu.Lock()
	defer r.indexMu.Unlock()
	return r.refreshOutlineFileLocked(box, abs, rel, info)
}

func skipIndexDir(name string) bool {
	switch strings.ToLower(name) {
	case ".git", ".trash", ".yara", "node_modules", "vendor", "dist", "build", "bin",
		"tmp", "downloads", "tasks":
		return true
	}
	return strings.HasPrefix(name, ".")
}

func indexableFile(rel string) bool {
	switch strings.ToLower(filepath.Ext(rel)) {
	case ".go", ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs",
		".md", ".markdown", ".txt", ".json", ".yaml", ".yml",
		".java", ".c", ".h", ".cc", ".cpp", ".hpp", ".rs", ".rb", ".php", ".sh", ".ps1":
		return true
	}
	return false
}

func buildOutline(rel string, raw []byte) *fileOutline {
	lang := langForExt(filepath.Ext(rel))
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	fo := &fileOutline{Path: rel, Lang: lang, Size: int64(len(raw)), Lines: len(lines)}
	switch lang {
	case "go":
		fo.Symbols = outlineGo(rel, raw)
	case "js":
		fo.Symbols = outlineBrace(rel, lines)
	case "markdown":
		fo.Symbols = outlineMarkdown(rel, lines)
	case "json":
		fo.Symbols = outlineJSON(rel, raw)
	}
	if len(fo.Symbols) > 0 {
		fillEnds(fo.Symbols, len(lines))
	}
	return fo
}

func langForExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".go":
		return "go"
	case ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs":
		return "js"
	case ".md", ".markdown":
		return "markdown"
	case ".json":
		return "json"
	default:
		return "text"
	}
}

func outlineGo(rel string, raw []byte) []codeSymbol {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, rel, raw, 0)
	if f == nil {
		return nil
	}
	_ = err // 部分文件有语法错也保留能解析出来的声明
	var out []codeSymbol
	add := func(name, kind, parent string, node ast.Node) {
		if strings.TrimSpace(name) == "" {
			return
		}
		out = append(out, codeSymbol{
			Name: name, Kind: kind, Path: rel, Parent: parent,
			Start: fset.Position(node.Pos()).Line,
			End:   fset.Position(node.End()).Line,
		})
	}
	for _, d := range f.Decls {
		switch n := d.(type) {
		case *ast.FuncDecl:
			kind, parent := "func", ""
			if n.Recv != nil && len(n.Recv.List) > 0 {
				kind = "method"
				parent = exprTypeName(n.Recv.List[0].Type)
			}
			add(n.Name.Name, kind, parent, n)
		case *ast.GenDecl:
			for _, spec := range n.Specs {
				switch sp := spec.(type) {
				case *ast.TypeSpec:
					kind := "type"
					switch sp.Type.(type) {
					case *ast.StructType:
						kind = "struct"
					case *ast.InterfaceType:
						kind = "interface"
					}
					add(sp.Name.Name, kind, "", sp)
				case *ast.ValueSpec:
					kind := "var"
					if n.Tok == token.CONST {
						kind = "const"
					}
					for _, name := range sp.Names {
						add(name.Name, kind, "", sp)
					}
				}
			}
		}
	}
	return out
}

func exprTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return exprTypeName(t.X)
	case *ast.SelectorExpr:
		return t.Sel.Name
	case *ast.IndexExpr:
		return exprTypeName(t.X)
	case *ast.IndexListExpr:
		return exprTypeName(t.X)
	}
	return ""
}

func outlineBrace(rel string, lines []string) []codeSymbol {
	var out []codeSymbol
	text := joinLines(lines)
	for _, m := range jsSymbolRe.FindAllStringSubmatchIndex(text, -1) {
		kind := "func"
		if strings.EqualFold(text[m[2]:m[3]], "class") {
			kind = "class"
		}
		start := lineOfOffset(text, m[0])
		out = append(out, codeSymbol{
			Name: text[m[4]:m[5]], Kind: kind, Path: rel,
			Start: start, End: braceBlockEnd(lines, start),
		})
	}
	for _, m := range jsVarRe.FindAllStringSubmatchIndex(text, -1) {
		start := lineOfOffset(text, m[0])
		out = append(out, codeSymbol{
			Name: text[m[2]:m[3]], Kind: "var", Path: rel,
			Start: start, End: braceBlockEnd(lines, start),
		})
	}
	return out
}

func outlineMarkdown(rel string, lines []string) []codeSymbol {
	var out []codeSymbol
	for i, line := range lines {
		if m := mdHeadRe.FindStringSubmatch(line); m != nil {
			out = append(out, codeSymbol{
				Name:  strings.TrimSpace(m[2]),
				Kind:  "heading" + fmt.Sprintf("%d", len(m[1])),
				Path:  rel,
				Start: i + 1,
				End:   i + 1,
			})
		}
	}
	return out
}

func outlineJSON(rel string, raw []byte) []codeSymbol {
	// 只列顶层键；不为了行号去重新扫一遍原文。
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]codeSymbol, 0, len(keys))
	for _, k := range keys {
		out = append(out, codeSymbol{Name: k, Kind: "key", Path: rel})
	}
	return out
}

// fillEnds 给没有精确结束行的语言补上"下一个定义前一行"。
func fillEnds(symbols []codeSymbol, totalLines int) {
	for i := range symbols {
		if symbols[i].End > 0 {
			continue
		}
		if i+1 < len(symbols) && symbols[i+1].Start > symbols[i].Start {
			symbols[i].End = symbols[i+1].Start - 1
		} else {
			symbols[i].End = totalLines
		}
		if symbols[i].End < symbols[i].Start {
			symbols[i].End = symbols[i].Start
		}
	}
}

func braceBlockEnd(lines []string, startLine int) int {
	depth := 0
	seen := false
	for i := startLine - 1; i < len(lines); i++ {
		for _, r := range lines[i] {
			switch r {
			case '{':
				depth++
				seen = true
			case '}':
				depth--
			}
		}
		if seen && depth <= 0 {
			return i + 1
		}
	}
	return startLine
}

func joinLines(lines []string) string { return strings.Join(lines, "\n") }

func lineOfOffset(text string, offset int) int {
	if offset <= 0 {
		return 1
	}
	return strings.Count(text[:offset], "\n") + 1
}

// ---------- 给模型用的三个只读工具 ----------

// execOutlineFile 看单个文件的结构，或整个工作区的文件地图。
func (r *WorkRunner) execOutlineFile(box *Sandbox, scope string) (string, bool) {
	idx, err := r.ensureCodeIndex(box, scope)
	if err != nil {
		return err.Error(), false
	}
	if idx.isFile {
		return formatFileOutline(idx.outlines[idx.files[0]]), true
	}
	if len(idx.files) == 0 {
		return "这里没有可索引的文本/代码文件", true
	}
	// 用引用图 + PageRank 排序并按预算截断：比"按文件名排的前 20 个"更能指向该改的文件。
	if out := r.repoMap(idx, repoMapBudgetRunes); out != "" {
		return out, true
	}
	return "这里没有可索引的文本/代码文件", true
}

// execFindSymbol 按名字找定义（函数/类/方法/变量/标题）。
func (r *WorkRunner) execFindSymbol(box *Sandbox, name, scope string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "没给要查的符号名", false
	}
	idx, err := r.ensureCodeIndex(box, scope)
	if err != nil {
		return err.Error(), false
	}
	lower := strings.ToLower(name)
	type hit struct {
		sym   codeSymbol
		exact bool
	}
	var hits []hit
	for _, f := range idx.files {
		for _, s := range idx.outlines[f].Symbols {
			exact := strings.EqualFold(s.Name, name)
			if !exact && !strings.Contains(strings.ToLower(s.Name), lower) {
				continue
			}
			hits = append(hits, hit{sym: s, exact: exact})
		}
	}
	if len(hits) == 0 {
		return "没找到“" + name + "”的定义；可以换 find_references 或 search_text 试试。", true
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].exact != hits[j].exact {
			return hits[i].exact
		}
		if hits[i].sym.Path != hits[j].sym.Path {
			return hits[i].sym.Path < hits[j].sym.Path
		}
		return hits[i].sym.Start < hits[j].sym.Start
	})
	var b strings.Builder
	fmt.Fprintf(&b, "找到 %d 处定义：\n", len(hits))
	for i, h := range hits {
		if i >= 20 {
			fmt.Fprintf(&b, "…还有 %d 处\n", len(hits)-i)
			break
		}
		b.WriteString(h.sym.Path + ":" + formatSymbolLine(h.sym) + "\n")
	}
	return strings.TrimSpace(b.String()), true
}

// execFindReferences 找这个符号在哪些文件/行出现，用来判断改一处会影响哪里。
func (r *WorkRunner) execFindReferences(box *Sandbox, name, scope string, maxHits int) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "没给要查的符号名", false
	}
	if maxHits <= 0 || maxHits > 50 {
		maxHits = 20
	}
	idx, err := r.ensureCodeIndex(box, scope)
	if err != nil {
		return err.Error(), false
	}
	var re *regexp.Regexp
	if isIdentifierName(name) {
		re = regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\b`)
	}
	defs := map[string]bool{}
	for _, f := range idx.files {
		for _, s := range idx.outlines[f].Symbols {
			if s.Start > 0 {
				defs[fmt.Sprintf("%s:%d", f, s.Start)] = true
			}
		}
	}
	var hits []string
	scanned := 0
	for _, f := range idx.files {
		if len(hits) >= maxHits || scanned >= 200000 {
			break
		}
		abs, aerr := box.Resolve(f)
		if aerr != nil {
			continue
		}
		info, ierr := os.Stat(abs)
		if ierr != nil || info.Size() > maxIndexFileBytes {
			continue
		}
		raw, rerr := os.ReadFile(abs)
		if rerr != nil || looksBinaryBytes(raw) {
			continue
		}
		for i, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
			scanned++
			matched := false
			if re != nil {
				matched = re.MatchString(line)
			} else {
				matched = strings.Contains(line, name)
			}
			if !matched {
				continue
			}
			trimmed := strings.TrimSpace(line)
			if isCommentLine(trimmed) {
				continue
			}
			tag := ""
			if defs[fmt.Sprintf("%s:%d", f, i+1)] {
				tag = " [定义]"
			}
			hits = append(hits, fmt.Sprintf("%s:%d: %s%s", f, i+1, truncateRunes(trimmed, 120), tag))
			if len(hits) >= maxHits {
				break
			}
		}
	}
	if len(hits) == 0 {
		return "没找到“" + name + "”的引用。", true
	}
	return "引用（最多 " + fmt.Sprintf("%d", maxHits) + " 条）：\n" + strings.Join(hits, "\n"), true
}

func formatFileOutline(fo *fileOutline) string {
	if fo == nil {
		return "没有这个文件的大纲"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s（%s，%d 行）\n", fo.Path, fo.Lang, fo.Lines)
	if len(fo.Symbols) == 0 {
		b.WriteString("没有可列出的定义；用 read_file 看内容。")
		return b.String()
	}
	for i, s := range fo.Symbols {
		if i >= 80 {
			fmt.Fprintf(&b, "…还有 %d 个符号\n", len(fo.Symbols)-i)
			break
		}
		b.WriteString(formatSymbolLine(s) + "\n")
	}
	return strings.TrimSpace(b.String())
}

func formatSymbolLine(s codeSymbol) string {
	name := s.Name
	if s.Parent != "" {
		name = s.Parent + "." + s.Name
	}
	if s.Start > 0 && s.End > s.Start {
		return fmt.Sprintf("%5d-%-5d %-9s %s", s.Start, s.End, s.Kind, name)
	}
	if s.Start > 0 {
		return fmt.Sprintf("%5d       %-9s %s", s.Start, s.Kind, name)
	}
	return fmt.Sprintf("%-9s %s", s.Kind, name)
}

func topSymbolNames(symbols []codeSymbol, max int) string {
	var names []string
	for _, s := range symbols {
		if s.Kind == "heading1" || s.Kind == "heading2" || s.Kind == "key" {
			continue
		}
		if s.Name == "" {
			continue
		}
		names = append(names, s.Name)
		if len(names) >= max {
			break
		}
	}
	return strings.Join(names, "、")
}

func isIdentifierName(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if r == '_' || r == '$' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}

func isCommentLine(s string) bool {
	for _, p := range []string{"//", "#", "/*", "*", "--", "<!--", ";"} {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}
