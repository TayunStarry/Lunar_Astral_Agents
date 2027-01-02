package desktoppet

import (
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
	"testing"

	"LunarSubsystem/AssetsEmbed"
)

// countAnimatedFrames 只扫描 RIFF 块统计 ANMF 帧数与首帧时长，不真正解码像素。
func countAnimatedFrames(data []byte) (frames int, firstDuration int) {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return 0, 0
	}
	pos := 12
	for pos+8 <= len(data) {
		id := string(data[pos : pos+4])
		sz := int(uint32(data[pos+4]) | uint32(data[pos+5])<<8 | uint32(data[pos+6])<<16 | uint32(data[pos+7])<<24)
		if sz < 0 || pos+8+sz > len(data) {
			return 0, 0
		}
		if id == "ANMF" && sz >= 16 {
			frames++
			if frames == 1 {
				p := data[pos+8:]
				firstDuration = int(p[12]) | int(p[13])<<8 | int(p[14])<<16
			}
		}
		pos += 8 + sz + (sz & 1)
	}
	return frames, firstDuration
}

// TestEmbeddedAnimatedManifest 检查内嵌桌宠图集已全部切换为扁平单文件动画 WebP。
// animatedTotalDuration 扫描 RIFF 块累计所有 ANMF 帧时长（毫秒），不解码像素。
func animatedTotalDuration(data []byte) int {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return 0
	}
	pos := 12
	total := 0
	for pos+8 <= len(data) {
		id := string(data[pos : pos+4])
		sz := int(uint32(data[pos+4]) | uint32(data[pos+5])<<8 | uint32(data[pos+6])<<16 | uint32(data[pos+7])<<24)
		if sz < 0 || pos+8+sz > len(data) {
			return 0
		}
		if id == "ANMF" && sz >= 16 {
			p := data[pos+8:]
			total += int(p[12]) | int(p[13])<<8 | int(p[14])<<16
		}
		pos += 8 + sz + (sz & 1)
	}
	return total
}

// oneShotActions 无固定展示时长的状态循环播放；吃东西 / 点击 / 截图等单次动作只播放一轮。
var oneShotActions = map[string]bool{
	"touched.webp":    true,
	"camera.webp":     true,
	"cake.webp":       true,
	"burger.webp":     true,
	"watermelon.webp": true,
	"noodles.webp":    true,
	"drink.webp":      true,
	"fruit_tea.webp":  true,
}

func TestEmbeddedAnimatedManifest(t *testing.T) {
	fsys := assets_embed.DesktoppetFS()
	raw, err := fs.ReadFile(fsys, "manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Idle struct {
			Views []struct {
				Frame string `json:"frame"`
				Blink string `json:"blink"`
			} `json:"views"`
		} `json:"idle"`
		Groups  map[string][]string `json:"groups"`
		Actions map[string]struct {
			Group string `json:"group"`
			Label string `json:"label"`
		} `json:"actions"`
		Animations map[string]atlasClip `json:"animations"`
		Walk       struct {
			Directions []struct {
				ID      string `json:"id"`
				File    string `json:"file"`
				FrameMs int    `json:"frameMs"`
			} `json:"directions"`
		} `json:"walk"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Animations) != 19 {
		t.Fatalf("animations=%d，期望 19（18 个动作 + phone）", len(m.Animations))
	}
	if got := m.Groups["reply"]; len(got) != 1 || got[0] != "message.webp" {
		t.Fatalf("reply 分组应指向 message.webp，实际 %v", got)
	}
	if len(m.Groups) != 12 {
		t.Fatalf("groups=%d，期望 12", len(m.Groups))
	}
	if len(m.Actions) != 15 {
		t.Fatalf("actions=%d，期望 15（含 napping）", len(m.Actions))
	}
	if action, ok := m.Actions["napping"]; !ok || action.Group != "nap" || action.Label == "" {
		t.Fatalf("napping 状态应映射到 dozing 动作: %+v", action)
	}
	if _, ok := m.Animations["dozing.webp"]; !ok {
		t.Fatal("缺少 dozing.webp 动画映射")
	}
	for _, need := range []string{"message.webp", "touched.webp"} {
		if _, ok := m.Animations[need]; !ok {
			t.Fatalf("缺少 %s 动画映射", need)
		}
	}
	if len(m.Idle.Views) != 3 {
		t.Fatalf("idle views=%d，期望 3（正面 / 左前 / 右前）", len(m.Idle.Views))
	}
	for _, view := range m.Idle.Views {
		for _, name := range []string{view.Frame, view.Blink} {
			if strings.Contains(name, "/") || !strings.HasSuffix(name, ".webp") {
				t.Fatalf("待机帧应为扁平 webp 文件名: %q", name)
			}
			if name == "idle_W.webp" || name == "idle_E.webp" || name == "idle_W_blink.webp" || name == "idle_E_blink.webp" {
				t.Fatalf("已弃用的侧向待机帧不应再出现: %q", name)
			}
			if _, err := fs.Stat(fsys, path.Join("atlas", name)); err != nil {
				t.Fatalf("待机帧不可用 %s: %v", name, err)
			}
		}
	}
	for group, frames := range m.Groups {
		if len(frames) != 1 {
			t.Fatalf("状态分组 %s 应只保留一个动作，实际 %d: %v", group, len(frames), frames)
		}
		if strings.Contains(frames[0], "/") {
			t.Fatalf("状态分组 %s 的动作应位于 atlas 扁平目录: %s", group, frames[0])
		}
		clip, ok := m.Animations[frames[0]]
		if !ok {
			t.Fatalf("状态分组 %s 的动作 %s 缺少动画映射", group, frames[0])
		}
		if clip.File != frames[0] {
			t.Fatalf("状态分组 %s 应直接引用动画文件本身: %s != %s", group, clip.File, frames[0])
		}
		if _, err := fs.Stat(fsys, path.Join("atlas", clip.File)); err != nil {
			t.Fatalf("状态分组 %s 的动画文件不可用: %v", group, err)
		}
	}
	for state, action := range m.Actions {
		frames, ok := m.Groups[action.Group]
		if !ok || len(frames) != 1 {
			t.Fatalf("状态 %s 引用的分组 %s 不存在或不是单动作", state, action.Group)
		}
	}
	files := map[string]string{}
	for key, clip := range m.Animations {
		if strings.Contains(key, "/") || strings.Contains(clip.File, "/") {
			t.Fatalf("动画路径应扁平放在 atlas/ 下: key=%q file=%q", key, clip.File)
		}
		if !strings.HasSuffix(clip.File, ".webp") || strings.Contains(clip.File, "_anim.webp") {
			t.Fatalf("%s 的动画不是扁平单文件 .webp: %+v", key, clip)
		}
		if clip.File != key {
			t.Fatalf("动画映射应直接指向自身文件: key=%q file=%q", key, clip.File)
		}
		if clip.FrameMs <= 0 {
			t.Fatalf("%s frameMs 非法: %+v", key, clip)
		}
		if oneShotActions[key] == clip.Loop {
			t.Fatalf("%s loop=%v，单次动作为 false、持续状态动作为 true", key, clip.Loop)
		}
		files[clip.File] = key
	}
	if len(files) != 19 {
		t.Fatalf("唯一动画文件=%d，期望 19", len(files))
	}
	if len(m.Walk.Directions) != 8 {
		t.Fatalf("walk directions=%d，期望 8", len(m.Walk.Directions))
	}
	for _, d := range m.Walk.Directions {
		want := "move-" + strings.ToLower(d.ID) + ".webp"
		if d.File != want {
			t.Fatalf("行走方向 %s 路径异常: got %s want %s", d.ID, d.File, want)
		}
		if d.FrameMs != 42 {
			t.Fatalf("行走方向 %s frameMs=%d，期望 42", d.ID, d.FrameMs)
		}
		files[d.File] = "move-" + d.ID
	}
	if len(files) != 27 {
		t.Fatalf("动画文件总数=%d，期望 27（19 状态/食物 + 8 行走）", len(files))
	}
	for file, owner := range files {
		data, err := fs.ReadFile(fsys, path.Join("atlas", file))
		if err != nil {
			t.Fatalf("%s (%s) 读取失败: %v", file, owner, err)
		}
		if !isAnimatedWebP(data) {
			t.Fatalf("%s (%s) 不是动画 WebP", file, owner)
		}
		n, dur := countAnimatedFrames(data)
		if n < 20 || dur <= 0 {
			t.Fatalf("%s (%s) 动画帧不足: frames=%d dur=%d", file, owner, n, dur)
		}
		wantTotal := actionOneShotMS
		if file == "phone.webp" {
			wantTotal = 2332
		}
		if gotTotal := animatedTotalDuration(data); gotTotal != wantTotal {
			t.Fatalf("%s (%s) 动画总时长=%dms，期望 %dms", file, owner, gotTotal, wantTotal)
		}
	}
	// atlas 必须扁平：不再有任何子目录或散序列帧 / 旧 _anim 命名。
	entries, err := fs.ReadDir(fsys, "atlas")
	if err != nil {
		t.Fatal(err)
	}
	fileCount := 0
	for _, e := range entries {
		if e.IsDir() {
			t.Fatalf("atlas 下不应再有子目录: %s", e.Name())
		}
		if strings.Contains(e.Name(), "_anim") {
			t.Fatalf("atlas 中不应保留旧 _anim 文件: %s", e.Name())
		}
		fileCount++
	}
	if fileCount != 35 {
		t.Fatalf("atlas 文件数=%d，期望 35（27 动画 + 6 待机帧 + 2 键帽静态帧）", fileCount)
	}
}

// TestDecodeAnimatedWebPEmbeddedSamples 真正解码行走 / 进食 / 睡觉 / 音乐四个样本动画，检查透明底与帧数。
func TestDecodeAnimatedWebPEmbeddedSamples(t *testing.T) {
	fsys := assets_embed.DesktoppetFS()
	cases := []struct {
		file  string
		lo    int
		exact int
	}{
		{"atlas/move-s.webp", 124, 124},
		{"atlas/cake.webp", 124, 124},
		{"atlas/dozing.webp", 124, 124},
		{"atlas/music.webp", 124, 124},
	}
	for _, c := range cases {
		data, err := fs.ReadFile(fsys, c.file)
		if err != nil {
			t.Fatalf("%s: %v", c.file, err)
		}
		frames, err := decodeAnimatedWebP(data)
		if err != nil {
			t.Fatalf("%s 解码失败: %v", c.file, err)
		}
		if len(frames) != c.exact {
			t.Fatalf("%s 帧数=%d 期望 %d", c.file, len(frames), c.exact)
		}
		f0 := frames[0].img
		if f0.Bounds().Dx() != 512 || f0.Bounds().Dy() != 512 {
			t.Fatalf("%s 尺寸=%v，期望 512×512", c.file, f0.Bounds())
		}
		if f0.Pix[3] != 0 {
			t.Fatalf("%s 左上角 alpha=%d，期望透明", c.file, f0.Pix[3])
		}
		opaque := 0
		for i := 3; i < len(f0.Pix); i += 4 {
			if f0.Pix[i] > 200 {
				opaque++
			}
		}
		if opaque == 0 {
			t.Fatalf("%s 没有不透明角色像素", c.file)
		}
		t.Logf("%s frames=%d duration0=%d opaque=%d", c.file, len(frames), frames[0].duration, opaque)
	}
}

// TestDecodeAllAnimatedAssets 逐个完整解码全部 27 个动画 WebP（耗时较长，由环境变量开启）。
func TestDecodeAllAnimatedAssets(t *testing.T) {
	if os.Getenv("DESKTOPPET_ANIM_FULL_VERIFY") == "" {
		t.Skip("未设置 DESKTOPPET_ANIM_FULL_VERIFY")
	}
	fsys := assets_embed.DesktoppetFS()
	var files []string
	entries, err := fs.ReadDir(fsys, "atlas")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".webp") {
			continue
		}
		p := "atlas/" + e.Name()
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			t.Fatal(err)
		}
		if isAnimatedWebP(data) {
			files = append(files, p)
		}
	}
	if len(files) != 27 {
		t.Fatalf("动画文件=%d，期望 27（26 个动作 + phone）", len(files))
	}
	for _, file := range files {
		data, err := fs.ReadFile(fsys, file)
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		frames, err := decodeAnimatedWebP(data)
		if err != nil {
			t.Fatalf("%s 解码失败: %v", file, err)
		}
		// WebP 编码器会合并完全相同的相邻帧并累加时长；所有动作资源保持完整长度，不做裁剪。
		minFrames := 120
		if strings.Contains(file, "phone") {
			minFrames = 20
		}
		if len(frames) < minFrames {
			t.Fatalf("%s 帧数不足: %d (期望 >=%d)", file, len(frames), minFrames)
		}
		for _, idx := range []int{0, len(frames) / 2, len(frames) - 1} {
			img := frames[idx].img
			if img.Bounds().Dx() != 512 || img.Bounds().Dy() != 512 || img.Pix[3] != 0 {
				t.Fatalf("%s 第%d帧画布/透明异常: %v alpha=%d", file, idx, img.Bounds(), img.Pix[3])
			}
			transparent, opaque := 0, 0
			for i := 3; i < len(img.Pix); i += 4 {
				a := img.Pix[i]
				if a == 0 {
					transparent++
				} else if a > 200 {
					opaque++
				}
			}
			if transparent == 0 || opaque == 0 {
				t.Fatalf("%s 第%d帧缺少透明背景或不透明主体: transparent=%d opaque=%d", file, idx, transparent, opaque)
			}
		}
	}
	t.Logf("decoded %d animated WebP files, all frames within 512x512 with transparent background and opaque subject", len(files))
}

func TestDecodeAnimatedWebPExternal(t *testing.T) {
	p := os.Getenv("DESKTOPPET_ANIM_TEST_FILE")
	if p == "" {
		t.Skip("未设置 DESKTOPPET_ANIM_TEST_FILE")
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !isAnimatedWebP(data) {
		t.Fatal("未识别为动画 WebP")
	}
	frames, err := decodeAnimatedWebP(data)
	if err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	wantFrames := 56
	if v := os.Getenv("DESKTOPPET_ANIM_TEST_FRAMES"); v != "" {
		n, err := strconv.Atoi(v)
		if err == nil {
			wantFrames = n
		}
	}
	if len(frames) != wantFrames {
		t.Fatalf("帧数=%d，期望 %d", len(frames), wantFrames)
	}
	if outDir := os.Getenv("DESKTOPPET_ANIM_DUMP_PNG"); outDir != "" {
		_ = os.MkdirAll(outDir, 0o755)
		for _, i := range []int{0, len(frames) / 2, len(frames) - 1} {
			f, err := os.Create(fmt.Sprintf("%s/frame_%03d.png", outDir, i+1))
			if err != nil {
				t.Fatal(err)
			}
			// 解码帧 Pix 存的是 straight-alpha 数据，用 NRGBA 视图编码 PNG 才不会按预乘 alpha 解码。
			straight := &image.NRGBA{Pix: frames[i].img.Pix, Stride: frames[i].img.Stride, Rect: frames[i].img.Rect}
			if err := png.Encode(f, straight); err != nil {
				f.Close()
				t.Fatal(err)
			}
			f.Close()
		}
	}
	f0 := frames[0].img
	if f0.Bounds().Dx() != 512 || f0.Bounds().Dy() != 512 {
		t.Fatalf("尺寸=%v", f0.Bounds())
	}
	cornerA := f0.Pix[3]
	transparent, opaque := 0, 0
	for i := 3; i < len(f0.Pix); i += 4 {
		if f0.Pix[i] == 0 {
			transparent++
		} else if f0.Pix[i] > 200 {
			opaque++
		}
	}
	t.Logf("frames=%d duration0=%d cornerA=%d transparent=%d opaque=%d", len(frames), frames[0].duration, cornerA, transparent, opaque)
	if cornerA != 0 {
		t.Fatalf("左上角 alpha=%d，期望 0（透明）", cornerA)
	}
	if opaque == 0 {
		t.Fatal("没有任何不透明像素")
	}
}

// TestClipFrameIndexAtUsesEmbeddedDurations 验证播放帧按资源内嵌帧时长推进，且非循环动作停在末帧。
func TestClipFrameIndexAtUsesEmbeddedDurations(t *testing.T) {
	clipData := &animatedClip{
		frames:  []*image.RGBA{{}, {}, {}},
		starts:  []int64{0, 42, 84},
		totalMS: 126,
	}
	oneShot := atlasClip{File: "x.webp", FrameMs: 42, Loop: false}
	looping := atlasClip{File: "x.webp", FrameMs: 42, Loop: true}
	cases := []struct {
		name    string
		clip    atlasClip
		elapsed int64
		want    int
	}{
		{"首帧", oneShot, 0, 0},
		{"首帧末毫秒", oneShot, 41, 0},
		{"第二帧", oneShot, 42, 1},
		{"末帧", oneShot, 100, 2},
		{"超时停在末帧", oneShot, 9999, 2},
		{"循环回绕", looping, 126, 0},
		{"循环第二帧", looping, 42 + 126, 1},
	}
	for _, c := range cases {
		if got := clipFrameIndexAt(clipData, c.clip, c.elapsed); got != c.want {
			t.Fatalf("%s: elapsed=%d got=%d want=%d", c.name, c.elapsed, got, c.want)
		}
	}
}
