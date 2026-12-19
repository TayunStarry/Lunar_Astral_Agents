// priori-gguf-pack 打包 Priori-Routing 1 Tool 特制 GGUF 单文件。
//
// 输入：打包清单 JSON（各分段源文件与角色）
// 输出：标准 GGUF v3 单文件；所有子模型 KV / 张量名加 `<part>.` 前缀，
//       张量字节原样流式复制，仅重算 64 字节对齐偏移，不做量化或格式转换。
package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	ggufMagic      = "GGUF"
	ggufVersion    = 3
	ggufAlignment  = 64
	formatVersion  = 1
	packerVersion  = "priori-gguf-pack/1"
	ggufTypeU8     = 0
	ggufTypeI8     = 1
	ggufTypeU16    = 2
	ggufTypeI16    = 3
	ggufTypeU32    = 4
	ggufTypeI32    = 5
	ggufTypeF32    = 6
	ggufTypeBool   = 7
	ggufTypeString = 8
	ggufTypeArray  = 9
	ggufTypeU64    = 10
	ggufTypeI64    = 11
	ggufTypeF64    = 12
)

var scalarSize = map[uint32]uint64{
	ggufTypeU8: 1, ggufTypeI8: 1,
	ggufTypeU16: 2, ggufTypeI16: 2,
	ggufTypeU32: 4, ggufTypeI32: 4, ggufTypeF32: 4,
	ggufTypeBool: 1,
	ggufTypeU64: 8, ggufTypeI64: 8, ggufTypeF64: 8,
}

type typeInfo struct {
	blockSize uint64
	typeSize  uint64
}

// ggml 量化类型表：仅用于计算原始张量字节长度，不改变任何字节内容。
var ggmlTypes = map[uint32]typeInfo{
	0:  {1, 4},     // F32
	1:  {1, 2},     // F16
	2:  {32, 18},   // Q4_0
	3:  {32, 20},   // Q4_1
	6:  {32, 22},   // Q5_0
	7:  {32, 24},   // Q5_1
	8:  {32, 34},   // Q8_0
	9:  {32, 36},   // Q8_1
	10: {256, 84},  // Q2_K
	11: {256, 110}, // Q3_K
	12: {256, 144}, // Q4_K
	13: {256, 176}, // Q5_K
	14: {256, 210}, // Q6_K
	15: {256, 292}, // Q8_K
	16: {256, 66},  // IQ2_XXS
	17: {256, 74},  // IQ2_XS
	18: {256, 98},  // IQ3_XXS
	19: {256, 50},  // IQ1_S
	20: {32, 18},   // IQ4_NL
	21: {256, 110}, // IQ3_S
	22: {256, 82},  // IQ2_S
	23: {256, 136}, // IQ4_XS
	24: {1, 1},     // I8
	25: {1, 2},     // I16
	26: {1, 4},     // I32
	27: {1, 8},     // I64
	28: {1, 8},     // F64
	29: {256, 56},  // IQ1_M
	30: {1, 2},     // BF16
}

type manifestPart struct {
	Part   string `json:"part"`
	Kind   string `json:"kind"` // llm|vision_mmproj|audio_mmproj|audio_adapter|lora|spleeter|engram_blob
	Role   string `json:"role,omitempty"`
	Source string `json:"source"`
}

type manifest struct {
	Architecture  string         `json:"architecture"`
	FormatVersion uint32         `json:"format_version"`
	GeneralName   string         `json:"general_name"`
	Artifact      string         `json:"artifact"`
	Parts         []manifestPart `json:"parts"`
}

type kv struct {
	key string
	typ uint32
	raw []byte
}

type tensorInfo struct {
	name      string
	dims      []uint64
	typ       uint32
	offset    uint64
	size      uint64
	srcOffset int64
}

type loadedPart struct {
	spec      manifestPart
	src       *ggufFile
	engramRaw []byte
	sourceSHA string
	payloadSH string
	byteSize  uint64
	tcount    uint32
	arch      string
	contract  string
	loraID    string
	loraRank  uint32
	loraScale float32
}

type ggufFile struct {
	path      string
	fileSize  int64
	dataOff   int64
	alignment uint64
	kvs       []kv
	kvMap     map[string]int
	tensors   []tensorInfo
	tensorMap map[string]int
}

type countingWriter struct {
	w    io.Writer
	pos  int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.pos += int64(n)
	return n, err
}

func alignUp(v, a uint64) uint64 {
	if a == 0 {
		a = 32
	}
	return (v + a - 1) / a * a
}

func rString(r io.Reader, raw *bytesBuffer) (string, error) {
	var n uint64
	if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
		return "", err
	}
	if n > 1<<30 {
		return "", fmt.Errorf("字符串长度异常: %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", err
	}
	if raw != nil {
		raw.WriteU64(n)
		raw.Write(buf)
	}
	return string(buf), nil
}

// bytesBuffer 是一个极简字节缓冲，避免为大数组反复 append 造成额外分配。
type bytesBuffer struct {
	data []byte
}

func (b *bytesBuffer) Write(p []byte) (int, error) {
	b.data = append(b.data, p...)
	return len(p), nil
}
func (b *bytesBuffer) WriteByte(c byte) error { b.data = append(b.data, c); return nil }
func (b *bytesBuffer) WriteU32(v uint32)      { var x [4]byte; binary.LittleEndian.PutUint32(x[:], v); b.data = append(b.data, x[:]...) }
func (b *bytesBuffer) WriteU64(v uint64)      { var x [8]byte; binary.LittleEndian.PutUint64(x[:], v); b.data = append(b.data, x[:]...) }

func readExact(r io.Reader, n uint64) ([]byte, error) {
	if n > 1<<31 {
		return nil, fmt.Errorf("读取长度异常: %d", n)
	}
	buf := make([]byte, n)
	_, err := io.ReadFull(r, buf)
	return buf, err
}

func parseGGUF(path string) (*ggufFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return nil, err
	}
	if string(magic[:]) != ggufMagic {
		return nil, fmt.Errorf("%s: 不是 GGUF 文件", path)
	}
	var version uint32
	var tensorCount, kvCount uint64
	if err := binary.Read(f, binary.LittleEndian, &version); err != nil {
		return nil, err
	}
	if version != ggufVersion {
		return nil, fmt.Errorf("%s: 不支持的 GGUF 版本 %d", path, version)
	}
	if err := binary.Read(f, binary.LittleEndian, &tensorCount); err != nil {
		return nil, err
	}
	if err := binary.Read(f, binary.LittleEndian, &kvCount); err != nil {
		return nil, err
	}
	g := &ggufFile{path: path, fileSize: st.Size(), kvMap: map[string]int{}, tensorMap: map[string]int{}}
	readCount := 0
	for i := uint64(0); i < kvCount; i++ {
		key, err := rString(f, nil)
		if err != nil {
			return nil, fmt.Errorf("%s: KV key[%d]: %w", path, i, err)
		}
		var typ uint32
		if err := binary.Read(f, binary.LittleEndian, &typ); err != nil {
			return nil, err
		}
		raw, err := readValueRaw(f, typ)
		if err != nil {
			return nil, fmt.Errorf("%s: KV %s: %w", path, key, err)
		}
		if _, ok := g.kvMap[key]; ok {
			return nil, fmt.Errorf("%s: 重复 KV key: %s", path, key)
		}
		g.kvMap[key] = len(g.kvs)
		g.kvs = append(g.kvs, kv{key: key, typ: typ, raw: raw})
		readCount++
	}
	for i := uint64(0); i < tensorCount; i++ {
		name, err := rString(f, nil)
		if err != nil {
			return nil, fmt.Errorf("%s: tensor name[%d]: %w", path, i, err)
		}
		var nDims uint32
		if err := binary.Read(f, binary.LittleEndian, &nDims); err != nil {
			return nil, err
		}
		if nDims == 0 || nDims > 8 {
			return nil, fmt.Errorf("%s: 张量 %s 维度数非法: %d", path, name, nDims)
		}
		dims := make([]uint64, nDims)
		for d := range dims {
			if err := binary.Read(f, binary.LittleEndian, &dims[d]); err != nil {
				return nil, err
			}
		}
		var typ uint32
		var off uint64
		if err := binary.Read(f, binary.LittleEndian, &typ); err != nil {
			return nil, err
		}
		if err := binary.Read(f, binary.LittleEndian, &off); err != nil {
			return nil, err
		}
		size, err := tensorBytes(typ, dims)
		if err != nil {
			return nil, fmt.Errorf("%s: 张量 %s: %w", path, name, err)
		}
		if _, ok := g.tensorMap[name]; ok {
			return nil, fmt.Errorf("%s: 重复张量: %s", path, name)
		}
		g.tensorMap[name] = len(g.tensors)
		g.tensors = append(g.tensors, tensorInfo{name: name, dims: dims, typ: typ, offset: off, size: size})
	}
	align := g.kvU32("general.alignment", 32)
	if align == 0 || align > 1<<20 {
		return nil, fmt.Errorf("%s: general.alignment 非法: %d", path, align)
	}
	g.alignment = uint64(align)
	pos, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, err
	}
	g.dataOff = int64(alignUp(uint64(pos), g.alignment))
	if g.dataOff > g.fileSize {
		return nil, fmt.Errorf("%s: 数据区偏移越界", path)
	}
	for i := range g.tensors {
		t := &g.tensors[i]
		t.srcOffset = g.dataOff + int64(t.offset)
		if t.srcOffset < g.dataOff || t.srcOffset+int64(t.size) > g.fileSize {
			return nil, fmt.Errorf("%s: 张量 %s 数据越界", path, t.name)
		}
	}
	_ = readCount
	return g, nil
}

func readValueRaw(f *os.File, typ uint32) ([]byte, error) {
	if sz, ok := scalarSize[typ]; ok {
		return readExact(f, sz)
	}
	if typ == ggufTypeString {
		var b bytesBuffer
		if _, err := rString(f, &b); err != nil {
			return nil, err
		}
		return b.data, nil
	}
	if typ == ggufTypeArray {
		var b bytesBuffer
		var elem uint32
		var count uint64
		if err := binary.Read(f, binary.LittleEndian, &elem); err != nil {
			return nil, err
		}
		if err := binary.Read(f, binary.LittleEndian, &count); err != nil {
			return nil, err
		}
		b.WriteU32(elem)
		b.WriteU64(count)
		if elem == ggufTypeArray {
			return nil, errors.New("不支持嵌套数组")
		}
		if elem == ggufTypeString {
			if count > 1<<28 {
				return nil, fmt.Errorf("字符串数组过大: %d", count)
			}
			for i := uint64(0); i < count; i++ {
				if _, err := rString(f, &b); err != nil {
					return nil, err
				}
			}
			return b.data, nil
		}
		sz, ok := scalarSize[elem]
		if !ok {
			return nil, fmt.Errorf("不支持的数组元素类型: %d", elem)
		}
		if count > 1<<28 || count > (1<<31)/sz {
			return nil, fmt.Errorf("数组过大: count=%d", count)
		}
		buf := make([]byte, count*sz)
		if _, err := io.ReadFull(f, buf); err != nil {
			return nil, err
		}
		b.data = append(b.data, buf...)
		return b.data, nil
	}
	return nil, fmt.Errorf("不支持的 KV 类型: %d", typ)
}

func tensorBytes(typ uint32, dims []uint64) (uint64, error) {
	info, ok := ggmlTypes[typ]
	if !ok {
		return 0, fmt.Errorf("不支持的 ggml 张量类型: %d", typ)
	}
	if len(dims) == 0 || dims[0] == 0 {
		return 0, errors.New("空维度")
	}
	if dims[0]%info.blockSize != 0 {
		return 0, fmt.Errorf("首维 %d 不能被块大小 %d 整除（type=%d）", dims[0], info.blockSize, typ)
	}
	rows := uint64(1)
	for _, d := range dims[1:] {
		if d != 0 && rows > (1<<62)/d {
			return 0, errors.New("元素数溢出")
		}
		rows *= d
	}
	blocksPerRow := dims[0] / info.blockSize
	if blocksPerRow != 0 && rows > (1<<62)/(blocksPerRow*info.typeSize) {
		return 0, errors.New("字节数溢出")
	}
	return rows * blocksPerRow * info.typeSize, nil
}

func (g *ggufFile) rawOf(key string) (kv, bool) {
	i, ok := g.kvMap[key]
	if !ok {
		return kv{}, false
	}
	return g.kvs[i], true
}

func decodeU32(raw []byte, typ uint32) (uint32, bool) {
	switch typ {
	case ggufTypeU8:
		return uint32(raw[0]), len(raw) >= 1
	case ggufTypeU16:
		return uint32(binary.LittleEndian.Uint16(raw)), len(raw) >= 2
	case ggufTypeU32:
		return binary.LittleEndian.Uint32(raw), len(raw) >= 4
	case ggufTypeU64:
		return uint32(binary.LittleEndian.Uint64(raw)), len(raw) >= 8
	}
	return 0, false
}

func (g *ggufFile) kvU32(key string, fallback uint32) uint32 {
	v, ok := g.rawOf(key)
	if !ok {
		return fallback
	}
	if x, ok := decodeU32(v.raw, v.typ); ok {
		return x
	}
	return fallback
}

func (g *ggufFile) kvString(key string) (string, bool) {
	v, ok := g.rawOf(key)
	if !ok || v.typ != ggufTypeString || len(v.raw) < 8 {
		return "", false
	}
	n := binary.LittleEndian.Uint64(v.raw[:8])
	if n > uint64(len(v.raw)-8) {
		return "", false
	}
	return string(v.raw[8 : 8+n]), true
}

func (g *ggufFile) kvF32(key string, fallback float32) float32 {
	v, ok := g.rawOf(key)
	if !ok || v.typ != ggufTypeF32 || len(v.raw) < 4 {
		return fallback
	}
	bits := binary.LittleEndian.Uint32(v.raw)
	return math.Float32frombits(bits)
}

func (g *ggufFile) arrStrings(key string) ([]string, bool) {
	v, ok := g.rawOf(key)
	if !ok || v.typ != ggufTypeArray || len(v.raw) < 12 {
		return nil, false
	}
	elem := binary.LittleEndian.Uint32(v.raw[:4])
	if elem != ggufTypeString {
		return nil, false
	}
	count := binary.LittleEndian.Uint64(v.raw[4:12])
	pos := 12
	out := make([]string, 0, count)
	for i := uint64(0); i < count; i++ {
		if pos+8 > len(v.raw) {
			return nil, false
		}
		n := binary.LittleEndian.Uint64(v.raw[pos : pos+8])
		pos += 8
		if n > uint64(len(v.raw)-pos) {
			return nil, false
		}
		out = append(out, string(v.raw[pos:pos+int(n)]))
		pos += int(n)
	}
	return out, true
}

// encKV 构造指定类型的 KV。
func encKVString(key, value string) kv {
	b := make([]byte, 8+len(value))
	binary.LittleEndian.PutUint64(b[:8], uint64(len(value)))
	copy(b[8:], value)
	return kv{key: key, typ: ggufTypeString, raw: b}
}

func encKVU32(key string, value uint32) kv {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, value)
	return kv{key: key, typ: ggufTypeU32, raw: b}
}

func encKVU64(key string, value uint64) kv {
	b := make([]byte, 8)
	binary.LittleEndian.PutUint64(b, value)
	return kv{key: key, typ: ggufTypeU64, raw: b}
}

func encKVF32(key string, value float32) kv {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, math.Float32bits(value))
	return kv{key: key, typ: ggufTypeF32, raw: b}
}

func encKVStrings(key string, values []string) kv {
	b := make([]byte, 0, 12)
	var hdr [12]byte
	binary.LittleEndian.PutUint32(hdr[:4], ggufTypeString)
	binary.LittleEndian.PutUint64(hdr[4:], uint64(len(values)))
	b = append(b, hdr[:]...)
	for _, s := range values {
		var l [8]byte
		binary.LittleEndian.PutUint64(l[:], uint64(len(s)))
		b = append(b, l[:]...)
		b = append(b, s...)
	}
	return kv{key: key, typ: ggufTypeArray, raw: b}
}

func encKVU8Array(key string, data []byte) kv {
	b := make([]byte, 12+len(data))
	binary.LittleEndian.PutUint32(b[:4], ggufTypeU8)
	binary.LittleEndian.PutUint64(b[4:12], uint64(len(data)))
	copy(b[12:], data)
	return kv{key: key, typ: ggufTypeArray, raw: b}
}

func kvEncodedSize(k kv) uint64 {
	return 8 + uint64(len(k.key)) + 4 + uint64(len(k.raw))
}

func tensorInfoSize(name string, nDims int) uint64 {
	return 8 + uint64(len(name)) + 4 + uint64(8*nDims) + 4 + 8
}

func writeString(w io.Writer, s string) error {
	if err := binary.Write(w, binary.LittleEndian, uint64(len(s))); err != nil {
		return err
	}
	_, err := io.WriteString(w, s)
	return err
}

func writeKV(w io.Writer, k kv) error {
	if err := writeString(w, k.key); err != nil {
		return err
	}
	if err := binary.Write(w, binary.LittleEndian, k.typ); err != nil {
		return err
	}
	_, err := w.Write(k.raw)
	return err
}

func fileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// payloadHash 按张量名排序后串联原始字节计算 SHA-256。
func payloadHashFromSource(g *ggufFile) (string, error) {
	f, err := os.Open(g.path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	order := make([]int, len(g.tensors))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool { return g.tensors[order[a]].name < g.tensors[order[b]].name })
	h := sha256.New()
	for _, idx := range order {
		t := g.tensors[idx]
		sr := io.NewSectionReader(f, t.srcOffset, int64(t.size))
		if _, err := io.Copy(h, sr); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func payloadHashFromOutput(g *ggufFile, prefix string) (string, int, uint64, error) {
	f, err := os.Open(g.path)
	if err != nil {
		return "", 0, 0, err
	}
	defer f.Close()
	type item struct {
		name string
		t    tensorInfo
	}
	var items []item
	var total uint64
	for _, t := range g.tensors {
		if !strings.HasPrefix(t.name, prefix) {
			continue
		}
		items = append(items, item{name: strings.TrimPrefix(t.name, prefix), t: t})
		total += t.size
	}
	sort.Slice(items, func(a, b int) bool { return items[a].name < items[b].name })
	h := sha256.New()
	for _, it := range items {
		sr := io.NewSectionReader(f, it.t.srcOffset, int64(it.t.size))
		if _, err := io.Copy(h, sr); err != nil {
			return "", 0, 0, err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), len(items), total, nil
}

func artKindRoute(kind, role string) string {
	switch kind {
	case "llm":
		return "priori.routing.llm"
	case "vision_mmproj":
		return "priori.routing.vision"
	case "audio_mmproj":
		return "priori.routing.audio"
	case "audio_adapter":
		return "priori.routing.audio_adapter"
	case "lora":
		return "priori.routing.lora." + role
	case "spleeter":
		return "priori.routing.vocal_separator"
	case "engram_blob":
		return "priori.routing.engram"
	}
	return ""
}

func verboseFatal(msg string, args ...any) {
	fmt.Fprintf(os.Stderr, "错误: "+msg+"\n", args...)
	os.Exit(1)
}

func main() {
	manifestPath := flag.String("manifest", "", "打包清单 JSON")
	outPath := flag.String("out", "", "输出 GGUF 路径")
	rootDir := flag.String("root", ".", "清单内相对路径的根目录")
	verifyOnly := flag.Bool("verify", false, "打包后重新读取并逐分段校验")
	flag.Parse()
	if *manifestPath == "" || *outPath == "" {
		verboseFatal("必须提供 --manifest 与 --out")
	}
	rawManifest, err := os.ReadFile(*manifestPath)
	if err != nil {
		verboseFatal("读取清单失败: %v", err)
	}
	var mf manifest
	if err := json.Unmarshal(rawManifest, &mf); err != nil {
		verboseFatal("解析清单失败: %v", err)
	}
	if mf.Architecture == "" {
		mf.Architecture = "priori_routing"
	}
	if mf.FormatVersion == 0 {
		mf.FormatVersion = formatVersion
	}
	if mf.FormatVersion != formatVersion {
		verboseFatal("清单 format_version=%d 与打包器 %d 不一致", mf.FormatVersion, formatVersion)
	}
	if mf.GeneralName == "" {
		mf.GeneralName = "Priori-Routing 1 0.8B Tool"
	}
	if mf.Artifact == "" {
		mf.Artifact = "Priori-Routing 1 0.8b Tool"
	}
	if len(mf.Parts) == 0 {
		verboseFatal("清单没有分段")
	}

	resolve := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(*rootDir, p)
	}

	parts := make([]loadedPart, 0, len(mf.Parts))
	seenParts := map[string]bool{}
	for _, spec := range mf.Parts {
		if spec.Part == "" || spec.Kind == "" || spec.Source == "" {
			verboseFatal("分段定义缺失 part/kind/source: %+v", spec)
		}
		if strings.ContainsAny(spec.Part, " /\\") {
			verboseFatal("分段名非法: %q", spec.Part)
		}
		if seenParts[spec.Part] {
			verboseFatal("分段重复: %s", spec.Part)
		}
		seenParts[spec.Part] = true
		if (spec.Kind == "lora") != (spec.Role != "") {
			verboseFatal("LoRA 分段必须且只能提供 role: %+v", spec)
		}
		path := resolve(spec.Source)
		lp := loadedPart{spec: spec}
		sha, _, err := fileSHA256(path)
		if err != nil {
			verboseFatal("计算 %s SHA-256 失败: %v", path, err)
		}
		lp.sourceSHA = sha
		if spec.Kind == "engram_blob" {
			data, err := os.ReadFile(path)
			if err != nil {
				verboseFatal("读取 Engram 表失败: %v", err)
			}
			if len(data) < 8 || string(data[:8]) != "Q35ENG1\x00" {
				verboseFatal("Engram 表不是 Q35ENG1 格式: %s", path)
			}
			lp.engramRaw = data
			lp.payloadSH = hex.EncodeToString(func() []byte { h := sha256.Sum256(data); return h[:] }())
			lp.byteSize = uint64(len(data))
			lp.arch = "q35eng1"
			lp.contract = "engram_v1"
			lp.tcount = 0
			parts = append(parts, lp)
			continue
		}
		src, err := parseGGUF(path)
		if err != nil {
			verboseFatal("解析源 GGUF %s 失败: %v", path, err)
		}
		lp.src = src
		arch, _ := src.kvString("general.architecture")
		lp.arch = arch
		switch spec.Kind {
		case "llm":
			if arch != "minilunar-gram-lora" && arch != "qwen35" {
				verboseFatal("llm 分段架构不支持: %s (%s)", arch, path)
			}
		case "vision_mmproj":
			if arch != "clip" {
				verboseFatal("vision 分段不是 clip 架构: %s", path)
			}
		case "audio_mmproj":
			if arch != "clip" {
				verboseFatal("audio 分段不是 clip 架构: %s", path)
			}
		case "audio_adapter":
			if arch != "qwen35_omni_audio" {
				verboseFatal("adapter 分段不是 qwen35_omni_audio: %s", path)
			}
			if src.kvU32("qwen35.audio_contract_version", 0) != 2 {
				verboseFatal("adapter 分段契约版本不是 v2: %s", path)
			}
			if activation, _ := src.kvString("qwen35.audio.activation"); activation != "linear" {
				verboseFatal("adapter 分段不是单层线性桥接: %s", path)
			}
			lp.contract = "audio_contract=2"
		case "lora":
			if arch != "qwen35_lora" {
				verboseFatal("LoRA 分段不是 qwen35_lora: %s", path)
			}
			if src.kvU32("qwen35.lora_contract_version", 0) != 1 {
				verboseFatal("LoRA 分段契约版本不是 v1: %s", path)
			}
			lp.contract = "lora_contract=1"
			lp.loraID, _ = src.kvString("qwen35.lora_id")
			lp.loraRank = src.kvU32("qwen35.lora_rank", 0)
			lp.loraScale = src.kvF32("qwen35.lora_scale", 1.0)
			if lp.loraID == "" || lp.loraRank == 0 {
				verboseFatal("LoRA 缺少 lora_id/lora_rank: %s", path)
			}
		case "spleeter":
			if src.kvU32("spleeter.version", 0) != 1 {
				verboseFatal("spleeter 分段不是 v1: %s", path)
			}
			lp.contract = "spleeter_version=1"
		default:
			verboseFatal("未知分段 kind: %s", spec.Kind)
		}
		lp.tcount = uint32(len(src.tensors))
		for _, t := range src.tensors {
			lp.byteSize += t.size
		}
		ph, err := payloadHashFromSource(src)
		if err != nil {
			verboseFatal("计算分段 %s 载荷哈希失败: %v", spec.Part, err)
		}
		lp.payloadSH = ph
		parts = append(parts, lp)
		fmt.Printf("[part] %-12s %-14s tensors=%4d bytes=%d arch=%s\n", spec.Part, spec.Kind, lp.tcount, lp.byteSize, lp.arch)
	}

	// 构建根元数据。
	var rootKVs []kv
	rootKVs = append(rootKVs,
		encKVString("general.architecture", mf.Architecture),
		encKVString("general.name", mf.GeneralName),
		encKVString("general.type", "model"),
		encKVString("general.size_label", "0.8B"),
		encKVU32("general.file_type", 0),
		encKVU32("general.alignment", ggufAlignment),
		encKVU32("priori.format_version", mf.FormatVersion),
		encKVString("priori.model_version", "1"),
		encKVString("priori.artifact", mf.Artifact),
	)
	partNames := make([]string, 0, len(parts))
	for _, p := range parts {
		partNames = append(partNames, p.spec.Part)
	}
	rootKVs = append(rootKVs, encKVStrings("priori.parts", partNames))
	for _, p := range parts {
		prefix := "priori.part." + p.spec.Part + "."
		rootKVs = append(rootKVs,
			encKVString(prefix+"kind", p.spec.Kind),
			encKVString(prefix+"architecture", p.arch),
			encKVString(prefix+"source_name", filepath.Base(p.spec.Source)),
			encKVString(prefix+"source_sha256", p.sourceSHA),
			encKVString(prefix+"payload_sha256", p.payloadSH),
			encKVU32(prefix+"tensor_count", p.tcount),
			encKVU64(prefix+"byte_size", p.byteSize),
		)
		if p.contract != "" {
			rootKVs = append(rootKVs, encKVString(prefix+"contract", p.contract))
		}
		if p.spec.Kind == "lora" {
			rootKVs = append(rootKVs,
				encKVString(prefix+"role", p.spec.Role),
				encKVString(prefix+"lora_id", p.loraID),
				encKVU32(prefix+"rank", p.loraRank),
				encKVF32(prefix+"scale", p.loraScale),
			)
		}
	}
	// 路由键：各角色唯一。
	routeKindRole := map[string]string{
		"llm": "priori.routing.llm", "vision_mmproj": "priori.routing.vision",
		"audio_mmproj": "priori.routing.audio", "audio_adapter": "priori.routing.audio_adapter",
		"spleeter": "priori.routing.vocal_separator", "engram_blob": "priori.routing.engram",
	}
	gotRoute := map[string]bool{}
	for _, p := range parts {
		key := routeKindRole[p.spec.Kind]
		if p.spec.Kind == "lora" {
			key = "priori.routing.lora." + p.spec.Role
		}
		if key == "" {
			verboseFatal("无法生成路由键: %s", p.spec.Kind)
		}
		if gotRoute[key] {
			verboseFatal("路由键重复: %s", key)
		}
		gotRoute[key] = true
		rootKVs = append(rootKVs, encKVString(key, p.spec.Part))
		if p.spec.Kind == "lora" {
			// 角色 → LoRA ID 直接随模型文件发布，运行期无需再在外部配置重复声明。
			rootKVs = append(rootKVs, encKVString("priori.routing.lora_id."+p.spec.Role, p.loraID))
		}
	}
	requiredRoutes := []string{
		"priori.routing.llm", "priori.routing.vision", "priori.routing.audio",
		"priori.routing.audio_adapter", "priori.routing.engram",
		"priori.routing.lora.router", "priori.routing.lora.search", "priori.routing.lora.tool",
		"priori.routing.lora.asr",
		"priori.routing.vocal_separator",
	}
	for _, k := range requiredRoutes {
		if !gotRoute[k] {
			verboseFatal("清单缺少必需路由: %s", k)
		}
	}
	rootKVs = append(rootKVs,
		encKVStrings("priori.capabilities", []string{
			"text_embed", "vision_embed", "vision_chat", "asr_transcribe",
			"vocal_separate", "engram_chat", "search_route", "search_digest",
			"watch_impression", "watch_select", "watch_keywords",
		}),
		encKVString("priori.engram.format", "Q35ENG1"),
		encKVString("priori.build.tool", packerVersion),
		encKVString("priori.build.created_utc", time.Now().UTC().Format(time.RFC3339)),
		encKVString("priori.build.manifest_sha256", func() string {
			h := sha256.Sum256(rawManifest)
			return hex.EncodeToString(h[:])
		}()),
	)
	// 前缀分区元数据与张量。
	var allKVs []kv
	allKVs = append(allKVs, rootKVs...)
	kvSeen := map[string]bool{}
	for _, k := range allKVs {
		kvSeen[k.key] = true
	}
	type outTensor struct {
		name      string
		dims      []uint64
		typ       uint32
		offset    uint64
		size      uint64
		srcPath   string
		srcOffset int64
	}
	var outTensors []outTensor
	var cursor uint64
	for _, p := range parts {
		prefix := p.spec.Part + "."
		if p.spec.Kind == "engram_blob" {
			// Engram 原始二进制以 UINT8 数组存 KV；同时提供分区内元数据以便统一视图。
			added := []kv{
				encKVString(prefix+"general.architecture", p.arch),
				encKVString(prefix+"engram.format", "Q35ENG1"),
				encKVU32(prefix+"engram.vocab_size", 248320),
				encKVU8Array(prefix+"engram.bytes", p.engramRaw),
				encKVString(prefix+"engram.sha256", p.payloadSH),
			}
			for _, k := range added {
				if kvSeen[k.key] {
					verboseFatal("KV 键冲突: %s", k.key)
				}
				kvSeen[k.key] = true
				allKVs = append(allKVs, k)
			}
			continue
		}
		for _, k := range p.src.kvs {
			nk := kv{key: prefix + k.key, typ: k.typ, raw: k.raw}
			if kvSeen[nk.key] {
				verboseFatal("KV 键冲突: %s", nk.key)
			}
			kvSeen[nk.key] = true
			allKVs = append(allKVs, nk)
		}
		for _, t := range p.src.tensors {
			cursor = alignUp(cursor, ggufAlignment)
			outTensors = append(outTensors, outTensor{
				name: prefix + t.name, dims: t.dims, typ: t.typ, offset: cursor,
				size: t.size, srcPath: p.src.path, srcOffset: t.srcOffset,
			})
			cursor += t.size
		}
	}

	// 计算头部尺寸以确定数据区起点。
	var headerPos uint64 = 24 // magic + version + tensor_count + kv_count
	for _, k := range allKVs {
		headerPos += kvEncodedSize(k)
	}
	for _, t := range outTensors {
		headerPos += tensorInfoSize(t.name, len(t.dims))
	}
	dataStart := alignUp(headerPos, ggufAlignment)

	if err := os.MkdirAll(filepath.Dir(*outPath), 0755); err != nil && filepath.Dir(*outPath) != "." {
		verboseFatal("创建输出目录失败: %v", err)
	}
	tmpPath := *outPath + ".tmp"
	outFile, err := os.Create(tmpPath)
	if err != nil {
		verboseFatal("创建临时输出失败: %v", err)
	}
	bw := bufio.NewWriterSize(outFile, 4<<20)
	cw := &countingWriter{w: bw}
	writeFatal := func(err error) {
		if err != nil {
			outFile.Close()
			os.Remove(tmpPath)
			verboseFatal("写入失败: %v", err)
		}
	}
	// Header
	writeFatal(binary.Write(cw, binary.LittleEndian, []byte(ggufMagic)))
	writeFatal(binary.Write(cw, binary.LittleEndian, uint32(ggufVersion)))
	writeFatal(binary.Write(cw, binary.LittleEndian, uint64(len(outTensors))))
	writeFatal(binary.Write(cw, binary.LittleEndian, uint64(len(allKVs))))
	for _, k := range allKVs {
		writeFatal(writeKV(cw, k))
	}
	for _, t := range outTensors {
		writeFatal(writeString(cw, t.name))
		writeFatal(binary.Write(cw, binary.LittleEndian, uint32(len(t.dims))))
		for _, d := range t.dims {
			writeFatal(binary.Write(cw, binary.LittleEndian, d))
		}
		writeFatal(binary.Write(cw, binary.LittleEndian, t.typ))
		writeFatal(binary.Write(cw, binary.LittleEndian, t.offset))
	}
	if uint64(cw.pos) != headerPos {
		writeFatal(fmt.Errorf("头部长度计算不一致: got %d want %d", cw.pos, headerPos))
	}
	if dataStart > headerPos {
		writeFatal(binary.Write(cw, binary.LittleEndian, make([]byte, dataStart-headerPos)))
	}
	// Data：按输出张量顺序流式复制原始字节，间隙补零到 64 字节对齐。
	openSources := map[string]*os.File{}
	defer func() {
		for _, f := range openSources {
			f.Close()
		}
	}()
	var written uint64
	for i, t := range outTensors {
		if t.offset < written {
			writeFatal(fmt.Errorf("张量 %s 偏移回退", t.name))
		}
		if t.offset > written {
			writeFatal(binary.Write(cw, binary.LittleEndian, make([]byte, t.offset-written)))
			written = t.offset
		}
		sf := openSources[t.srcPath]
		if sf == nil {
			var err error
			sf, err = os.Open(t.srcPath)
			if err != nil {
				writeFatal(err)
			}
			openSources[t.srcPath] = sf
		}
		sr := io.NewSectionReader(sf, t.srcOffset, int64(t.size))
		if _, err := io.CopyN(cw, sr, int64(t.size)); err != nil {
			writeFatal(fmt.Errorf("拷贝张量 %s 失败: %w", t.name, err))
		}
		written += t.size
		if i == len(outTensors)-1 && written%ggufAlignment != 0 {
			pad := ggufAlignment - written%ggufAlignment
			writeFatal(binary.Write(cw, binary.LittleEndian, make([]byte, pad)))
			written += pad
		}
	}
	writeFatal(bw.Flush())
	writeFatal(outFile.Sync())
	writeFatal(outFile.Close())
	for _, f := range openSources {
		f.Close()
	}
	openSources = map[string]*os.File{}
	if err := os.Rename(tmpPath, *outPath); err != nil {
		os.Remove(tmpPath)
		verboseFatal("提交输出文件失败: %v", err)
	}
	outStat, _ := os.Stat(*outPath)
	outSHA, _, _ := fileSHA256(*outPath)
	fmt.Printf("已生成 %s\n", *outPath)
	fmt.Printf("  bytes=%d (%.2f MiB) sha256=%s\n", outStat.Size(), float64(outStat.Size())/(1<<20), outSHA)
	fmt.Printf("  tensors=%d kv=%d data_offset=%d\n", len(outTensors), len(allKVs), dataStart)

	if *verifyOnly {
		if err := verifyOutput(*outPath, parts); err != nil {
			verboseFatal("校验失败: %v", err)
		}
		fmt.Println("--verify 通过：分段、张量、字节哈希与源文件一致")
	}
}

func verifyOutput(outPath string, parts []loadedPart) error {
	out, err := parseGGUF(outPath)
	if err != nil {
		return fmt.Errorf("解析输出失败: %w", err)
	}
	arch, _ := out.kvString("general.architecture")
	if arch != "priori_routing" {
		return fmt.Errorf("输出架构错误: %q", arch)
	}
	if out.kvU32("priori.format_version", 0) != formatVersion {
		return fmt.Errorf("输出 format_version 错误")
	}
	if out.kvU32("general.alignment", 0) != ggufAlignment {
		return fmt.Errorf("输出 alignment 错误: %d", out.kvU32("general.alignment", 0))
	}
	partNames := make([]string, 0, len(parts))
	for _, p := range parts {
		partNames = append(partNames, p.spec.Part)
	}
	gotParts, ok := out.arrStrings("priori.parts")
	if !ok || len(gotParts) != len(partNames) {
		return fmt.Errorf("priori.parts 数量不一致: got=%v want=%v", gotParts, partNames)
	}
	for i := range partNames {
		if gotParts[i] != partNames[i] {
			return fmt.Errorf("priori.parts[%d] = %q, want %q", i, gotParts[i], partNames[i])
		}
	}
	expectedRoutes := map[string]string{
		"llm": "priori.routing.llm", "vision_mmproj": "priori.routing.vision",
		"audio_mmproj": "priori.routing.audio", "audio_adapter": "priori.routing.audio_adapter",
		"spleeter": "priori.routing.vocal_separator", "engram_blob": "priori.routing.engram",
	}
	for _, p := range parts {
		part := p.spec.Part
		meta := "priori.part." + part + "."
		if v, _ := out.kvString(meta + "kind"); v != p.spec.Kind {
			return fmt.Errorf("分段 %s kind 不匹配: %q", part, v)
		}
		if v, _ := out.kvString(meta + "architecture"); v != p.arch {
			return fmt.Errorf("分段 %s architecture 不匹配: %q", part, v)
		}
		if v, _ := out.kvString(meta + "source_sha256"); v != p.sourceSHA {
			return fmt.Errorf("分段 %s source_sha256 不匹配", part)
		}
		if v, _ := out.kvString(meta + "payload_sha256"); v != p.payloadSH {
			return fmt.Errorf("分段 %s payload_sha256 不匹配", part)
		}
		if out.kvU32(meta+"tensor_count", 0) != p.tcount {
			return fmt.Errorf("分段 %s tensor_count 不匹配", part)
		}
		if v, ok := out.rawOf(meta + "byte_size"); !ok || len(v.raw) != 8 ||
			binary.LittleEndian.Uint64(v.raw) != p.byteSize {
			return fmt.Errorf("分段 %s byte_size 不匹配", part)
		}
		rk := expectedRoutes[p.spec.Kind]
		if p.spec.Kind == "lora" {
			rk = "priori.routing.lora." + p.spec.Role
			if v, _ := out.kvString("priori.routing.lora_id." + p.spec.Role); v != p.loraID {
				return fmt.Errorf("LoRA 角色 %s 的 lora_id = %q, want %q", p.spec.Role, v, p.loraID)
			}
		}
		if v, _ := out.kvString(rk); v != part {
			return fmt.Errorf("路由键 %s = %q, want %q", rk, v, part)
		}
		if p.spec.Kind == "engram_blob" {
			if v, _ := out.kvString(part+".general.architecture"); v != p.arch {
				return fmt.Errorf("Engram 分区架构不匹配: %q", v)
			}
			bytesKV, ok := out.rawOf(part + ".engram.bytes")
			if !ok || bytesKV.typ != ggufTypeArray || len(bytesKV.raw) < 12 {
				return fmt.Errorf("Engram 缺少 UINT8 bytes 数组")
			}
			if binary.LittleEndian.Uint32(bytesKV.raw[:4]) != ggufTypeU8 {
				return fmt.Errorf("Engram bytes 数组元素不是 UINT8")
			}
			n := binary.LittleEndian.Uint64(bytesKV.raw[4:12])
			data := bytesKV.raw[12:]
			if n != uint64(len(data)) || uint64(len(data)) != p.byteSize {
				return fmt.Errorf("Engram bytes 长度不匹配: header=%d data=%d want=%d", n, len(data), p.byteSize)
			}
			h := sha256.Sum256(data)
			if hex.EncodeToString(h[:]) != p.payloadSH {
				return fmt.Errorf("Engram bytes 哈希不匹配")
			}
			continue
		}
		// 源 GGUF 元数据必须逐键保留（仅加前缀，类型与值字节一致）。
		prefix := part + "."
		for _, k := range p.src.kvs {
			nk, ok := out.rawOf(prefix + k.key)
			if !ok {
				return fmt.Errorf("分段 %s 缺少元数据键: %s", part, prefix+k.key)
			}
			if nk.typ != k.typ || !bytesEqual(nk.raw, k.raw) {
				return fmt.Errorf("分段 %s 元数据不一致: %s", part, prefix+k.key)
			}
		}
		// 源张量必须在输出中同名（加前缀）且维度/类型/字节数一致；数量不能多也不能少。
		gotCount, gotBytes, gotHash, err := payloadStatsFromOutput(out, prefix)
		if err != nil {
			return fmt.Errorf("统计分段 %s 张量失败: %w", part, err)
		}
		if uint32(gotCount) != p.tcount || gotBytes != p.byteSize {
			return fmt.Errorf("分段 %s 张量统计不一致: count=%d/%d bytes=%d/%d", part, gotCount, p.tcount, gotBytes, p.byteSize)
		}
		if gotHash != p.payloadSH {
			return fmt.Errorf("分段 %s 张量载荷哈希不一致", part)
		}
		for _, t := range p.src.tensors {
			idx, ok := out.tensorMap[prefix+t.name]
			if !ok {
				return fmt.Errorf("分段 %s 缺少张量: %s", part, t.name)
			}
			got := out.tensors[idx]
			if got.typ != t.typ || got.size != t.size || len(got.dims) != len(t.dims) {
				return fmt.Errorf("分段 %s 张量 %s 类型/大小/维度数不一致", part, t.name)
			}
			for d := range t.dims {
				if got.dims[d] != t.dims[d] {
					return fmt.Errorf("分段 %s 张量 %s 维度不一致", part, t.name)
				}
			}
		}
	}
	return nil
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func payloadStatsFromOutput(g *ggufFile, prefix string) (int, uint64, string, error) {
	f, err := os.Open(g.path)
	if err != nil {
		return 0, 0, "", err
	}
	defer f.Close()
	type item struct {
		name string
		t    tensorInfo
	}
	var items []item
	var total uint64
	for _, t := range g.tensors {
		if !strings.HasPrefix(t.name, prefix) {
			continue
		}
		items = append(items, item{name: strings.TrimPrefix(t.name, prefix), t: t})
		total += t.size
	}
	sort.Slice(items, func(a, b int) bool { return items[a].name < items[b].name })
	h := sha256.New()
	for _, it := range items {
		sr := io.NewSectionReader(f, it.t.srcOffset, int64(it.t.size))
		if _, err := io.Copy(h, sr); err != nil {
			return 0, 0, "", err
		}
	}
	return len(items), total, hex.EncodeToString(h.Sum(nil)), nil
}