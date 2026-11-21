package psyche

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"YaraFlow/internal/paths"
)

// 家目录分区（物理路径，不再做逻辑映射）：
//
//	life/notes       她自己的笔记
//	life/downloads   她自己下载的东西
//	life/projects    她自己发起的项目（愿望项目）
//	office/tasks     群聊委托的一次性任务工作区
//	office/projects  群里委托的项目（project.json 记 group_id）
//	office/tmp       打包/解压的临时文件
//	office/skills    办公用的模式库
const (
	dirLifeNotes      = "life/notes"
	dirLifeDownloads  = "life/downloads"
	dirLifeProjects   = "life/projects"
	dirOfficeTasks    = "office/tasks"
	dirOfficeProjects = "office/projects"
	dirOfficeTmp      = "office/tmp"
	dirOfficeSkills   = "office/skills"
)

// Sandbox 是她自己的家目录：下载、解压、翻文件都只能在这里面发生。
// 下载/解压走 argv 命令（不经过 shell），避免分号、管道、命令替换这类注入。
type Sandbox struct {
	home             string
	terminal         bool
	maxDownloadBytes int64
	// skipHopValidation 关闭下载重定向的逐跳校验（默认 false=开启，配置项可回退）。
	skipHopValidation bool
	// 根沙箱用 life/office 里的固定目录；任务/项目子沙箱用自己根下的 downloads/tmp/notes。
	downloadsDir string
	tmpDir       string
	notesDir     string
	// prefix 是子沙箱相对最外层家目录的位置（如 office/tasks/17、life/projects/xxx），
	// 用来容忍模型把工作目录前缀又写一遍的路径，并在报错时告诉它"你现在在哪"。
	prefix string
}

// FileEntry 目录里的一项，供工具返回给模型看。
type FileEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Dir   bool   `json:"dir"`
	Size  int64  `json:"size"`
	ModAt int64  `json:"mod_at"`
}

func NewSandbox(home string, maxDownloadMB int, terminal bool) *Sandbox {
	if strings.TrimSpace(home) == "" {
		home = paths.Join("data", "agent_home")
	}
	// 统一存绝对路径：下载时 curl 的工作目录是 downloads/，相对路径会拼成嵌套目录写不进去。
	// 同时解开 junction/符号链接，让"根"只有一个规范口径（否则比较时两边口径不同）。
	home = CanonicalPath(home)
	if maxDownloadMB <= 0 {
		maxDownloadMB = 50
	}
	home = filepath.Clean(home)
	// 老的平铺家目录（notes/downloads/tasks/projects/tmp/skills 都在根上）一次性搬到
	// life/ 和 office/；搬完根上就没有这些目录了，之后再启动自然不再动。
	migrateHomeLayout(home)
	return &Sandbox{
		home:             home,
		terminal:         terminal,
		maxDownloadBytes: int64(maxDownloadMB) << 20,
		downloadsDir:     filepath.Join(home, filepath.FromSlash(dirLifeDownloads)),
		tmpDir:           filepath.Join(home, filepath.FromSlash(dirOfficeTmp)),
		notesDir:         filepath.Join(home, filepath.FromSlash(dirLifeNotes)),
	}
}

// SetSkipDownloadHopValidation 设置是否跳过下载重定向的逐跳校验（默认 false=不跳过）。
func (s *Sandbox) SetSkipDownloadHopValidation(skip bool) {
	if s != nil {
		s.skipHopValidation = skip
	}
}

// NewWorkspaceSandbox 以用户选定的办公区为根创建任务沙箱。
// 读写都只能落在这个目录里；下载/临时/笔记放在 .yaraflow/ 下，避免污染用户目录根。
func NewWorkspaceSandbox(root string, maxDownloadMB int, terminal bool) *Sandbox {
	abs := CanonicalPath(root)
	if maxDownloadMB <= 0 {
		maxDownloadMB = 50
	}
	return &Sandbox{
		home:             abs,
		terminal:         terminal,
		maxDownloadBytes: int64(maxDownloadMB) << 20,
		downloadsDir:     filepath.Join(abs, ".yaraflow", "downloads"),
		tmpDir:           filepath.Join(abs, ".yaraflow", "tmp"),
		notesDir:         filepath.Join(abs, ".yaraflow", "notes"),
	}
}

// migrateHomeLayout 把平铺目录搬进 life/office，并按“谁发起的”拆 projects：
// wish_id>0（她自己的愿望项目）→ life/projects；group_id 非空（群里的项目）→ office/projects。
// 目标已存在就合并子项，不覆盖。
func migrateHomeLayout(home string) {
	moves := []struct{ from, to string }{
		{"notes", dirLifeNotes},
		{"downloads", dirLifeDownloads},
		{"skills", dirOfficeSkills},
		{"tmp", dirOfficeTmp},
		{"tasks", dirOfficeTasks},
	}
	for _, m := range moves {
		moveDir(filepath.Join(home, m.from), filepath.Join(home, filepath.FromSlash(m.to)))
	}
	migrateProjects(filepath.Join(home, "projects"), home)
}

func migrateProjects(src, home string) {
	info, err := os.Stat(src)
	if err != nil || !info.IsDir() {
		return
	}
	entries, rerr := os.ReadDir(src)
	if rerr != nil {
		return
	}
	for _, e := range entries {
		from := filepath.Join(src, e.Name())
		root := dirLifeProjects
		if e.IsDir() {
			if group := projectGroupOf(from); group != "" {
				root = dirOfficeProjects
			}
		}
		moveDir(from, filepath.Join(home, filepath.FromSlash(root), e.Name()))
	}
	_ = os.Remove(src)
}

// projectGroupOf 直接读 project.json，判断这个项目属于谁。
func projectGroupOf(dir string) (group string) {
	raw, err := os.ReadFile(filepath.Join(dir, "project.json"))
	if err != nil {
		return ""
	}
	var meta struct {
		GroupID string `json:"group_id"`
	}
	if json.Unmarshal(raw, &meta) != nil {
		return ""
	}
	return strings.TrimSpace(meta.GroupID)
}

// moveDir 搬目录：目标不存在就整体 Rename，目标已存在就逐个合并子项，不覆盖同名。
func moveDir(src, dst string) {
	info, err := os.Stat(src)
	if err != nil || !info.IsDir() {
		return
	}
	if _, err := os.Stat(dst); os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err == nil {
			if os.Rename(src, dst) == nil {
				return
			}
		}
	}
	_ = os.MkdirAll(dst, 0o755)
	entries, rerr := os.ReadDir(src)
	if rerr != nil {
		return
	}
	for _, e := range entries {
		from := filepath.Join(src, e.Name())
		to := filepath.Join(dst, e.Name())
		if _, serr := os.Stat(to); serr == nil {
			if e.IsDir() {
				moveDir(from, to)
			}
			continue
		}
		if os.Rename(from, to) != nil {
			if copyPath(from, to) == nil {
				_ = os.RemoveAll(from)
			}
		}
	}
	_ = os.Remove(src)
}

// copyPath 是 Rename 失败时的兜底（比如文件被占用）：目录递归复制，文件按字节复制。
func copyPath(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		if err := os.MkdirAll(dst, 0o755); err != nil {
			return err
		}
		entries, rerr := os.ReadDir(src)
		if rerr != nil {
			return rerr
		}
		for _, e := range entries {
			if err := copyPath(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
				return err
			}
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	data, rerr := os.ReadFile(src)
	if rerr != nil {
		return rerr
	}
	return os.WriteFile(dst, data, info.Mode())
}

func (s *Sandbox) DownloadsDir() string { return s.downloadsDir }
func (s *Sandbox) TmpDir() string       { return s.tmpDir }
func (s *Sandbox) NotesDir() string     { return s.notesDir }

func (s *Sandbox) ensure() error {
	for _, dir := range []string{s.DownloadsDir(), s.TmpDir(), s.NotesDir()} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("创建家目录失败: %w", err)
		}
	}
	return nil
}

// Resolve 把相对路径解析到家目录内；绝对路径也只接受家目录里面的。
func (s *Sandbox) Resolve(rel string) (string, error) {
	if s == nil || !s.terminal {
		return "", fmt.Errorf("文件生活未启用")
	}
	rel = strings.TrimSpace(rel)
	rel = strings.TrimPrefix(rel, "./")
	// 模型常常把工作目录前缀又写一遍（例如在 office/tasks/17 里写 office/tasks/17/main.js），
	// 这里容忍一次；stripPrefix 之后仍是沙箱内相对路径。
	rel = s.stripPrefix(rel)
	var p string
	if rel == "" {
		p = s.home
	} else if filepath.IsAbs(rel) {
		p = filepath.Clean(rel)
	} else {
		p = filepath.Join(s.home, rel)
	}
	homeAbs, err := filepath.Abs(s.home)
	if err != nil {
		return "", err
	}
	pAbs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if !pathWithin(homeAbs, pAbs) {
		return "", fmt.Errorf("只能在自己的家目录里操作")
	}
	// 从目标向上找"最近真实存在的祖先"逐级解析：不能只查一层父目录，
	// 否则 link/new/x 这种"父目录还不存在"的路径会跳过符号链接检查。
	if err := validateContained(homeAbs, pAbs); err != nil {
		return "", err
	}
	return pAbs, nil
}

// CanonicalPath 返回规范化绝对路径：解开 junction/符号链接。
// 路径不存在时退回词法绝对路径（EvalSymlinks 需要目标存在）。
func CanonicalPath(p string) string {
	abs, err := filepath.Abs(strings.TrimSpace(p))
	if err != nil || strings.TrimSpace(p) == "" {
		abs = p
	}
	abs = filepath.Clean(abs)
	if resolved, rerr := filepath.EvalSymlinks(abs); rerr == nil {
		abs = filepath.Clean(resolved)
	}
	// Windows 的 EvalSymlinks 不解析 junction，这里再把重解析点逐个解开。
	return resolveReparseChain(abs)
}

// resolveReparseChain 沿着重解析点（junction/符号链接）逐级解到真实路径。
// 目标不存在时保留词法路径（EvalSymlinks 需要目标存在）。
func resolveReparseChain(p string) string {
	for i := 0; i < 32 && isReparsePoint(p); i++ {
		target, err := os.Readlink(p)
		if err != nil {
			break
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(p), target)
		}
		p = filepath.Clean(target)
		if resolved, rerr := filepath.EvalSymlinks(p); rerr == nil {
			p = filepath.Clean(resolved)
		}
	}
	return p
}

// validateContained 校验 p 的最近存在祖先：解析链接后必须仍在 home 内。
// 允许根内的符号链接/OneDrive 占位文件（解析后仍在根内），拒绝任何指向根外的重解析点。
func validateContained(home, p string) error {
	cur := filepath.Clean(p)
	for {
		if !pathWithin(home, cur) {
			// 已经越过 home：说明 home 自己还没建出来（子沙箱首次写入就是这种）。
			// home 的规范化在创建沙箱时已经做过，这里不再追它上面的祖先，
			// 否则会把"根不存在"误判成越界（既有子沙箱用例就是这样挂的）。
			return nil
		}
		_, err := os.Lstat(cur)
		if err == nil {
			// Windows 上 EvalSymlinks 不解析 junction，统一用 CanonicalPath。
			resolved := CanonicalPath(cur)
			if !pathWithin(home, resolved) {
				if isReparsePoint(cur) {
					return fmt.Errorf("这个路径包含指向家目录外的符号链接/重解析点")
				}
				return fmt.Errorf("这个路径跳出了家目录")
			}
			return nil
		}
		if !os.IsNotExist(err) {
			return fmt.Errorf("检查路径失败: %v", err)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return fmt.Errorf("这个路径跳出了家目录")
		}
		cur = parent
	}
}

// stripPrefix 去掉重复写的工作目录前缀；嵌套子沙箱的 prefix 已经是完整相对路径。
func (s *Sandbox) stripPrefix(rel string) string {
	prefix := strings.Trim(strings.TrimSpace(s.prefix), "/")
	if prefix == "" || rel == "" {
		return rel
	}
	norm := filepath.ToSlash(strings.TrimPrefix(rel, "./"))
	if norm == prefix {
		return ""
	}
	if strings.HasPrefix(norm, prefix+"/") {
		return strings.TrimPrefix(norm, prefix+"/")
	}
	return rel
}

// FileKind 按文件头判断真实类型：服务器给的扩展名经常是错的
// （阁主发的 Lunar_Astral_Agents 其实是 exe，却被存成了 .zip，tar 只报 Header CRC）；
// 群文件落到 life/downloads 时又常是哈希名（没有扩展名），这里顺便识别音频/图片，
// 免得她守着一堆 20KB 的无名文件不知道哪个是 audio(4).wav（任务 #40）。
func (s *Sandbox) FileKind(rel string) string {
	p, err := s.Resolve(rel)
	if err != nil {
		return ""
	}
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	head := make([]byte, 16)
	n, _ := f.Read(head)
	head = head[:n]
	switch {
	case len(head) >= 2 && head[0] == 'M' && head[1] == 'Z':
		return "exe"
	case len(head) >= 4 && string(head[:4]) == "PK\x03\x04":
		return "zip"
	case len(head) >= 5 && string(head[:5]) == "%PDF-":
		return "pdf"
	case len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WAVE":
		return "wav"
	case len(head) >= 4 && string(head[:4]) == "OggS":
		return "ogg"
	case len(head) >= 4 && string(head[:4]) == "fLaC":
		return "flac"
	case len(head) >= 3 && string(head[:3]) == "ID3":
		return "mp3"
	case len(head) >= 2 && head[0] == 0xFF && head[1] == 0xD8:
		return "jpg"
	case len(head) >= 8 && string(head[:8]) == "\x89PNG\r\n\x1a\n":
		return "png"
	}
	return ""
}

// missingErr 统一的"路径不存在"提示：说清当前站在哪、路径该怎么写，
// 别把 OS 原文（open ...: The system cannot find the path specified）直接丢给模型。
func (s *Sandbox) missingErr(rel string) error {
	where := s.Where()
	if strings.TrimSpace(rel) == "" {
		return fmt.Errorf("这里什么都没有：%s 不存在", where)
	}
	return fmt.Errorf("找不到 %s（你现在在 %s；列目录用 list_files，路径直接写文件名或相对路径，不用再写这个前缀）",
		strings.TrimSpace(rel), where)
}

// Where 当前视角的根，给报错用：让模型知道自己站在哪、路径该怎么写。
func (s *Sandbox) Where() string {
	if s == nil || strings.TrimSpace(s.prefix) == "" {
		return "家目录"
	}
	return strings.Trim(s.prefix, "/")
}

// Sub 返回一个以家目录内某个子目录为根的新沙箱。
// 办公任务/项目用它以自己的根为视角工作；下载/临时/笔记目录也落在子根里，互不串。
func (s *Sandbox) Sub(root string) (*Sandbox, error) {
	p, err := s.Resolve(root)
	if err != nil {
		return nil, err
	}
	// 子沙箱的根也必须规范化（解开 junction/符号链接），
	// 否则执行侧校验用解析后的路径、外层用词法路径，两边口径不同会导致 junction 工作区不可用。
	abs := CanonicalPath(p)
	// prefix 相对最外层家目录：嵌套 Sub 时把外层前缀接上。
	rel := filepath.ToSlash(s.rel(abs))
	if rel == "." || rel == "" {
		rel = ""
	}
	if base := strings.Trim(s.prefix, "/"); base != "" && rel != "" {
		rel = base + "/" + rel
	}
	return &Sandbox{
		home:             abs,
		terminal:         s.terminal,
		maxDownloadBytes: s.maxDownloadBytes,
		downloadsDir:     filepath.Join(abs, "downloads"),
		tmpDir:           filepath.Join(abs, "tmp"),
		notesDir:         filepath.Join(abs, "notes"),
		prefix:           rel,
	}, nil
}

func pathWithin(root, p string) bool {
	root = filepath.Clean(root)
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" {
		// Windows 盘符大小写不敏感；EvalSymlinks 会把 f:\ 规范成 F:\，不能按字节比较。
		root = strings.ToLower(root)
		p = strings.ToLower(p)
	}
	if p == root {
		return true
	}
	return strings.HasPrefix(p, root+string(os.PathSeparator))
}

func (s *Sandbox) rel(p string) string {
	homeAbs, err := filepath.Abs(s.home)
	if err == nil {
		if r, rerr := filepath.Rel(homeAbs, p); rerr == nil {
			return filepath.ToSlash(r)
		}
	}
	return filepath.ToSlash(p)
}

// RelPath 把绝对路径换回沙箱内的相对路径。
func (s *Sandbox) RelPath(p string) string { return s.rel(p) }

// Delete 删除她自己家目录里的文件或目录。目录需要 recursive=true。
// 家目录本身不能删，路径必须经过 Resolve，防止越界。
func (s *Sandbox) Delete(rel string, recursive bool) (string, int, int64, error) {
	if s == nil || !s.terminal {
		return "", 0, 0, fmt.Errorf("文件生活未启用")
	}
	rel = strings.TrimSpace(rel)
	if rel == "" || rel == "." || rel == "/" {
		return "", 0, 0, fmt.Errorf("要删哪一项？给我一个家目录里的相对路径")
	}
	abs, err := s.Resolve(rel)
	if err != nil {
		return "", 0, 0, err
	}
	if filepath.Clean(abs) == filepath.Clean(s.home) {
		return "", 0, 0, fmt.Errorf("家目录本身不能删，只能删里面的东西")
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", 0, 0, fmt.Errorf("这个路径已经不存在了")
	}

	var (
		count int
		bytes int64
	)
	if info.IsDir() {
		if !recursive {
			entries, _ := os.ReadDir(abs)
			if len(entries) > 0 {
				return "", 0, 0, fmt.Errorf("目录不是空的；确定要整个删掉就把 recursive 设为 true")
			}
		}
		_ = filepath.WalkDir(abs, func(path string, d os.DirEntry, werr error) error {
			if werr != nil || d.IsDir() {
				return nil
			}
			if fi, e := d.Info(); e == nil {
				count++
				bytes += fi.Size()
			}
			return nil
		})
		if err := os.RemoveAll(abs); err != nil {
			return "", 0, 0, fmt.Errorf("删除失败: %w", err)
		}
		return rel, count, bytes, nil
	}

	bytes = info.Size()
	if err := os.Remove(abs); err != nil {
		return "", 0, 0, fmt.Errorf("删除失败: %w", err)
	}
	return rel, 1, bytes, nil
}

// ListDir 列出目录内容（默认家目录），按修改时间倒序。
func (s *Sandbox) ListDir(rel string, limit int) ([]FileEntry, error) {
	p, err := s.Resolve(rel)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, s.missingErr(rel)
		}
		return nil, fmt.Errorf("列目录失败: %w", err)
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	out := make([]FileEntry, 0, len(entries))
	for _, e := range entries {
		// tmp/harness 是框架自己的会话记录，不给模型看（见 hiddenFromModel）。
		if hiddenFromModel(s.rel(filepath.Join(p, e.Name()))) {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		out = append(out, FileEntry{
			Name:  e.Name(),
			Path:  s.rel(filepath.Join(p, e.Name())),
			Dir:   e.IsDir(),
			Size:  info.Size(),
			ModAt: info.ModTime().Unix(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModAt > out[j].ModAt })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

const maxReadBytes = 512 << 10

// ReadText 读取家目录内的文本文件；二进制直接拒绝，超大文本只返回开头一段。
func (s *Sandbox) ReadText(rel string, maxChars int) (string, error) {
	p, err := s.Resolve(rel)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(p)
	if err != nil {
		return "", s.missingErr(rel)
	}
	if info.IsDir() {
		return "", fmt.Errorf("这是目录，不是文件（用 list_files 看里面有什么）")
	}
	if maxChars <= 0 || maxChars > 8000 {
		maxChars = 8000
	}
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	// 只读开头一段：既能判断二进制，又不会为了一个几 MB 的文本把整份塞进内存。
	data, err := io.ReadAll(io.LimitReader(f, maxReadBytes))
	if err != nil {
		return "", err
	}
	if looksBinaryBytes(data) {
		return "", fmt.Errorf("这是二进制文件，读不出文字；如果是压缩包，用 list_archive / extract_archive 看里面有什么")
	}
	text := truncateRunes(string(data), maxChars)
	if info.Size() > maxReadBytes {
		text += fmt.Sprintf("\n…（文件较大，只读了开头 %d KB）", maxReadBytes>>10)
	}
	return text, nil
}

func looksBinaryBytes(body []byte) bool {
	n := len(body)
	if n > 4096 {
		n = 4096
	}
	if n == 0 {
		return false
	}
	bad := 0
	for _, b := range body[:n] {
		if b == 0 {
			return true
		}
		if b < 0x09 || (b > 0x0d && b < 0x20) {
			bad++
		}
	}
	return bad*20 > n
}

const maxWriteBytes = 256 << 10

// WriteText 在她自己的家目录里写/追加一个文本文件（笔记、大纲、草稿）。
// 不允许写可执行文件和二进制内容，父目录会自动创建。
func (s *Sandbox) WriteText(rel, content string, appendMode bool) (string, int, error) {
	if s == nil || !s.terminal {
		return "", 0, fmt.Errorf("文件生活未启用")
	}
	if strings.TrimSpace(rel) == "" {
		return "", 0, fmt.Errorf("没给要写的路径")
	}
	p, err := s.Resolve(rel)
	if err != nil {
		return "", 0, err
	}
	if st, serr := os.Stat(p); serr == nil && st.IsDir() {
		return "", 0, fmt.Errorf("这是目录，不是文件")
	}
	if isBlockedBinaryName(p) {
		return "", 0, fmt.Errorf("不能写二进制可执行文件")
	}
	data := []byte(content)
	if len(data) > maxWriteBytes {
		return "", 0, fmt.Errorf("内容太长（%d KB），先拆开写", len(data)/1024)
	}
	if looksBinaryBytes(data) {
		return "", 0, fmt.Errorf("要写的内容里有二进制字符")
	}
	if err := s.ensure(); err != nil {
		return "", 0, err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", 0, fmt.Errorf("创建目录失败: %w", err)
	}
	flags := os.O_CREATE | os.O_WRONLY
	if appendMode {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(p, flags, 0o644)
	if err != nil {
		return "", 0, fmt.Errorf("写文件失败: %w", err)
	}
	defer f.Close()
	n, err := f.Write(data)
	if err != nil {
		return "", 0, fmt.Errorf("写文件失败: %w", err)
	}
	return s.rel(p), n, nil
}

// isBlockedBinaryName 只拒绝真正的二进制可执行文件。
// .js/.sh/.bat 这些是源码，她写出来是正常需求；沙箱里也没有执行工具。
func isBlockedBinaryName(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".exe", ".dll", ".msi", ".scr", ".com", ".sys", ".drv", ".ocx", ".cpl":
		return true
	default:
		return false
	}
}

// ReadTextLines 与 ReadText 一致，但每行前面带行号，方便模型定位后再精确修改。
// 截断时明确告诉模型还剩多少行，避免把开头一段当成整个文件。
func (s *Sandbox) ReadTextLines(rel string, maxChars int) (string, error) {
	return s.ReadTextLinesRange(rel, maxChars, 1, 0)
}

// SyntaxCheck 只做语法解析，不执行代码：JS 用 node --check，Go 用标准库 parser。
// 找不到解释器就跳过，不把"机器没装 Node"当成她的错。
func (s *Sandbox) SyntaxCheck(ctx context.Context, rel string) error {
	p, err := s.Resolve(rel)
	if err != nil {
		return err
	}
	switch strings.ToLower(filepath.Ext(p)) {
	case ".js", ".mjs", ".cjs":
		tool, terr := lookPath("node.exe", "node")
		if terr != nil {
			return nil
		}
		out, cerr := runCommand(ctx, 30*time.Second, filepath.Dir(p), tool, "--check", p)
		if cerr != nil {
			return fmt.Errorf("JavaScript 语法检查失败：%s", firstLine(out))
		}
	case ".go":
		raw, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		// 片段式 Go 代码没有 package 子句，parser 会误判；只检查完整文件。
		if !strings.HasPrefix(strings.TrimSpace(string(raw)), "package ") {
			return nil
		}
		fset := token.NewFileSet()
		if _, perr := parser.ParseFile(fset, p, raw, parser.AllErrors); perr != nil {
			return fmt.Errorf("Go 语法检查失败：%v", perr)
		}
	}
	return nil
}

// ReadTextLinesRange 只读某一段行（1 基），给"按大纲定位后局部阅读"用。
// 不整份文件塞进上下文，是长程编辑里最基本的省钱方式。
func (s *Sandbox) ReadTextLinesRange(rel string, maxChars, startLine, endLine int) (string, error) {
	p, err := s.Resolve(rel)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(p)
	if err != nil {
		return "", s.missingErr(rel)
	}
	if info.IsDir() {
		return "", fmt.Errorf("这是目录，不是文件（用 list_files 看里面有什么）")
	}
	if info.Size() > maxReadBytes {
		return "", fmt.Errorf("文件太大（%s），先别整份读", humanSize(info.Size()))
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	if looksBinaryBytes(raw) {
		return "", fmt.Errorf("这像二进制文件，读不了")
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if startLine < 1 {
		startLine = 1
	}
	if endLine <= 0 || endLine > len(lines) {
		endLine = len(lines)
	}
	if startLine > len(lines) {
		return "", fmt.Errorf("起始行 %d 超出文件（共 %d 行）", startLine, len(lines))
	}
	if endLine < startLine {
		return "", fmt.Errorf("结束行不能小于起始行")
	}
	if maxChars <= 0 || maxChars > 8000 {
		maxChars = 8000
	}
	var b strings.Builder
	used := 0
	for i := startLine; i <= endLine; i++ {
		line := fmt.Sprintf("%4d | %s\n", i, lines[i-1])
		n := len([]rune(line))
		// used>0 才截：单行超预算也要给出去，否则模型什么也读不到。
		if used > 0 && used+n > maxChars {
			fmt.Fprintf(&b, "     | …（后面还有 %d 行没读；接着读用 start_line=%d）\n", len(lines)-i+1, i)
			break
		}
		b.WriteString(line)
		used += n
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// Glob 按通配符找文件：* 匹配一层内的任意字符，? 匹配一个字符，** 匹配任意层目录。
// 只返回文件，路径相对办公目录，最多 max 个；跳过 .trash 与越界的重解析点。
func (s *Sandbox) Glob(rel, pattern string, max int) ([]string, error) {
	if s == nil || !s.terminal {
		return nil, fmt.Errorf("文件生活未启用")
	}
	pattern = strings.TrimSpace(filepath.ToSlash(pattern))
	if pattern == "" {
		return nil, fmt.Errorf("没给要匹配的模式")
	}
	re, err := compileGlob(pattern)
	if err != nil {
		return nil, fmt.Errorf("模式写错了：%v", err)
	}
	root, err := s.Resolve(rel)
	if err != nil {
		return nil, err
	}
	info, serr := os.Stat(root)
	if serr != nil {
		return nil, s.missingErr(rel)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("这是文件，不是目录")
	}
	if max <= 0 || max > 200 {
		max = 200
	}
	var out []string
	walkErr := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if isReparsePoint(path) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".trash" || hiddenFromModel(s.rel(path)) {
				return filepath.SkipDir
			}
			return nil
		}
		r, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return nil
		}
		if re.MatchString(filepath.ToSlash(r)) {
			out = append(out, s.rel(path))
			if len(out) >= max {
				return filepath.SkipAll
			}
		}
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	sort.Strings(out)
	return out, nil
}

// compileGlob 把通配符翻译成正则；只认 *、?、**、{a,b} 这几种，其余字符按字面量处理。
func compileGlob(pattern string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		switch c := pattern[i]; c {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				i++
				if i+1 < len(pattern) && pattern[i+1] == '/' {
					i++
					b.WriteString("(?:.*/)?")
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '{':
			// 模型习惯写 **/*.{png,jpg}；以前花括号被当成字面量，直接返回"没有匹配"，
			// 让人以为图片不存在（#96 段1 步4 就这样错过了已有图片）。
			end := strings.IndexByte(pattern[i:], '}')
			if end <= 0 {
				b.WriteString("\\{")
				break
			}
			opts := strings.Split(pattern[i+1:i+end], ",")
			parts := make([]string, 0, len(opts))
			for _, o := range opts {
				parts = append(parts, regexp.QuoteMeta(strings.TrimSpace(o)))
			}
			b.WriteString("(?:" + strings.Join(parts, "|") + ")")
			i += end
		case '}', '.', '+', '(', ')', '|', '^', '$', '[', ']', '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// hiddenFromModel 判断路径是不是框架自己的运行文件（会话记录 tmp/harness）。
// 它们对任务是纯噪音：#96 段1 前三步用 list_files 一路翻到 tmp/harness，
// 第四步又 read_file 读了自己的执行记录，白烧上下文还把自己绕进去。
func hiddenFromModel(rel string) bool {
	p := "/" + filepath.ToSlash(filepath.Clean(rel))
	return strings.Contains(p, "/tmp/harness/") || strings.HasSuffix(p, "/tmp/harness")
}

// SearchText 在家目录里按关键词找行，返回 "相对路径:行号: 内容"。
// 只扫文本文件，跳过 .trash、二进制和超大文件。
func (s *Sandbox) SearchText(rel, query string, maxHits int) (string, error) {
	return s.SearchTextAdvanced(rel, query, maxHits, false, "")
}

// SearchTextAdvanced 在关键词检索的基础上支持正则（useRegex）和 include 通配符过滤（如 **/*.go）。
func (s *Sandbox) SearchTextAdvanced(rel, query string, maxHits int, useRegex bool, include string) (string, error) {
	if s == nil || !s.terminal {
		return "", fmt.Errorf("文件生活未启用")
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return "", fmt.Errorf("没给要搜的词")
	}
	if maxHits <= 0 || maxHits > 50 {
		maxHits = 20
	}
	var matchLine func(string) bool
	if useRegex {
		re, rerr := regexp.Compile("(?i)" + query)
		if rerr != nil {
			return "", fmt.Errorf("正则写错了：%v", rerr)
		}
		matchLine = re.MatchString
	} else {
		lowerQuery := strings.ToLower(query)
		matchLine = func(line string) bool {
			return strings.Contains(strings.ToLower(line), lowerQuery)
		}
	}
	var includeRe *regexp.Regexp
	if inc := strings.TrimSpace(include); inc != "" {
		re, ierr := compileGlob(filepath.ToSlash(inc))
		if ierr != nil {
			return "", fmt.Errorf("include 模式写错了：%v", ierr)
		}
		includeRe = re
	}
	root, err := s.Resolve(rel)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(root)
	if err != nil {
		return "", fmt.Errorf("路径不存在: %w", err)
	}
	var hits []string
	scanned := 0
	visit := func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		// 遍历不跟随根外的重解析点，也不读根外的硬链接内容。
		// 符号链接/junction 看对象自身；硬链接看链接计数（>1 的一律跳过，
		// 因为无法知道它的另一个名字指向哪里）。
		if isReparsePoint(path) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if resolved := CanonicalPath(path); !pathWithin(root, resolved) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if len(hits) >= maxHits || scanned >= 500 {
			return filepath.SkipAll
		}
		if d.IsDir() {
			if d.Name() == ".trash" || strings.HasPrefix(d.Name(), ".") || hiddenFromModel(s.rel(path)) {
				return filepath.SkipDir
			}
			return nil
		}
		if isBlockedBinaryName(path) {
			return nil
		}
		if isHardLinked(path) {
			// 硬链接可能有另一个名字在根外，读它等于把根外内容带进结果。
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil || info.Size() > maxReadBytes {
			return nil
		}
		f, ferr := os.Open(path)
		if ferr != nil {
			return nil
		}
		data, rerr := io.ReadAll(io.LimitReader(f, maxReadBytes))
		_ = f.Close()
		if rerr != nil || looksBinaryBytes(data) {
			return nil
		}
		scanned++
		relPath := s.rel(path)
		if includeRe != nil {
			r, rerr := filepath.Rel(root, path)
			if rerr != nil || !includeRe.MatchString(filepath.ToSlash(r)) {
				return nil
			}
		}
		for i, line := range strings.Split(string(data), "\n") {
			if !matchLine(line) {
				continue
			}
			hits = append(hits, fmt.Sprintf("%s:%d: %s", relPath, i+1, truncateRunes(strings.TrimSpace(line), 200)))
			if len(hits) >= maxHits {
				break
			}
		}
		return nil
	}
	if info.IsDir() {
		if err := filepath.WalkDir(root, visit); err != nil && err != filepath.SkipAll {
			return "", err
		}
	} else if err := visit(root, fileInfoDirEntry{info}, nil); err != nil {
		return "", err
	}
	if len(hits) == 0 {
		return fmt.Sprintf("没找到包含「%s」的文字", query), nil
	}
	out := strings.Join(hits, "\n")
	if len(hits) >= maxHits {
		out += fmt.Sprintf("\n（只显示前 %d 条）", maxHits)
	}
	return out, nil
}

// fileInfoDirEntry 让单文件也能复用 WalkDir 的访问函数。
type fileInfoDirEntry struct{ info os.FileInfo }

func (e fileInfoDirEntry) Name() string               { return e.info.Name() }
func (e fileInfoDirEntry) IsDir() bool                { return e.info.IsDir() }
func (e fileInfoDirEntry) Type() os.FileMode          { return e.info.Mode().Type() }
func (e fileInfoDirEntry) Info() (os.FileInfo, error) { return e.info, nil }

// EditText 精确替换文件里的一段文字；replaceAll=false 时要求这段文字唯一。
// 比"整份重写"省 token，也能避免顺手写坏别的段落。
func (s *Sandbox) EditText(rel, oldText, newText string, replaceAll bool) (string, int, error) {
	if s == nil || !s.terminal {
		return "", 0, fmt.Errorf("文件生活未启用")
	}
	if strings.TrimSpace(oldText) == "" {
		return "", 0, fmt.Errorf("没给要替换的文字")
	}
	p, err := s.Resolve(rel)
	if err != nil {
		return "", 0, err
	}
	info, err := os.Stat(p)
	if err != nil {
		return "", 0, s.missingErr(rel)
	}
	if info.IsDir() {
		return "", 0, fmt.Errorf("这是目录，不是文件（用 list_files 看里面有什么）")
	}
	if isBlockedBinaryName(p) {
		return "", 0, fmt.Errorf("不能改二进制可执行文件")
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return "", 0, err
	}
	if len(data) > maxReadBytes {
		return "", 0, fmt.Errorf("文件太大（%d KB），先拆开处理", len(data)/1024)
	}
	if looksBinaryBytes(data) {
		return "", 0, fmt.Errorf("这是二进制文件，改不了")
	}
	content := string(data)
	count := strings.Count(content, oldText)
	if count == 0 {
		return "", 0, fmt.Errorf("没找到这段文字；先用 read_file 看看现在的原文，再照抄一段来替换")
	}
	if count > 1 && !replaceAll {
		return "", 0, fmt.Errorf("这段文字出现了 %d 次，加长一点让它唯一，或者 replace_all=true", count)
	}
	replaced := count
	if !replaceAll {
		replaced = 1
	}
	out := strings.Replace(content, oldText, newText, replaced)
	if len(out) > maxWriteBytes {
		return "", 0, fmt.Errorf("改完内容太长（%d KB）", len(out)/1024)
	}
	if err := os.WriteFile(p, []byte(out), 0o644); err != nil {
		return "", 0, fmt.Errorf("写文件失败: %w", err)
	}
	return s.rel(p), replaced, nil
}

// EditOp 是一次精确替换。同一次 apply_patch 里的多条要么全做，要么都不做。
type EditOp struct {
	Path       string `json:"path"`
	OldText    string `json:"old_text"`
	NewText    string `json:"new_text"`
	ReplaceAll bool   `json:"replace_all,omitempty"`
}

// ApplyEdits 多文件原子替换：先逐条校验，全部成立才落盘；中途写失败会把已写的文件还原，
// 避免一次重构只改了一半、另一半还是旧代码。
func (s *Sandbox) ApplyEdits(ops []EditOp) (string, error) {
	if s == nil || !s.terminal {
		return "", fmt.Errorf("文件生活未启用")
	}
	if len(ops) == 0 {
		return "", fmt.Errorf("没有要改的内容")
	}
	if len(ops) > 20 {
		return "", fmt.Errorf("一次最多改 20 处")
	}
	type fileState struct {
		rel   string
		abs   string
		orig  []byte
		cur   string
		count int
	}
	files := make(map[string]*fileState)
	var order []string
	for i, op := range ops {
		if strings.TrimSpace(op.OldText) == "" {
			return "", fmt.Errorf("第 %d 处没给 old_text", i+1)
		}
		abs, err := s.Resolve(op.Path)
		if err != nil {
			return "", err
		}
		st, ok := files[abs]
		if !ok {
			info, serr := os.Stat(abs)
			if serr != nil {
				return "", s.missingErr(op.Path)
			}
			if info.IsDir() {
				return "", fmt.Errorf("第 %d 处是目录，不是文件：%s", i+1, op.Path)
			}
			if isBlockedBinaryName(abs) {
				return "", fmt.Errorf("第 %d 处是二进制可执行文件，不能改：%s", i+1, op.Path)
			}
			data, rerr := os.ReadFile(abs)
			if rerr != nil {
				return "", rerr
			}
			if len(data) > maxReadBytes {
				return "", fmt.Errorf("第 %d 处的文件太大（%d KB），先拆开处理", i+1, len(data)/1024)
			}
			if looksBinaryBytes(data) {
				return "", fmt.Errorf("第 %d 处是二进制文件，改不了：%s", i+1, op.Path)
			}
			st = &fileState{rel: s.rel(abs), abs: abs, orig: data, cur: string(data)}
			files[abs] = st
			order = append(order, abs)
		}
		n := strings.Count(st.cur, op.OldText)
		if n == 0 {
			return "", fmt.Errorf("第 %d 处没找到这段文字（%s）；先用 read_file 看原文再照抄", i+1, st.rel)
		}
		if n > 1 && !op.ReplaceAll {
			return "", fmt.Errorf("第 %d 处这段文字在 %s 里出现了 %d 次，加长让它唯一，或 replace_all=true", i+1, st.rel, n)
		}
		replaced := n
		if !op.ReplaceAll {
			replaced = 1
		}
		st.cur = strings.Replace(st.cur, op.OldText, op.NewText, replaced)
		st.count += replaced
		if len(st.cur) > maxWriteBytes {
			return "", fmt.Errorf("%s 改完太长了（%d KB）", st.rel, len(st.cur)/1024)
		}
	}
	var writtenFiles []*fileState
	for _, abs := range order {
		st := files[abs]
		if err := os.WriteFile(st.abs, []byte(st.cur), 0o644); err != nil {
			for _, done := range writtenFiles {
				_ = os.WriteFile(done.abs, done.orig, 0o644)
			}
			return "", fmt.Errorf("写 %s 失败：%w（已经还原这次改过的文件）", st.rel, err)
		}
		writtenFiles = append(writtenFiles, st)
	}
	var parts []string
	total := 0
	for _, abs := range order {
		st := files[abs]
		total += st.count
		parts = append(parts, fmt.Sprintf("%s %d 处", st.rel, st.count))
	}
	return fmt.Sprintf("改了 %d 处、%d 个文件：%s", total, len(order), strings.Join(parts, "、")), nil
}

// ReadImage 读取家目录里的一张图片，给视觉理解用。
func (s *Sandbox) ReadImage(rel string) ([]byte, string, error) {
	if s == nil || !s.terminal {
		return nil, "", fmt.Errorf("文件生活未启用")
	}
	p, err := s.Resolve(rel)
	if err != nil {
		return nil, "", err
	}
	info, serr := os.Stat(p)
	if serr != nil {
		return nil, "", s.missingErr(rel)
	}
	if info.IsDir() {
		return nil, "", fmt.Errorf("这是目录，不是图片")
	}
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
	default:
		return nil, "", fmt.Errorf("这不是图片（支持 png/jpg/jpeg/gif/webp/bmp）")
	}
	if info.Size() > 10<<20 {
		return nil, "", fmt.Errorf("图片太大（%s），先压缩或截取一块", humanSize(info.Size()))
	}
	data, rerr := os.ReadFile(p)
	if rerr != nil {
		return nil, "", rerr
	}
	return data, info.Name(), nil
}

// CreateArchive 把家目录里的若干文件/目录打包成 zip / 7z / tar.gz，返回相对路径和大小。
func (s *Sandbox) CreateArchive(ctx context.Context, dest string, sources []string) (string, int64, error) {
	if s == nil || !s.terminal {
		return "", 0, fmt.Errorf("文件生活未启用")
	}
	dest = strings.TrimSpace(dest)
	if dest == "" {
		return "", 0, fmt.Errorf("没给打包后的文件名")
	}
	dp, err := s.Resolve(dest)
	if err != nil {
		return "", 0, err
	}
	ext := strings.ToLower(filepath.Ext(dp))
	if ext != ".zip" && ext != ".7z" && ext != ".gz" && ext != ".tgz" {
		return "", 0, fmt.Errorf("只支持打包成 zip / 7z / tar.gz")
	}
	if len(sources) == 0 {
		sources = []string{dirLifeNotes}
	}
	homeAbs, err := filepath.Abs(s.home)
	if err != nil {
		return "", 0, err
	}
	var rels []string
	for _, src := range sources {
		src = strings.TrimSpace(src)
		if src == "" {
			continue
		}
		sp, serr := s.Resolve(src)
		if serr != nil {
			return "", 0, serr
		}
		if _, serr := os.Stat(sp); serr != nil {
			return "", 0, fmt.Errorf("要打包的东西不存在: %s", src)
		}
		rel, rerr := filepath.Rel(homeAbs, sp)
		if rerr != nil {
			return "", 0, rerr
		}
		rels = append(rels, filepath.ToSlash(rel))
		if len(rels) >= 20 {
			break
		}
	}
	if len(rels) == 0 {
		return "", 0, fmt.Errorf("没有可打包的文件")
	}
	// 打包前先拒绝链接——7z/tar 可能顺着 junction/硬链接把根外内容带进压缩包。
	for _, rel := range rels {
		if err := s.rejectLinkedTree(rel); err != nil {
			return "", 0, err
		}
	}
	if err := s.ensure(); err != nil {
		return "", 0, err
	}
	if err := os.MkdirAll(filepath.Dir(dp), 0o755); err != nil {
		return "", 0, fmt.Errorf("创建目录失败: %w", err)
	}
	destPath := uniquePath(dp)

	if ext == ".zip" {
		// zip 直接用标准库写，不依赖本机有没有 7z。
		if err := createZipArchive(homeAbs, destPath, rels); err != nil {
			return "", 0, err
		}
	} else if ext == ".7z" {
		tool, kind, terr := archiveTool()
		if terr != nil || kind != "7z" {
			return "", 0, fmt.Errorf("机器上没有 7z，打不了 7z")
		}
		args := []string{"a", "-y", "-t7z", "-bso0", "-bsp0", destPath}
		args = append(args, rels...)
		out, cerr := runCommand(ctx, 120*time.Second, homeAbs, tool, args...)
		if cerr != nil {
			return "", 0, fmt.Errorf("打包失败：%s", firstLine(out))
		}
	} else {
		tool, err := lookPath("tar")
		if err != nil {
			return "", 0, fmt.Errorf("机器上没有 tar，打不了 tar.gz")
		}
		args := []string{"-czf", destPath, "-C", homeAbs}
		args = append(args, rels...)
		out, cerr := runCommand(ctx, 120*time.Second, homeAbs, tool, args...)
		if cerr != nil {
			return "", 0, fmt.Errorf("打包失败：%s", firstLine(out))
		}
	}
	info, err := os.Stat(destPath)
	if err != nil || info.Size() == 0 {
		return "", 0, fmt.Errorf("打包没有生成内容")
	}
	return s.rel(destPath), info.Size(), nil
}

// rejectLinkedTree 打包前的链接检查：打包范围内出现重解析点或硬链接就拒绝，
// 避免 7z/tar 顺着链接把根外内容写进压缩包。
func (s *Sandbox) rejectLinkedTree(rel string) error {
	p, err := s.Resolve(rel)
	if err != nil {
		return err
	}
	if isReparsePoint(p) {
		return fmt.Errorf("打包范围里有符号链接/junction（%s），先移除再打包", rel)
	}
	if info, ierr := os.Lstat(p); ierr == nil && !info.IsDir() && isHardLinked(p) {
		return fmt.Errorf("打包范围里有硬链接（%s），可能指向根外内容，先移除再打包", rel)
	}
	return filepath.WalkDir(p, func(q string, d os.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		if isReparsePoint(q) {
			return fmt.Errorf("打包范围里有符号链接/junction（%s），先移除再打包", s.rel(q))
		}
		if !d.IsDir() && isHardLinked(q) {
			return fmt.Errorf("打包范围里有硬链接（%s），可能指向根外内容，先移除再打包", s.rel(q))
		}
		return nil
	})
}

// createZipArchive 用标准库把家目录内的文件/目录写成 zip，不需要外部工具。
func createZipArchive(homeAbs, destAbs string, rels []string) error {
	out, err := os.Create(destAbs)
	if err != nil {
		return fmt.Errorf("创建压缩包失败: %w", err)
	}
	defer out.Close()
	zw := zip.NewWriter(out)
	defer zw.Close()

	count := 0
	for _, rel := range rels {
		root := filepath.Join(homeAbs, filepath.FromSlash(rel))
		err := filepath.WalkDir(root, func(p string, d os.DirEntry, werr error) error {
			if werr != nil {
				return werr
			}
			// 打包时不跟随根外的重解析点/硬链接，避免把根外内容带进压缩包。
			if isReparsePoint(p) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if resolved := CanonicalPath(p); !pathWithin(homeAbs, resolved) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.IsDir() && isHardLinked(p) {
				return nil
			}
			if d.IsDir() {
				return nil
			}
			abs, aerr := filepath.Abs(p)
			if aerr != nil {
				return aerr
			}
			if strings.EqualFold(abs, destAbs) {
				return nil
			}
			name, rerr := filepath.Rel(homeAbs, abs)
			if rerr != nil {
				return rerr
			}
			w, cerr := zw.Create(filepath.ToSlash(name))
			if cerr != nil {
				return cerr
			}
			f, oerr := os.Open(abs)
			if oerr != nil {
				return oerr
			}
			_, cerr = io.Copy(w, f)
			closeErr := f.Close()
			if cerr != nil {
				return cerr
			}
			if closeErr != nil {
				return closeErr
			}
			count++
			if count >= 2000 {
				return filepath.SkipAll
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("打包失败: %w", err)
		}
	}
	return nil
}

// validateDownloadRedirects 逐跳校验 curl -D 头文件里记录的所有 Location。
// 这一步发生在下载完成之后（检测而非事前边界）：curl -L 已经把中间请求发出去了。
// 不做预探测，是因为 QQ 群文件等一次性直链会被预探测消耗掉，正常下载会失败。
func validateDownloadRedirects(headersRaw, startURL string) error {
	current := strings.TrimSpace(startURL)
	for _, line := range strings.Split(headersRaw, "\n") {
		t := strings.TrimSpace(line)
		if len(t) < len("location:") || !strings.EqualFold(t[:len("location:")], "location:") {
			continue
		}
		loc := strings.TrimSpace(t[len("location:"):])
		if loc == "" {
			continue
		}
		base, err := url.Parse(current)
		if err != nil {
			return fmt.Errorf("下载重定向地址无法解析，已中止")
		}
		ref, err := url.Parse(loc)
		if err != nil {
			return fmt.Errorf("下载重定向地址无法解析，已中止: %s", truncateRunes(loc, 80))
		}
		next := base.ResolveReference(ref)
		nextURL := next.String()
		if !isPublicHTTPURL(nextURL) {
			return fmt.Errorf("下载被重定向经过不允许的地址，已中止: %s", truncateRunes(nextURL, 80))
		}
		current = nextURL
	}
	return nil
}

// Download 用 curl 把公网文件下载到 downloads/，返回家目录相对路径、大小和是否命中已有文件。
// duplicate=true 表示 downloads 里已经有内容完全相同的文件：新下载的临时文件已删掉，
// 返回的是已有的那一份（task#7 曾经把同一个 36MB 的包换了个链接又下一遍）。
func (s *Sandbox) Download(ctx context.Context, rawURL string) (string, int64, bool, error) {
	if s == nil || !s.terminal {
		return "", 0, false, fmt.Errorf("文件生活未启用")
	}
	rawURL = strings.TrimSpace(rawURL)
	if !isPublicHTTPURL(rawURL) {
		return "", 0, false, fmt.Errorf("只支持公开的 http/https 下载链接")
	}
	// 注意：QQ 群文件的 gzc-download 链接在"刚换出来的新鲜直链"状态下是能下的，
	// 所以这里不按域名拦；过期的链接会由 curl 报 400/403，下面会给出明确提示。
	if err := s.ensure(); err != nil {
		return "", 0, false, err
	}

	// 先下到临时文件：真实文件名可能只在响应头 Content-Disposition 里。
	// 群文件链接的 fname 经常是空的，直接按 URL 起名会只剩一串 hash。
	tmp, err := os.CreateTemp(s.DownloadsDir(), ".yara-download-*.part")
	if err != nil {
		return "", 0, false, err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	headerFile, err := os.CreateTemp("", "yara-download-headers-*.txt")
	if err != nil {
		_ = os.Remove(tmpPath)
		return "", 0, false, err
	}
	headerPath := headerFile.Name()
	_ = headerFile.Close()
	defer os.Remove(tmpPath)
	defer os.Remove(headerPath)

	curl, err := lookPath("curl.exe", "curl")
	if err != nil {
		return "", 0, false, fmt.Errorf("没有找到 curl，暂时下不了")
	}
	referer := ""
	if u, perr := url.Parse(rawURL); perr == nil {
		referer = u.Scheme + "://" + u.Host + "/"
	}
	args := []string{
		"-L", "--fail", "--silent", "--show-error",
		"-A", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Safari/537.36",
		"--max-time", "180",
		"--max-filesize", strconv.FormatInt(s.maxDownloadBytes, 10),
		// 只允许 http/https 重定向，并拿到最终地址做二次校验（防跳内网/回环）。
		"--max-redirs", "10",
		"--proto-redir", "=http,https",
		"-w", "%{url_effective}",
		"-D", headerPath,
	}
	if referer != "" {
		args = append(args, "-e", referer)
	}
	args = append(args, "-o", tmpPath, rawURL)

	// 下载侧按字节限额看门狗：curl 的 --max-filesize 对 chunked 响应不一定生效，
	// 这里每 200ms 看一次临时文件，超限就终止整棵进程树。
	watch := func() bool {
		info, werr := os.Stat(tmpPath)
		return werr == nil && info.Size() > s.maxDownloadBytes
	}
	out, err := runCommandLimited(ctx, 200*time.Second, s.DownloadsDir(), curl, args, checkOutputLimit, watch)
	if err != nil {
		low := strings.ToLower(out)
		if info, serr := os.Stat(tmpPath); serr == nil && info.Size() > s.maxDownloadBytes {
			return "", 0, false, fmt.Errorf("文件超过 %d MB，已中止并删掉", s.maxDownloadBytes>>20)
		}
		if strings.Contains(low, "maximum file size") || strings.Contains(low, "too large") {
			return "", 0, false, fmt.Errorf("文件超过 %d MB，没下载", s.maxDownloadBytes>>20)
		}
		if strings.Contains(low, "400") || strings.Contains(low, "401") || strings.Contains(low, "403") {
			return "", 0, false, fmt.Errorf("服务器拒绝了下载（链接可能过期，或者需要登录）")
		}
		return "", 0, false, fmt.Errorf("下载失败：%s", firstLine(out))
	}
	// curl -w 输出的最终地址：必须仍是公网 http/https。
	if finalURL := lastOutputLine(out); finalURL != "" && !isPublicHTTPURL(finalURL) {
		_ = os.Remove(tmpPath)
		return "", 0, false, fmt.Errorf("下载被重定向到不允许的地址，已中止")
	}
	// 逐跳校验 -D 头文件里记录的每个 Location：curl -L 会一路跟过去，
	// 只查最终地址会漏掉"公网 → 内网 → 公网"的中间跳转。
	if !s.skipHopValidation {
		headersRaw, _ := os.ReadFile(headerPath)
		if herr := validateDownloadRedirects(string(headersRaw), rawURL); herr != nil {
			_ = os.Remove(tmpPath)
			return "", 0, false, herr
		}
	}
	info, err := os.Stat(tmpPath)
	if err != nil || info.Size() == 0 {
		return "", 0, false, fmt.Errorf("下载没有拿到内容")
	}
	if info.Size() > s.maxDownloadBytes {
		return "", 0, false, fmt.Errorf("文件超过 %d MB，删掉了", s.maxDownloadBytes>>20)
	}

	// 同一个文件换了个链接又下一遍：直接复用已有那份，别把几十 MB 再落一次盘。
	if existing, ok := s.findDuplicateDownload(tmpPath, info.Size()); ok {
		_ = os.Remove(tmpPath)
		return s.rel(existing), info.Size(), true, nil
	}

	headersRaw, _ := os.ReadFile(headerPath)
	disposition, contentType := parseDownloadHeaders(string(headersRaw))
	name := resolveDownloadName(rawURL, disposition, contentType, tmpPath)
	dest := uniquePath(filepath.Join(s.DownloadsDir(), name))
	if err := os.Rename(tmpPath, dest); err != nil {
		return "", 0, false, fmt.Errorf("保存下载文件失败：%w", err)
	}
	info, err = os.Stat(dest)
	if err != nil || info.Size() == 0 {
		_ = os.Remove(dest)
		return "", 0, false, fmt.Errorf("下载没有拿到内容")
	}
	return s.rel(dest), info.Size(), false, nil
}

// findDuplicateDownload 在 downloads 里找内容完全相同的文件（先比大小，再比 sha256）。
func (s *Sandbox) findDuplicateDownload(tmpPath string, size int64) (string, bool) {
	sum, err := fileSHA256(tmpPath)
	if err != nil {
		return "", false
	}
	entries, err := os.ReadDir(s.DownloadsDir())
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p := filepath.Join(s.DownloadsDir(), e.Name())
		if filepath.Clean(p) == filepath.Clean(tmpPath) {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil || info.Size() != size {
			continue
		}
		other, herr := fileSHA256(p)
		if herr == nil && other == sum {
			return p, true
		}
	}
	return "", false
}

func fileSHA256(path string) ([32]byte, error) {
	var zero [32]byte
	f, err := os.Open(path)
	if err != nil {
		return zero, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return zero, err
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out, nil
}

// ArchiveList 列出一个压缩包里有什么。
func (s *Sandbox) ArchiveList(ctx context.Context, rel string) (string, error) {
	p, err := s.Resolve(rel)
	if err != nil {
		return "", err
	}
	if !isArchiveFile(p) {
		return "", fmt.Errorf("这不像压缩包，列不了")
	}
	if kind := s.FileKind(rel); kind == "exe" {
		return "", fmt.Errorf("这是 Windows 可执行程序（exe），不是压缩包；按规矩不解压、也不执行。想看内容就换一份能读的资料")
	}
	tool, kind, err := archiveTool()
	if err != nil {
		return "", err
	}
	var out string
	if kind == "7z" {
		out, err = runCommand(ctx, 60*time.Second, filepath.Dir(p), tool, "l", "-ba", "--", p)
	} else {
		out, err = runCommand(ctx, 60*time.Second, filepath.Dir(p), tool, "-tf", p)
	}
	if err != nil {
		// 下载不完整时 tar 会报 Header CRC error；Go 的 zip 读取器只读中央目录，通常还能列出文件名。
		if strings.HasSuffix(strings.ToLower(p), ".zip") {
			if names, zerr := zipNames(p); zerr == nil && names != "" {
				return truncateRunes(names, 6000), nil
			}
		}
		return "", fmt.Errorf("列压缩包失败：%s（文件可能没下载完整，可以重新下载再试）", firstLine(out))
	}
	return truncateCheckOutput(out, 6000), nil
}

// zipNames 用 Go 的 zip 读取器列文件名：tar 解不开的包（下载不完整/CRC 错）这里往往还能列出目录。
func zipNames(p string) (string, error) {
	zr, err := zip.OpenReader(p)
	if err != nil {
		return "", err
	}
	defer zr.Close()
	var b strings.Builder
	count := 0
	for _, f := range zr.File {
		b.WriteString(f.Name)
		b.WriteString("\n")
		count++
		if count >= 500 {
			b.WriteString("…（只列前 500 项）\n")
			break
		}
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// 解压护栏：条目数与解压后总量上限，防止压缩炸弹/超多小文件把磁盘和内存打满。
const (
	maxArchiveEntries = 2000
	maxExtractBytes   = int64(512 << 20)
)

// Extract 解压到 tmp/<包名-时间>/，返回解压目录和顶层文件清单。
// 解压前先校验条目名（拒绝绝对路径/..），解压后做包含性校验与条目/总量上限。
func (s *Sandbox) Extract(ctx context.Context, rel string) (string, string, error) {
	p, err := s.Resolve(rel)
	if err != nil {
		return "", "", err
	}
	if !isArchiveFile(p) {
		return "", "", fmt.Errorf("这不像压缩包，解不了")
	}
	if kind := s.FileKind(rel); kind == "exe" {
		return "", "", fmt.Errorf("这是 Windows 可执行程序（exe），不是压缩包；不解压，也绝不执行")
	}
	if err := s.ensure(); err != nil {
		return "", "", err
	}
	if err := s.validateArchiveEntries(ctx, p); err != nil {
		return "", "", err
	}
	base := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
	dest := uniquePath(filepath.Join(s.TmpDir(), sanitizeName(base)+"-"+time.Now().Format("20060102-150405")))
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return "", "", err
	}
	tool, kind, err := archiveTool()
	if err != nil {
		return "", "", err
	}
	var out string
	if kind == "7z" {
		out, err = runCommand(ctx, 180*time.Second, dest, tool, "x", "-y", "-o"+dest, "--", p)
	} else {
		out, err = runCommand(ctx, 180*time.Second, dest, tool, "-xf", p, "-C", dest)
	}
	if err != nil {
		_ = os.RemoveAll(dest)
		// 7z 会把版本横幅打在首行，真正的原因在 "ERROR:" 行，不能只取首行。
		return "", "", fmt.Errorf("解压失败：%s", archiveErrorLine(out))
	}
	// 解压后再验一遍：所有落点都必须在 dest 内，且总量不超限。
	if err := verifyExtracted(dest); err != nil {
		_ = os.RemoveAll(dest)
		return "", "", err
	}
	entries, _ := os.ReadDir(dest)
	var names []string
	for _, e := range entries {
		label := e.Name()
		if e.IsDir() {
			label += "/"
		}
		names = append(names, label)
		if len(names) >= 40 {
			break
		}
	}
	return s.rel(dest), strings.Join(names, "\n"), nil
}

// safeArchiveEntryName 拒绝 zip slip 的典型写法：绝对路径、盘符、`..` 段。
func safeArchiveEntryName(name string) bool {
	name = strings.ReplaceAll(strings.TrimSpace(name), "\\", "/")
	if name == "" {
		return true
	}
	if strings.HasPrefix(name, "/") || (len(name) >= 2 && name[1] == ':') {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

// validateArchiveEntries 解压前先看条目名；zip 用标准库读中央目录，7z/tar 用列表命令。
func (s *Sandbox) validateArchiveEntries(ctx context.Context, p string) error {
	if strings.HasSuffix(strings.ToLower(p), ".zip") || sniffFileExt(p) == ".zip" {
		if zr, err := zip.OpenReader(p); err == nil {
			defer zr.Close()
			var total uint64
			for i, f := range zr.File {
				if i >= maxArchiveEntries {
					return fmt.Errorf("压缩包条目太多（超过 %d 个），先别整包解开", maxArchiveEntries)
				}
				if !safeArchiveEntryName(f.Name) {
					return fmt.Errorf("压缩包里有越界条目（%s），已拒绝解压", f.Name)
				}
				total += f.UncompressedSize64
				if int64(total) > maxExtractBytes {
					return fmt.Errorf("解压后总量超过 %d MB，先别整包解开", maxExtractBytes>>20)
				}
			}
			return nil
		}
	}
	tool, kind, terr := archiveTool()
	if terr != nil {
		return nil // 没有工具时交给解压步骤报错
	}
	var out string
	var err error
	if kind == "7z" {
		out, err = runCommandLimited(ctx, 60*time.Second, filepath.Dir(p), tool, []string{"l", "-slt", "--", p}, 1<<20, nil)
	} else {
		out, err = runCommandLimited(ctx, 60*time.Second, filepath.Dir(p), tool, []string{"-tf", p}, 1<<20, nil)
	}
	if err != nil {
		return nil // 列不出来时不在这里拦，解压步骤会给出具体错误
	}
	count := 0
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		name := line
		if kind == "7z" {
			if !strings.HasPrefix(line, "Path = ") {
				continue
			}
			name = strings.TrimPrefix(line, "Path = ")
		}
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		// 7z 的 `l -slt` 会先输出一段归档自身的信息（Path = <压缩包绝对路径>），
		// 然后再列条目；这段不是条目，不能拿来做越界判断，否则所有非 zip 包都会被误拒。
		if kind == "7z" && filepath.Clean(name) == filepath.Clean(p) {
			continue
		}
		count++
		if count > maxArchiveEntries {
			return fmt.Errorf("压缩包条目太多（超过 %d 个），先别整包解开", maxArchiveEntries)
		}
		if !safeArchiveEntryName(name) {
			return fmt.Errorf("压缩包里有越界条目（%s），已拒绝解压", name)
		}
	}
	return nil
}

// verifyExtracted 解压后的兜底：所有落点解析后必须在 dest 内，条目与总量不超限。
func verifyExtracted(dest string) error {
	root := CanonicalPath(dest)
	count := 0
	var total int64
	var failed error
	_ = filepath.WalkDir(dest, func(p string, d os.DirEntry, werr error) error {
		if werr != nil || failed != nil {
			return nil
		}
		inside := pathWithin(root, CanonicalPath(p))
		if isReparsePoint(p) {
			if !inside {
				failed = fmt.Errorf("压缩包里有指向解压目录外的链接（%s），已清理", filepath.Base(p))
				return filepath.SkipAll
			}
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !inside {
			failed = fmt.Errorf("压缩包里有落在解压目录外的条目（%s），已清理", filepath.Base(p))
			return filepath.SkipAll
		}
		if d.IsDir() {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		count++
		if count > maxArchiveEntries {
			failed = fmt.Errorf("解压出超过 %d 个文件，已清理", maxArchiveEntries)
			return filepath.SkipAll
		}
		total += info.Size()
		if total > maxExtractBytes {
			failed = fmt.Errorf("解压后总量超过 %d MB，已清理", maxExtractBytes>>20)
			return filepath.SkipAll
		}
		return nil
	})
	return failed
}

func isArchiveName(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".zip", ".7z", ".rar", ".tar", ".gz", ".tgz", ".bz2", ".xz", ".tar.gz":
		return true
	default:
		return false
	}
}

// isArchiveFile 除了看扩展名，也看文件头。群文件下载下来没有后缀时，
// 仍然能靠 PK / 7z / Rar! / gzip / ustar 这些特征认出压缩包。
func isArchiveFile(p string) bool {
	if isArchiveName(p) {
		return true
	}
	switch sniffFileExt(p) {
	case ".zip", ".7z", ".rar", ".tar", ".gz":
		return true
	default:
		return false
	}
}

func archiveTool() (string, string, error) {
	if p, err := lookPath("7z.exe", "7z", "7zz", "7za"); err == nil {
		return p, "7z", nil
	}
	if p, err := lookPath("tar"); err == nil {
		return p, "tar", nil
	}
	return "", "", fmt.Errorf("机器上没有 7z 或 tar，解不了压缩包")
}

func lookPath(names ...string) (string, error) {
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("没有找到 %s", strings.Join(names, "/"))
}

// shellOutputLimit 单次终端输出保留上限；超出的部分由观测仓落盘，模型可按需取回。
const shellOutputLimit = 64 * 1024

// shellSandbox 是一次终端执行的 OS 级边界：受限令牌/进程组、收拢后的环境和进程树清理。
// 具体怎么建由平台文件提供（Windows 用低完整性令牌 + Job Object）。
type shellSandbox struct {
	env     []string
	sys     *syscall.SysProcAttr
	attach  func(pid int) error
	kill    func(pid int)
	cleanup func()
}

// runShellCommand 在沙箱根目录执行一条终端命令。
// Windows 优先 pwsh，其次 powershell；POSIX/有 bash 时用 bash -lc。
func runShellCommand(ctx context.Context, box *Sandbox, command string, timeout time.Duration) (string, error) {
	if box == nil {
		return "", fmt.Errorf("文件生活未启用")
	}
	return runShellCommandIn(ctx, box, "", command, timeout)
}

// runShellCommandIn 在办公根目录下的某个子目录里执行（dirRel 为空=根目录）。
func runShellCommandIn(ctx context.Context, box *Sandbox, dirRel, command string, timeout time.Duration) (string, error) {
	root, err := box.Resolve(".")
	if err != nil {
		return "", err
	}
	dir := root
	if strings.TrimSpace(dirRel) != "" {
		p, rerr := box.Resolve(dirRel)
		if rerr != nil {
			return "", fmt.Errorf("工作目录只能留在办公根目录里：%v", rerr)
		}
		info, serr := os.Stat(p)
		if serr != nil || !info.IsDir() {
			return "", fmt.Errorf("工作目录不存在：%s", dirRel)
		}
		if !pathWithin(root, CanonicalPath(p)) {
			return "", fmt.Errorf("工作目录只能是办公根目录里的子目录")
		}
		dir = p
	}
	name, args, err := shellInvocation(command)
	if err != nil {
		return "", err
	}
	sb, err := prepareShellSandbox(root)
	if err != nil {
		return "", err
	}
	text, runErr := runSandboxedCommand(ctx, timeout, dir, sb, name, args...)
	if runErr != nil {
		text += sandboxBoundaryHint(text)
	}
	return text, runErr
}

// powershellEncodingPreamble 把 PowerShell 的输出编码固定成 UTF-8。
// Windows PowerShell 5.1 默认按控制台代码页输出，中文会变成乱码；放在同一条 -Command 里，
// 不额外增加命令行行号。
const powershellEncodingPreamble = `[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false); $OutputEncoding = [System.Text.UTF8Encoding]::new($false); `

func shellInvocation(command string) (string, []string, error) {
	if p, lerr := lookPath("pwsh", "pwsh.exe"); lerr == nil {
		return p, []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command", powershellEncodingPreamble + command}, nil
	}
	if p, lerr := lookPath("powershell", "powershell.exe"); lerr == nil {
		return p, []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command", powershellEncodingPreamble + command}, nil
	}
	if p, lerr := lookPath("bash"); lerr == nil {
		return p, []string{"-lc", command}, nil
	}
	return "", nil, fmt.Errorf("机器上没找到可用的终端（pwsh / powershell / bash）")
}

// runSandboxedCommand 起进程、挂进沙箱、等结果；超时/取消时结束时整棵进程树。
func runSandboxedCommand(ctx context.Context, timeout time.Duration, dir string, sb *shellSandbox, name string, args ...string) (string, error) {
	if sb.cleanup != nil {
		defer sb.cleanup()
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = sb.env
	cmd.SysProcAttr = sb.sys
	// 孙进程还占着管道时 Wait 不会无限等（golang/go#8779）。
	cmd.WaitDelay = 5 * time.Second
	// 输出在读取阶段就限流，不先攒满再截断。
	out := newBoundedOutput(shellOutputLimit)
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("命令没启动起来：%v", err)
	}
	if sb.attach != nil {
		if err := sb.attach(cmd.Process.Pid); err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return "", err
		}
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return out.String(), err
	case <-cctx.Done():
		if sb.kill != nil {
			sb.kill(cmd.Process.Pid)
		} else {
			_ = cmd.Process.Kill()
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
		text := out.String()
		if ctx.Err() != nil {
			return text, fmt.Errorf("命令被取消")
		}
		return text, fmt.Errorf("命令超过 %s 还没结束，已连同它启动的子进程一起结束", timeout)
	}
}

// boundedOutput 在读取阶段就限流：保留开头一小段和结尾一大段，中间只计数不增长。
// 这样一条命令刷屏也不会把内存打满，也避免超时分支和复制协程抢同一块内存。
type boundedOutput struct {
	mu        sync.Mutex
	head      []byte
	tail      []byte
	headLimit int
	tailLimit int
	dropped   int64
}

func newBoundedOutput(limit int) *boundedOutput {
	if limit <= 0 {
		limit = 4096
	}
	head := limit / 5
	if head < 1 {
		head = 1
	}
	return &boundedOutput{headLimit: head, tailLimit: limit - head}
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	if room := b.headLimit - len(b.head); room > 0 {
		take := n
		if take > room {
			take = room
		}
		b.head = append(b.head, p[:take]...)
		p = p[take:]
	}
	if len(p) > 0 {
		b.tail = append(b.tail, p...)
		if over := len(b.tail) - b.tailLimit; over > 0 {
			b.dropped += int64(over)
			b.tail = b.tail[over:]
		}
	}
	return n, nil
}

func (b *boundedOutput) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	head := strings.ToValidUTF8(string(b.head), "")
	tail := strings.ToValidUTF8(string(b.tail), "")
	if b.dropped == 0 {
		return head + tail
	}
	return head + fmt.Sprintf("\n…（中间省略 %d 字节，输出过大）…\n", b.dropped) + tail
}

// commandTree 是一次普通子进程的进程树边界（Windows Job Object / POSIX 进程组）。
// 由平台文件构造；runCommand 用它保证超时/取消时不会留下后台进程。
type commandTree struct {
	sys     *syscall.SysProcAttr
	attach  func(pid int) error
	kill    func(pid int)
	cleanup func()
}

func killCommandTree(tree *commandTree, pid int) {
	if tree != nil && tree.kill != nil {
		tree.kill(pid)
		return
	}
	killProcessTree(pid)
}

// ensureShellRuntimeDirs 在沙箱根里建终端自己的运行目录（临时文件、各类缓存）。
// 这些目录都留在根内，子进程写缓存不会越界。
func ensureShellRuntimeDirs(root string) (string, error) {
	base := filepath.Join(root, ".sandbox")
	for _, d := range []string{
		"tmp", "home",
		filepath.Join("go", "cache"), filepath.Join("go", "mod"), filepath.Join("go", "path"),
		"npm", "pip", filepath.Join("xdg", "cache"), filepath.Join("xdg", "config"),
	} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o755); err != nil {
			return "", fmt.Errorf("创建终端沙箱目录失败：%w", err)
		}
	}
	return base, nil
}

// safeEnvKeys 允许透传给模型写的命令的环境变量（小写匹配）。
// 其余变量一律不继承，避免把宿主的 API key/token/password 送进子进程环境。
// 只保留定位工具链、临时目录与代理所必需的键；这份白名单不求完备，
// 新增工具链变量时在这里补，不要在调用点追加 os.Environ()。
var safeEnvKeys = map[string]bool{
	"path": true, "pathext": true, "comspec": true,
	"systemroot": true, "systemdrive": true, "windir": true,
	"temp": true, "tmp": true, "tmpdir": true,
	"userprofile": true, "homedrive": true, "homepath": true, "home": true,
	"appdata": true, "localappdata": true, "programdata": true,
	"programfiles": true, "programfiles(x86)": true, "programw6432": true,
	"commonprogramfiles": true, "commonprogramfiles(x86)": true,
	"psmodulepath": true, "number_of_processors": true, "processor_architecture": true,
	"os": true, "username": true, "lang": true, "lc_all": true, "lc_ctype": true,
	"http_proxy": true, "https_proxy": true, "all_proxy": true, "no_proxy": true,
	"npm_config_registry": true, "npm_config_proxy": true, "npm_config_https_proxy": true,
	"gopath": true, "goroot": true, "java_home": true, "node_path": true,
}

// sandboxEnvWith 继承当前环境里的安全键，再用 extra 覆盖（Windows 变量名不区分大小写）。
func sandboxEnvWith(extra map[string]string) []string {
	base := os.Environ()
	env := make([]string, 0, len(base)+len(extra))
	skip := make(map[string]bool, len(extra))
	for k := range extra {
		skip[strings.ToLower(k)] = true
	}
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		key := strings.ToLower(k)
		if skip[key] || !safeEnvKeys[key] {
			continue
		}
		env = append(env, kv)
	}
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	return env
}

// sandboxBoundaryHint 命令被系统权限拒绝时，补一句边界说明，别让模型以为是代码写错了。
func sandboxBoundaryHint(text string) string {
	if commandDeniedBySandbox(text) {
		return "\n（系统拒绝了这次访问：终端写入/删除只允许在当前办公根目录内，越界会被挡住）"
	}
	return ""
}

// commandDeniedBySandbox 辨认各平台/各 shell 在越界写入时的拒绝措辞。
func commandDeniedBySandbox(text string) bool {
	low := strings.ToLower(text)
	for _, marker := range []string{"access is denied", "access to the path", "permission denied", "unauthorizedaccess", "拒绝访问"} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

// checkOutputLimit 普通子进程（不经 shell 沙箱）保留的输出上限。
const checkOutputLimit = 12000

func runCommand(ctx context.Context, timeout time.Duration, dir, name string, args ...string) (string, error) {
	return runCommandLimited(ctx, timeout, dir, name, args, checkOutputLimit, nil)
}

// runCommandLimited 起一个普通子进程（不经 shell 沙箱）：
//   - 进程树边界：超时/取消时连同子进程一起结束（Windows Job Object / POSIX 进程组）；
//   - WaitDelay：孙进程占着管道时 Wait 也不会无限等；
//   - 读取阶段限流：不把整段输出先攒进内存；
//   - 最小环境变量集：不把宿主的密钥透给模型写的命令。
//
// watch 非空时每 200ms 调用一次，返回 true 表示提前中止（用于下载的字节限额看门狗）。
//
// 真实边界说明：这条路径不带低完整性令牌。run_project_check/git 需要完整权限；
// 低完整性令牌已评估为不可行（go/npm 构建要写缓存与临时目录，会被系统拒绝）。
// 所以它挡不住"读盘/联网"，进程树与超时只解决泄漏，不解决越界。启动告警与
// SECURITY.md 按"提示层、非安全边界"的口径写明，不再标成"已限制"。
func runCommandLimited(ctx context.Context, timeout time.Duration, dir, name string, args []string, outputLimit int, watch func() bool) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	// 只继承安全环境变量；不再注入 Python 专用编码变量。
	cmd.Env = sandboxEnvWith(nil)
	cmd.WaitDelay = 5 * time.Second
	out := newBoundedOutput(outputLimit)
	cmd.Stdout = out
	cmd.Stderr = out
	tree, terr := prepareCommandTree()
	if terr != nil {
		return "", terr
	}
	if tree != nil {
		cmd.SysProcAttr = tree.sys
		if tree.cleanup != nil {
			defer tree.cleanup()
		}
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	if tree != nil && tree.attach != nil {
		// 拿不到 Job 时仍允许命令跑（例如当前进程已在某个 Job 里），
		// 超时退化为按进程 id 结束，不静默吞掉失败。
		_ = tree.attach(cmd.Process.Pid)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var tick <-chan time.Time
	if watch != nil {
		t := time.NewTicker(200 * time.Millisecond)
		defer t.Stop()
		tick = t.C
	}
	for {
		select {
		case err := <-done:
			text := out.String()
			if err != nil {
				return text, err
			}
			return text, nil
		case <-cctx.Done():
			killCommandTree(tree, cmd.Process.Pid)
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
			if ctx.Err() != nil {
				return out.String(), fmt.Errorf("命令被取消")
			}
			return out.String(), fmt.Errorf("命令超过 %s 还没结束，已连同它启动的子进程一起结束", timeout)
		case <-tick:
			if watch != nil && watch() {
				killCommandTree(tree, cmd.Process.Pid)
				select {
				case <-done:
				case <-time.After(5 * time.Second):
				}
				return out.String(), fmt.Errorf("命令超过字节上限，已中止")
			}
		}
	}
}

// archiveErrorLine 从解压工具输出里挑真正的原因行（7z 首行是版本横幅）。
func archiveErrorLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if up := strings.ToUpper(t); strings.Contains(up, "ERROR") || strings.Contains(t, "Can not") {
			return truncateRunes(t, 160)
		}
	}
	return firstLine(s)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	return truncateRunes(strings.TrimSpace(s), 160)
}

// lastOutputLine 取输出里最后一行非空内容（curl -w 输出的 url_effective 在这里）。
func lastOutputLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(strings.TrimRight(lines[i], "\r")); line != "" {
			return line
		}
	}
	return ""
}

// truncateCheckOutput 检查/测试输出常把失败放在末尾，只截头会只剩一堆 PASS，
// 模型看不到真正的错误（#46 的 run_command 就是这样丢了 #1/#3 的失败信息）。
// 保留开头一小段和结尾一大段，中间标出省略字数。
func truncateCheckOutput(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	head := limit / 5
	tail := limit - head
	cut := len(r) - limit
	return string(r[:head]) + fmt.Sprintf("\n…（中间省略 %d 字，原文共 %d 字）…\n", cut, len(r)) + string(r[len(r)-tail:])
}

// downloadFileName 从 URL 里推一个安全的文件名；推不出来就用主机名加时间。
func downloadFileName(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "download-" + time.Now().Format("20060102-150405")
	}
	name := ""
	if q := u.Query(); q.Get("fname") != "" {
		name = q.Get("fname")
	} else if q.Get("filename") != "" {
		name = q.Get("filename")
	}
	if name == "" {
		name = filepath.Base(u.Path)
		if name == "/" || name == "." || name == "" {
			name = u.Hostname() + "-" + time.Now().Format("20060102-150405")
		}
	}
	if decoded, err := url.QueryUnescape(name); err == nil {
		name = decoded
	}
	name = sanitizeName(name)
	if name == "" {
		name = "download-" + time.Now().Format("20060102-150405")
	}
	return name
}

// resolveDownloadName 依次从响应头、URL、文件内容特征里推真实文件名。
// 群文件直链常见情况：URL 里 fname 为空、路径只剩 hash，只能靠 Content-Disposition
// 或 Content-Type / 文件头补回名字和后缀。
func resolveDownloadName(rawURL, disposition, contentType, filePath string) string {
	name := filenameFromDisposition(disposition)
	if name == "" {
		name = downloadFileName(rawURL)
	}
	name = sanitizeName(name)
	if name == "" {
		name = "download-" + time.Now().Format("20060102-150405")
	}
	if filepath.Ext(name) == "" {
		ext := extForContentType(contentType)
		if ext == "" {
			ext = sniffFileExt(filePath)
		}
		if ext != "" {
			name += ext
		}
	}
	return name
}

// parseDownloadHeaders 从 curl -D 的输出里取最终响应（最后一个 HTTP 块）的头。
func parseDownloadHeaders(raw string) (disposition, contentType string) {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	blocks := strings.Split(raw, "\n\n")
	for i := len(blocks) - 1; i >= 0; i-- {
		block := strings.TrimSpace(blocks[i])
		if !strings.HasPrefix(strings.ToUpper(block), "HTTP/") {
			continue
		}
		for _, line := range strings.Split(block, "\n") {
			k, v, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(k)) {
			case "content-disposition":
				disposition = strings.TrimSpace(v)
			case "content-type":
				contentType = strings.TrimSpace(v)
			}
		}
		return disposition, contentType
	}
	return "", ""
}

// filenameFromDisposition 解析 Content-Disposition 里的文件名，优先 RFC 5987 的 filename*。
func filenameFromDisposition(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	lower := strings.ToLower(v)
	if idx := strings.Index(lower, "filename*="); idx >= 0 {
		val := strings.TrimSpace(v[idx+len("filename*="):])
		if semi := strings.Index(val, ";"); semi >= 0 {
			val = val[:semi]
		}
		if sep := strings.Index(val, "''"); sep >= 0 {
			val = val[sep+2:]
		}
		val = strings.Trim(val, `"`)
		if dec, err := url.PathUnescape(val); err == nil {
			val = dec
		}
		return sanitizeName(val)
	}
	if idx := strings.Index(lower, "filename="); idx >= 0 {
		val := strings.TrimSpace(v[idx+len("filename="):])
		if strings.HasPrefix(val, `"`) {
			val = strings.TrimPrefix(val, `"`)
			if end := strings.Index(val, `"`); end >= 0 {
				val = val[:end]
			}
		} else if semi := strings.Index(val, ";"); semi >= 0 {
			val = val[:semi]
		}
		val = strings.TrimSpace(val)
		if dec, err := url.PathUnescape(val); err == nil {
			val = dec
		}
		return sanitizeName(val)
	}
	return ""
}

var contentTypeExt = map[string]string{
	"application/zip":              ".zip",
	"application/x-zip-compressed": ".zip",
	"application/x-7z-compressed":  ".7z",
	"application/x-rar-compressed": ".rar",
	"application/vnd.rar":          ".rar",
	"application/x-tar":            ".tar",
	"application/gzip":             ".gz",
	"application/x-gzip":           ".gz",
	"application/x-bzip2":          ".bz2",
	"application/x-xz":             ".xz",
	"application/pdf":              ".pdf",
	"application/json":             ".json",
	"text/plain":                   ".txt",
	"image/jpeg":                   ".jpg",
	"image/png":                    ".png",
	"image/gif":                    ".gif",
	"image/webp":                   ".webp",
	"audio/mpeg":                   ".mp3",
	"video/mp4":                    ".mp4",
}

func extForContentType(ct string) string {
	ct = strings.ToLower(strings.TrimSpace(strings.Split(ct, ";")[0]))
	return contentTypeExt[ct]
}

// sniffFileExt 根据文件头补扩展名，用来兜住既没有文件名也没有 Content-Type 的下载。
func sniffFileExt(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	var head [512]byte
	n, _ := f.Read(head[:])
	if n >= 4 && bytes.Equal(head[:4], []byte("PK\x03\x04")) {
		return ".zip"
	}
	if n >= 4 && bytes.Equal(head[:4], []byte("7z\xBC\xAF\x27\x1C")) {
		return ".7z"
	}
	if n >= 6 && bytes.Equal(head[:6], []byte("Rar!\x1A\x07")) {
		return ".rar"
	}
	if n >= 2 && head[0] == 0x1f && head[1] == 0x8b {
		return ".gz"
	}
	if n >= 4 && bytes.Equal(head[:4], []byte("%PDF")) {
		return ".pdf"
	}
	if n >= 8 && bytes.Equal(head[:8], []byte("\x89PNG\r\n\x1a\n")) {
		return ".png"
	}
	if n >= 3 && head[0] == 0xff && head[1] == 0xd8 && head[2] == 0xff {
		return ".jpg"
	}
	if n >= 6 && (bytes.Equal(head[:6], []byte("GIF87a")) || bytes.Equal(head[:6], []byte("GIF89a"))) {
		return ".gif"
	}
	if n >= 12 && bytes.Equal(head[:4], []byte("RIFF")) && bytes.Equal(head[8:12], []byte("WEBP")) {
		return ".webp"
	}
	if n >= 262 && bytes.Equal(head[257:262], []byte("ustar")) {
		return ".tar"
	}
	return ""
}

func sanitizeName(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	var b strings.Builder
	for _, r := range name {
		switch {
		case unicode.IsControl(r):
			continue
		case strings.ContainsRune(`<>:"/\|?*`, r):
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if len([]rune(out)) > 80 {
		out = string([]rune(out)[:80])
	}
	return strings.Trim(out, ". ")
}

func uniquePath(p string) string {
	if _, err := os.Stat(p); os.IsNotExist(err) {
		return p
	}
	ext := filepath.Ext(p)
	base := strings.TrimSuffix(p, ext)
	for i := 2; i < 1000; i++ {
		cand := fmt.Sprintf("%s-%d%s", base, i, ext)
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			return cand
		}
	}
	return fmt.Sprintf("%s-%d%s", base, time.Now().UnixNano(), ext)
}
