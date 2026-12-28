package main

// performance_build.go：演出视频统一作品文件夹与 HTML 演出视频生成。
//
// 一次演出创作的全部本地产出统一收进：
//   local_data/multimedia/generated/<作品名>/
//     performance.html               可直接运行的 HTML 演出视频（内嵌资源走 HTTP API）
//     cover.png / cover.webp / ...   独立主题封面图（画布合成，缺省时后端按主题资源兜底）
//     performance.webm / .mp4        可选浏览器录制视频文件
//     script.json                    完整演出剧本（剧情推进 / 转场 / 台词 / 人设 / BGM 设定）
//     timeline.json                  逐句语音时间轴与转场时间点
//     show.json                      播放器与后续复用的完整演出数据
//     assets/backgrounds/bg-XX.*     仅显式提供的自定义场景背景（内嵌背景不复制）
//     assets/visuals/visual-XX-YY.*  对话讲解配图 / 指定补充图片
//     assets/transitions/cg-XX.*     转场 CG 素材
//     audio/lines/line-XX-<角色>.wav  每句台词的专属音色 TTS 音频
//     audio/bgm.*                    仅资源库 / 动态合成的 BGM（内嵌曲库不复制）
//
// 内嵌主持动作帧、16:9 舞台背景与预生成 BGM 一律通过 /api/performance/... HTTP API 引用，不落本地副本。

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	assets "LunarSubsystem/AssetsEmbed"
)

//go:embed web/performance_player.html
var performancePlayerHTML string

type perfMediaInput struct {
	DataURL  string  `json:"dataUrl"`
	Path     string  `json:"path"`
	URL      string  `json:"url"`
	Name     string  `json:"name"`
	Duration float64 `json:"duration"`
}

type performanceScriptDoc struct {
	Title       string                     `json:"title"`
	Subtitle    string                     `json:"subtitle"`
	Logline     string                     `json:"logline"`
	Tone        string                     `json:"tone"`
	Duration    float64                    `json:"duration"`
	Cast        []string                   `json:"cast"`
	Scenes      []performanceScene         `json:"scenes"`
	Transitions []performanceTransition    `json:"transitions"`
	Lines       []performanceScriptLineDoc `json:"lines"`
	Outro       performanceOutro           `json:"outro"`
	BGM         performanceScriptBGM       `json:"bgm"`
}

// performanceOutro 是剧本中的片尾谢幕卡文案。
type performanceOutro struct {
	Message string `json:"message"`
	Signoff string `json:"signoff"`
	Teaser  string `json:"teaser,omitempty"`
}

// performanceScriptLineDoc 是 script.json 中归一化后的台词条目（含最终场景归属与停顿时长）。
type performanceScriptLineDoc struct {
	Index        int     `json:"index"`
	Speaker      string  `json:"speaker"`
	SpeakerName  string  `json:"speakerName"`
	Text         string  `json:"text"`
	Mood         string  `json:"mood"`
	Action       string  `json:"action"`
	SceneID      string  `json:"sceneId"`
	VisualPrompt string  `json:"visualPrompt"`
	PauseAfter   float64 `json:"pauseAfter"`
}

type performanceScene struct {
	ID               string `json:"id"`
	Title            string `json:"title"`
	Purpose          string `json:"purpose"`
	BackgroundPrompt string `json:"backgroundPrompt"`
	BGMMood          string `json:"bgmMood"`
	SceneType        string `json:"sceneType,omitempty"`
	Style            string `json:"style,omitempty"`
}

type performanceTransition struct {
	Index     int    `json:"index"`
	ID        string `json:"id,omitempty"`
	AfterLine int    `json:"afterLine"`
	Title     string `json:"title"`
	Caption   string `json:"caption"`
	CGPrompt  string `json:"cgPrompt"`
}

type performanceScriptBGM struct {
	Title  string  `json:"title"`
	Style  string  `json:"style"`
	Lyrics string  `json:"lyrics"`
	Volume float64 `json:"volume"`
}

type performanceVoiceLine struct {
	Speaker      string         `json:"speaker"`
	SpeakerName  string         `json:"speakerName"`
	Text         string         `json:"text"`
	Mood         string         `json:"mood"`
	Action       string         `json:"action"`
	SceneID      string         `json:"sceneId"`
	VisualPrompt string         `json:"visualPrompt"`
	PauseAfter   float64        `json:"pauseAfter"`
	Audio        perfMediaInput `json:"audio"`
}

type performanceVoiceInput struct {
	ModelID string                 `json:"modelId"`
	Lines   []performanceVoiceLine `json:"lines"`
}

type performanceBackgroundInput struct {
	SceneID string         `json:"sceneId"`
	Image   perfMediaInput `json:"image"`
}

type performanceVisualInput struct {
	LineIndex int            `json:"lineIndex"`
	Image     perfMediaInput `json:"image"`
}

type performanceTransitionVisualInput struct {
	Index     int            `json:"index"`
	AfterLine int            `json:"afterLine"`
	Image     perfMediaInput `json:"image"`
}

type performanceVisualsInput struct {
	Backgrounds []performanceBackgroundInput       `json:"backgrounds"`
	Visuals     []performanceVisualInput           `json:"visuals"`
	Transitions []performanceTransitionVisualInput `json:"transitions"`
}

type performanceBGMInput struct {
	Source   string         `json:"source"`
	PresetID string         `json:"presetId"`
	Title    string         `json:"title"`
	Audio    perfMediaInput `json:"audio"`
	Volume   float64        `json:"volume"`
	Loop     bool           `json:"loop"`
	Lyrics   string         `json:"lyrics"`
	Style    string         `json:"style"`
}

type performanceBuildRequest struct {
	Title        string                  `json:"title"`
	Presentation string                  `json:"presentation"`
	Script       performanceScriptDoc    `json:"script"`
	Voice        performanceVoiceInput   `json:"voice"`
	Visuals      performanceVisualsInput `json:"visuals"`
	BGM          performanceBGMInput     `json:"bgm"`
	VideoDataURL string                  `json:"videoDataUrl"`
	CoverDataURL string                  `json:"coverDataUrl"`
	APIBase      string                  `json:"apiBase"`
}

type performanceAssetRef struct {
	Name string `json:"name"`
	Path string `json:"path"`
	URL  string `json:"url"`
}

type performanceBuildResult struct {
	Title           string                `json:"title"`
	Folder          string                `json:"folder"`
	Dir             string                `json:"dir"`
	Kind            string                `json:"kind"`
	Duration        float64               `json:"duration"`
	LineCount       int                   `json:"lineCount"`
	SceneCount      int                   `json:"sceneCount"`
	TransitionCount int                   `json:"transitionCount"`
	Cast            []string              `json:"cast"`
	CastNames       []string              `json:"castNames"`
	HTML            performanceAssetRef   `json:"html"`
	Cover           performanceAssetRef   `json:"cover"`
	Video           *performanceAssetRef  `json:"video"`
	Script          performanceAssetRef   `json:"script"`
	Timeline        performanceAssetRef   `json:"timeline"`
	Show            performanceAssetRef   `json:"show"`
	AudioLines      []performanceAssetRef `json:"audioLines"`
	BGM             *performanceAssetRef  `json:"bgm"`
	Poster          string                `json:"poster"`
}

// ---------- 播放器数据（写入 show.json 并注入 performance.html） ----------

type performanceShow struct {
	Title        string                      `json:"title"`
	Subtitle     string                      `json:"subtitle"`
	Logline      string                      `json:"logline"`
	Presentation string                      `json:"presentation"`
	APIBase      string                      `json:"apiBase,omitempty"`
	Duration     float64                     `json:"duration"`
	Cast         []performanceShowHost       `json:"cast"`
	Scenes       []performanceShowScene      `json:"scenes"`
	Transitions  []performanceShowTransition `json:"transitions"`
	Lines        []performanceShowLine       `json:"lines"`
	Outro        *performanceShowOutro       `json:"outro,omitempty"`
	BGM          *performanceShowBGM         `json:"bgm"`
}

// performanceShowOutro 是播放器/视频渲染器共用的片尾谢幕卡时间与文案。
type performanceShowOutro struct {
	Start   float64 `json:"start"`
	End     float64 `json:"end"`
	Message string  `json:"message"`
	Signoff string  `json:"signoff"`
	Teaser  string  `json:"teaser,omitempty"`
}

type performanceShowHost struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Role    string            `json:"role"`
	Accent  string            `json:"accent"`
	Accent2 string            `json:"accent2"`
	Dark    string            `json:"dark"`
	Soft    string            `json:"soft"`
	Frames  map[string]string `json:"frames"`
	Default string            `json:"defaultAction"`
}

type performanceShowScene struct {
	ID               string                `json:"id"`
	Title            string                `json:"title"`
	Background       string                `json:"background"`
	BackgroundSource string                `json:"backgroundSource,omitempty"`
	SceneType        string                `json:"sceneType,omitempty"`
	Style            string                `json:"style,omitempty"`
	Layout           *perfBackgroundLayout `json:"layout,omitempty"`
}

type performanceShowTransition struct {
	Index     int     `json:"index"`
	AfterLine int     `json:"afterLine"`
	Title     string  `json:"title"`
	Caption   string  `json:"caption"`
	Image     string  `json:"image"`
	Start     float64 `json:"start"`
	End       float64 `json:"end"`
}

type performanceShowLine struct {
	Index       int      `json:"index"`
	Speaker     string   `json:"speaker"`
	SpeakerName string   `json:"speakerName"`
	Text        string   `json:"text"`
	Mood        string   `json:"mood"`
	Action      string   `json:"action"`
	SceneID     string   `json:"sceneId"`
	Start       float64  `json:"start"`
	End         float64  `json:"end"`
	Duration    float64  `json:"duration"`
	Audio       string   `json:"audio"`
	Visuals     []string `json:"visuals"`
}

type performanceShowBGM struct {
	Source string  `json:"source"`
	Title  string  `json:"title"`
	Audio  string  `json:"audio"`
	Volume float64 `json:"volume"`
	Loop   bool    `json:"loop"`
	Lyrics string  `json:"lyrics"`
	Style  string  `json:"style"`
}

type performanceTimelineDoc struct {
	Version      int                         `json:"version"`
	Title        string                      `json:"title"`
	Duration     float64                     `json:"duration"`
	Presentation string                      `json:"presentation"`
	Lines        []performanceShowLine       `json:"lines"`
	Transitions  []performanceShowTransition `json:"transitions"`
	Outro        *performanceShowOutro       `json:"outro,omitempty"`
	BGM          *performanceShowBGM         `json:"bgm"`
}

// handlePerformanceBuild 生成演出视频统一作品文件夹。
// POST /api/performance/build
func (a *App) handlePerformanceBuild(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	var req performanceBuildRequest
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.APIBase) == "" && r.Host != "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		req.APIBase = scheme + "://" + r.Host
	}
	result, err := a.buildPerformanceWorkspace(req)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "performance": result})
}

func (a *App) buildPerformanceWorkspace(req performanceBuildRequest) (performanceBuildResult, error) {
	m, hosts, err := a.perfHostCatalog()
	if err != nil {
		return performanceBuildResult{}, err
	}
	bgDoc, err := loadPerfBackgroundDoc()
	if err != nil {
		return performanceBuildResult{}, err
	}
	hostByID := make(map[string]perfHostCatalog, len(hosts))
	aliasToID := map[string]string{}
	for _, h := range hosts {
		hostByID[h.ID] = h
		for _, al := range h.Aliases {
			key := strings.ToLower(strings.TrimSpace(al))
			if key != "" {
				if _, exists := aliasToID[key]; !exists {
					aliasToID[key] = h.ID
				}
			}
		}
	}
	validActions := map[string]perfManifestAction{}
	for _, act := range m.Actions {
		validActions[act.ID] = act
	}

	if len(req.Voice.Lines) == 0 {
		return performanceBuildResult{}, fmt.Errorf("没有可用的演出配音台词：请先运行「演出配音」节点")
	}

	// 1) 出场阵容：默认全员；过滤无效 ID，保留目录顺序。
	castIDs := make([]string, 0, len(hosts))
	seenCast := map[string]bool{}
	for _, raw := range req.Script.Cast {
		id := resolvePerfHostID(raw, hostByID, aliasToID)
		if id == "" || seenCast[id] {
			continue
		}
		seenCast[id] = true
		castIDs = append(castIDs, id)
	}
	if len(castIDs) == 0 {
		for _, h := range hosts {
			castIDs = append(castIDs, h.ID)
		}
	}
	// 若台词里出现未列入 cast 的合法角色，补进阵容，避免台词被错误改派。
	for _, line := range req.Voice.Lines {
		id := resolvePerfHostID(line.Speaker, hostByID, aliasToID)
		if id != "" && !seenCast[id] {
			seenCast[id] = true
			castIDs = append(castIDs, id)
		}
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = strings.TrimSpace(req.Script.Title)
	}
	if title == "" {
		title = "演出视频-" + time.Now().Format("20060102-150405")
	}
	title = safeBaseName(title, "未命名演出")

	root := filepath.Join(a.DataRoot, filepath.FromSlash(perfGeneratedDir))
	if err := os.MkdirAll(root, 0o755); err != nil {
		return performanceBuildResult{}, fmt.Errorf("创建演出作品目录失败：%w", err)
	}
	folder := uniqueFolderName(root, title)
	workDir := filepath.Join(root, folder)
	dirRel := path.Join(perfGeneratedDir, folder)
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return performanceBuildResult{}, fmt.Errorf("创建演出作品目录失败：%w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(workDir)
		}
	}()

	// 2) 逐句语音：落到 audio/lines/line-XX-<角色>.wav，并按真实 WAV 时长计算时间轴。
	type preparedLine struct {
		show     performanceShowLine
		wavBytes []byte
		audioRel string
		actionID string
	}
	type preparedTransition struct {
		Index     int
		AfterLine int
		Title     string
		Caption   string
		CGPrompt  string
		Start     float64
		End       float64
		Image     string
	}
	lines := make([]preparedLine, 0, len(req.Voice.Lines))
	for i, raw := range req.Voice.Lines {
		text := strings.TrimSpace(raw.Text)
		if text == "" {
			return performanceBuildResult{}, fmt.Errorf("第 %d 句台词文本为空", i+1)
		}
		speakerID := resolvePerfHostID(raw.Speaker, hostByID, aliasToID)
		if speakerID == "" {
			speakerID = castIDs[i%len(castIDs)]
		}
		host := hostByID[speakerID]
		actionID := strings.TrimSpace(raw.Action)
		if _, ok := validActions[actionID]; !ok {
			actionID = host.DefaultAction
			if _, ok := validActions[actionID]; !ok {
				actionID = "c01_speak_open"
			}
		}
		wavBytes, ext, rerr := a.readPerfMediaBytes(raw.Audio, audioExts, ".wav")
		if rerr != nil {
			return performanceBuildResult{}, fmt.Errorf("读取第 %d 句语音失败：%w", i+1, rerr)
		}
		if ext != ".wav" {
			return performanceBuildResult{}, fmt.Errorf("第 %d 句语音不是 WAV 格式：%s", i+1, ext)
		}
		audioName := fmt.Sprintf("line-%02d-%s.wav", i+1, speakerID)
		audioInside := path.Join("audio", "lines", audioName)
		audioAbs := filepath.Join(workDir, filepath.FromSlash(audioInside))
		if err := os.MkdirAll(filepath.Dir(audioAbs), 0o755); err != nil {
			return performanceBuildResult{}, fmt.Errorf("创建语音目录失败：%w", err)
		}
		if err := os.WriteFile(audioAbs, wavBytes, 0o644); err != nil {
			return performanceBuildResult{}, fmt.Errorf("写入第 %d 句语音失败：%w", i+1, err)
		}
		dur, _, _ := wavInfo(wavBytes)
		if dur <= 0 {
			dur = raw.Audio.Duration
		}
		if dur <= 0 {
			dur = raw.PauseAfter
		}
		if dur <= 0 {
			return performanceBuildResult{}, fmt.Errorf("第 %d 句语音时长无效", i+1)
		}
		name := strings.TrimSpace(raw.SpeakerName)
		if name == "" {
			name = host.Name
		}
		lines = append(lines, preparedLine{
			show: performanceShowLine{
				Index:       i,
				Speaker:     speakerID,
				SpeakerName: name,
				Text:        text,
				Mood:        strings.TrimSpace(raw.Mood),
				Action:      actionID,
				SceneID:     strings.TrimSpace(raw.SceneID),
				Duration:    roundSecond(dur),
				Audio:       "./" + audioInside,
				Visuals:     []string{},
			},
			wavBytes: wavBytes,
			audioRel: audioInside,
			actionID: actionID,
		})
	}

	// 3) 场景归一化。
	scenes := make([]performanceShowScene, 0, len(req.Script.Scenes)+1)
	sceneByID := map[string]int{}
	for i, sc := range req.Script.Scenes {
		id := strings.TrimSpace(sc.ID)
		if id == "" {
			id = fmt.Sprintf("s%d", i+1)
		}
		if _, dup := sceneByID[id]; dup {
			id = fmt.Sprintf("s%d", i+1)
		}
		titleText := strings.TrimSpace(sc.Title)
		if titleText == "" {
			titleText = fmt.Sprintf("第 %d 幕", i+1)
		}
		sceneType, styleID := choosePerfSceneVisual(titleText, sc.Purpose, sc.BackgroundPrompt, sc.BGMMood, sc.SceneType, sc.Style, bgDoc, i)
		sceneByID[id] = len(scenes)
		scenes = append(scenes, performanceShowScene{
			ID:        id,
			Title:     titleText,
			SceneType: sceneType,
			Style:     styleID,
			Layout:    perfSceneLayoutFor(bgDoc, sceneType),
		})
	}
	if len(scenes) == 0 {
		sceneType, styleID := choosePerfSceneVisual("正片", "", "", "", "", "", bgDoc, 0)
		scenes = append(scenes, performanceShowScene{
			ID: "s1", Title: "正片", SceneType: sceneType, Style: styleID,
			Layout: perfSceneLayoutFor(bgDoc, sceneType),
		})
		sceneByID["s1"] = 0
	}
	if len(lines) > 0 && strings.TrimSpace(lines[0].show.SceneID) == "" {
		// 按顺序把未指定场景的台词铺到各场景。
		for i := range lines {
			idx := 0
			if len(scenes) > 0 {
				idx = (i * len(scenes)) / len(lines)
				if idx >= len(scenes) {
					idx = len(scenes) - 1
				}
			}
			lines[i].show.SceneID = scenes[idx].ID
		}
	}
	for i := range lines {
		sid := strings.TrimSpace(lines[i].show.SceneID)
		if _, ok := sceneByID[sid]; !ok {
			sid = scenes[0].ID
		}
		lines[i].show.SceneID = sid
	}

	// 4) 转场归一化：数量与位置以剧本为准，剔除越界/重复，按 afterLine 严格递增。
	preparedTransitions := make([]preparedTransition, 0, len(req.Script.Transitions))
	if len(lines) >= 2 {
		usedAfter := map[int]bool{}
		for _, tr := range req.Script.Transitions {
			after := tr.AfterLine
			if after < 1 {
				after = 1
			}
			if after > len(lines)-1 {
				after = len(lines) - 1
			}
			for usedAfter[after] && after < len(lines)-1 {
				after++
			}
			if usedAfter[after] {
				continue
			}
			usedAfter[after] = true
			idx := len(preparedTransitions) + 1
			t := strings.TrimSpace(tr.Title)
			if t == "" {
				// 画面不出现「转场」字样：缺省标题取转场后第一句所在幕的标题，仍为空则用「幕间」。
				t = "幕间"
				if after < len(lines) {
					if scIdx, ok := sceneByID[strings.TrimSpace(lines[after].show.SceneID)]; ok {
						if st := strings.TrimSpace(scenes[scIdx].Title); st != "" {
							t = st
						}
					}
				}
			}
			preparedTransitions = append(preparedTransitions, preparedTransition{
				Index:     idx,
				AfterLine: after,
				Title:     t,
				Caption:   strings.TrimSpace(tr.Caption),
				CGPrompt:  strings.TrimSpace(tr.CGPrompt),
			})
		}
		sort.Slice(preparedTransitions, func(i, j int) bool {
			return preparedTransitions[i].AfterLine < preparedTransitions[j].AfterLine
		})
		for i := range preparedTransitions {
			preparedTransitions[i].Index = i + 1
		}
	}
	afterToTransition := map[int]int{}
	for i, tr := range preparedTransitions {
		afterToTransition[tr.AfterLine] = i
	}

	// 5) 时间轴：按逐句真实时长 + 停顿 + 转场停留顺序排布，保证音画严格同步。
	const (
		perfLeadIn        = 0.65
		perfDefaultGap    = 0.32
		perfTransitionGap = 1.78
		perfOutroDelay    = 0.25
		perfOutroDuration = 3.6
	)
	cursor := perfLeadIn
	for i := range lines {
		line := &lines[i].show
		dur := line.Duration
		line.Start = roundSecond(cursor)
		line.End = roundSecond(cursor + dur)
		cursor = line.End
		gap := req.Voice.Lines[i].PauseAfter
		if gap <= 0 {
			gap = perfDefaultGap
		}
		if gap < 0.18 {
			gap = 0.18
		}
		if gap > 1.15 {
			gap = 1.15
		}
		cursor += gap
		if ti, ok := afterToTransition[i+1]; ok {
			tr := &preparedTransitions[ti]
			tr.Start = roundSecond(line.End + 0.08)
			tr.End = roundSecond(tr.Start + 1.58)
			if cursor < line.End+perfTransitionGap {
				cursor = line.End + perfTransitionGap
			}
		}
	}
	outroStart := roundSecond(cursor + perfOutroDelay)
	outroEnd := roundSecond(outroStart + perfOutroDuration)
	duration := outroEnd
	if duration <= 0 {
		return performanceBuildResult{}, fmt.Errorf("无法确定演出视频时长")
	}
	outroMessage := strings.TrimSpace(req.Script.Outro.Message)
	if outroMessage == "" {
		outroMessage = strings.TrimSpace(req.Script.Logline)
	}
	if outroMessage == "" {
		outroMessage = "本期就聊到这里，感谢你的陪伴。"
	}
	outroSignoff := strings.TrimSpace(req.Script.Outro.Signoff)
	if outroSignoff == "" {
		outroSignoff = "感谢观看 · 记得点赞关注，我们下期见！"
	}
	showOutro := performanceShowOutro{
		Start:   outroStart,
		End:     outroEnd,
		Message: outroMessage,
		Signoff: outroSignoff,
		Teaser:  cleanPerformanceTeaser(req.Script.Outro.Teaser),
	}

	// 6) 背景画面：显式提供的自定义背景写入作品夹；未提供的场景使用内嵌背景包，
	// 仅写入 /api/performance/background/{scene}/{style} 地址，不复制内嵌 WebP 到作品夹。
	customBackgrounds := map[string]perfMediaInput{}
	for idx, bg := range req.Visuals.Backgrounds {
		sceneID := strings.TrimSpace(bg.SceneID)
		if sceneID == "" && idx < len(scenes) {
			sceneID = scenes[idx].ID
		}
		if _, ok := sceneByID[sceneID]; !ok {
			continue
		}
		if _, exists := customBackgrounds[sceneID]; exists {
			continue
		}
		customBackgrounds[sceneID] = bg.Image
	}
	for i := range scenes {
		scene := &scenes[i]
		if img, ok := customBackgrounds[scene.ID]; ok {
			raw, ext, rerr := a.readPerfMediaBytes(img, imageExts, ".png")
			if rerr != nil {
				return performanceBuildResult{}, fmt.Errorf("读取第 %d 幕场景背景失败：%w", i+1, rerr)
			}
			if !imageExts[ext] {
				return performanceBuildResult{}, fmt.Errorf("场景背景不是支持的图像格式：%s", ext)
			}
			inside := path.Join("assets", "backgrounds", fmt.Sprintf("bg-%02d%s", i+1, ext))
			abs := filepath.Join(workDir, filepath.FromSlash(inside))
			if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
				return performanceBuildResult{}, fmt.Errorf("创建背景目录失败：%w", err)
			}
			if err := os.WriteFile(abs, raw, 0o644); err != nil {
				return performanceBuildResult{}, fmt.Errorf("写入场景背景失败：%w", err)
			}
			scene.BackgroundSource = "custom"
			scene.Background = "./" + inside
			continue
		}
		if _, rerr := assets.ReadArtStudioBackground(scene.SceneType, scene.Style); rerr != nil {
			return performanceBuildResult{}, fmt.Errorf("读取第 %d 幕内嵌场景背景失败：%w", i+1, rerr)
		}
		scene.BackgroundSource = "embedded"
		scene.Background = perfBackgroundURL(scene.SceneType, scene.Style)
	}

	// 7) 对话讲解配图 / 指定补充图片：assets/visuals/visual-<line>-<seq>.*
	visualSeqByLine := map[int]int{}
	for i, v := range req.Visuals.Visuals {
		if v.LineIndex < 0 || v.LineIndex >= len(lines) {
			continue
		}
		raw, ext, rerr := a.readPerfMediaBytes(v.Image, imageExts, ".png")
		if rerr != nil {
			return performanceBuildResult{}, fmt.Errorf("读取第 %d 张演出配图失败：%w", i+1, rerr)
		}
		if !imageExts[ext] {
			return performanceBuildResult{}, fmt.Errorf("演出配图不是支持的图像格式：%s", ext)
		}
		visualSeqByLine[v.LineIndex]++
		inside := path.Join("assets", "visuals", fmt.Sprintf("visual-%02d-%02d%s", v.LineIndex+1, visualSeqByLine[v.LineIndex], ext))
		abs := filepath.Join(workDir, filepath.FromSlash(inside))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return performanceBuildResult{}, fmt.Errorf("创建配图目录失败：%w", err)
		}
		if err := os.WriteFile(abs, raw, 0o644); err != nil {
			return performanceBuildResult{}, fmt.Errorf("写入演出配图失败：%w", err)
		}
		lines[v.LineIndex].show.Visuals = append(lines[v.LineIndex].show.Visuals, "./"+inside)
	}

	// 8) 转场 CG：assets/transitions/cg-XX.*
	for i, tv := range req.Visuals.Transitions {
		if len(preparedTransitions) == 0 {
			break
		}
		idx := -1
		if tv.Index > 0 && tv.Index <= len(preparedTransitions) {
			idx = tv.Index - 1
		} else if tv.AfterLine > 0 {
			for j := range preparedTransitions {
				if preparedTransitions[j].AfterLine == tv.AfterLine {
					idx = j
					break
				}
			}
		}
		if idx < 0 || idx >= len(preparedTransitions) {
			idx = i % len(preparedTransitions)
		}
		if preparedTransitions[idx].Image != "" {
			continue
		}
		raw, ext, rerr := a.readPerfMediaBytes(tv.Image, imageExts, ".png")
		if rerr != nil {
			return performanceBuildResult{}, fmt.Errorf("读取第 %d 张转场 CG 失败：%w", i+1, rerr)
		}
		if !imageExts[ext] {
			return performanceBuildResult{}, fmt.Errorf("转场 CG 不是支持的图像格式：%s", ext)
		}
		inside := path.Join("assets", "transitions", fmt.Sprintf("cg-%02d%s", idx+1, ext))
		abs := filepath.Join(workDir, filepath.FromSlash(inside))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return performanceBuildResult{}, fmt.Errorf("创建转场 CG 目录失败：%w", err)
		}
		if err := os.WriteFile(abs, raw, 0o644); err != nil {
			return performanceBuildResult{}, fmt.Errorf("写入转场 CG 失败：%w", err)
		}
		preparedTransitions[idx].Image = "./" + inside
	}

	// 9) 主持团动作帧：仅登记本次用到的动作 + c01/c02 说话口型 + c13_heart 片尾谢幕动作，
	// 全部指向 /api/performance/asset/{host}/{action}.webp，不向作品夹复制内嵌 WebP。
	castHosts := make([]performanceShowHost, 0, len(castIDs))
	for _, id := range castIDs {
		h := hostByID[id]
		needed := map[string]bool{
			"c01_speak_open":   true,
			"c02_speak_closed": true,
			"c13_heart":        true,
		}
		defAction := h.DefaultAction
		if _, ok := validActions[defAction]; !ok {
			defAction = "c01_speak_open"
		}
		needed[defAction] = true
		for _, ln := range lines {
			if ln.show.Speaker == id && ln.actionID != "" {
				needed[ln.actionID] = true
			}
		}
		actions := make([]string, 0, len(needed))
		for a := range needed {
			actions = append(actions, a)
		}
		sort.Strings(actions)
		frames := map[string]string{}
		for _, actionID := range actions {
			if _, rerr := assets.ReadArtStudioHostFrame(id, actionID); rerr != nil {
				continue
			}
			frames[actionID] = perfHostFrameURL(id, actionID)
		}
		castHosts = append(castHosts, performanceShowHost{
			ID:      h.ID,
			Name:    h.Name,
			Role:    h.Role,
			Accent:  h.Accent,
			Accent2: h.Accent2,
			Dark:    h.Dark,
			Soft:    h.Soft,
			Frames:  frames,
			Default: defAction,
		})
	}

	// 10) 背景音乐：预生成内嵌曲库只登记 /api/performance/bgm/{file} 地址，不复制到作品夹；
	// 仅动态合成或资源库现成音频落到本地 audio/bgm.*。
	var showBGM *performanceShowBGM
	var bgmRef *performanceAssetRef
	bgmSource := strings.ToLower(strings.TrimSpace(req.BGM.Source))
	if bgmSource == "" {
		bgmSource = "none"
	}
	if bgmSource != "none" {
		vol := req.BGM.Volume
		if vol <= 0 {
			vol = 0.28
		}
		if vol > 1 {
			vol = 1
		}
		bgmTitle := strings.TrimSpace(req.BGM.Title)
		presetFile := ""
		if bgmSource == "preset" {
			presetFile = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(req.BGM.PresetID), "res:"))
			if presetFile == "" {
				presetFile = perfEmbeddedBGMNameFromRef(req.BGM.Audio)
			}
			if presetFile == "" || filepath.Base(presetFile) != presetFile || !audioExts[strings.ToLower(filepath.Ext(presetFile))] {
				return performanceBuildResult{}, fmt.Errorf("非法的预生成 BGM 标识：请刷新曲库后重新选择")
			}
		} else {
			presetFile = perfEmbeddedBGMNameFromRef(req.BGM.Audio)
		}
		if presetFile != "" {
			if _, rerr := assets.ReadArtStudioMusic(presetFile); rerr != nil {
				return performanceBuildResult{}, fmt.Errorf("预生成 BGM 不存在：%s", presetFile)
			}
			if bgmTitle == "" {
				bgmTitle = perfBGMManifestTitle(presetFile)
			}
			if bgmTitle == "" {
				bgmTitle = strings.TrimSuffix(presetFile, filepath.Ext(presetFile))
			}
			showBGM = &performanceShowBGM{
				Source: bgmSource,
				Title:  bgmTitle,
				Audio:  perfBGMURL(presetFile),
				Volume: vol,
				Loop:   req.BGM.Loop,
				Lyrics: strings.TrimSpace(req.BGM.Lyrics),
				Style:  strings.TrimSpace(req.BGM.Style),
			}
			bgmRef = &performanceAssetRef{
				Name: presetFile,
				Path: path.Join(perfEmbedPrefix, "music", presetFile),
				URL:  perfBGMURL(presetFile),
			}
		} else if bgmSource == "preset" {
			return performanceBuildResult{}, fmt.Errorf("未找到可用的预生成背景音乐：请检查 BGM 曲库选择")
		} else {
			bgmBytes, bgmExt, bgmErr := a.readPerfMediaBytes(req.BGM.Audio, audioExts, ".mp3")
			if bgmErr != nil {
				return performanceBuildResult{}, fmt.Errorf("读取背景音乐失败：%w", bgmErr)
			}
			if !audioExts[bgmExt] {
				return performanceBuildResult{}, fmt.Errorf("背景音乐不是支持的音频格式：%s", bgmExt)
			}
			inside := path.Join("audio", "bgm"+bgmExt)
			abs := filepath.Join(workDir, filepath.FromSlash(inside))
			if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
				return performanceBuildResult{}, fmt.Errorf("创建背景音乐目录失败：%w", err)
			}
			if err := os.WriteFile(abs, bgmBytes, 0o644); err != nil {
				return performanceBuildResult{}, fmt.Errorf("写入背景音乐失败：%w", err)
			}
			if bgmTitle == "" {
				bgmTitle = strings.TrimSuffix(strings.TrimSpace(req.BGM.Audio.Name), filepath.Ext(strings.TrimSpace(req.BGM.Audio.Name)))
			}
			if bgmTitle == "" {
				bgmTitle = "演出背景音乐"
			}
			showBGM = &performanceShowBGM{
				Source: bgmSource,
				Title:  bgmTitle,
				Audio:  "./" + inside,
				Volume: vol,
				Loop:   req.BGM.Loop,
				Lyrics: strings.TrimSpace(req.BGM.Lyrics),
				Style:  strings.TrimSpace(req.BGM.Style),
			}
			refRel := path.Join(dirRel, inside)
			bgmRef = &performanceAssetRef{Name: filepath.Base(inside), Path: refRel, URL: fileURLFor(refRel)}
		}
	}

	// 11) 组装播放器数据并写入作品目录。
	showLines := make([]performanceShowLine, 0, len(lines))
	audioLineRefs := make([]performanceAssetRef, 0, len(lines))
	for i := range lines {
		showLines = append(showLines, lines[i].show)
		refRel := path.Join(dirRel, lines[i].audioRel)
		audioLineRefs = append(audioLineRefs, performanceAssetRef{
			Name: filepath.Base(lines[i].audioRel), Path: refRel, URL: fileURLFor(refRel),
		})
	}
	showTransitions := make([]performanceShowTransition, 0, len(preparedTransitions))
	for _, tr := range preparedTransitions {
		showTransitions = append(showTransitions, performanceShowTransition{
			Index: tr.Index, AfterLine: tr.AfterLine, Title: tr.Title, Caption: tr.Caption,
			Image: tr.Image, Start: tr.Start, End: tr.End,
		})
	}
	presentation := normalizePerfPresentation(req.Presentation)
	castNames := make([]string, 0, len(castHosts))
	for _, h := range castHosts {
		castNames = append(castNames, h.Name)
	}
	show := performanceShow{
		Title:        title,
		Subtitle:     strings.TrimSpace(req.Script.Subtitle),
		Logline:      strings.TrimSpace(req.Script.Logline),
		Presentation: presentation,
		APIBase:      strings.TrimRight(strings.TrimSpace(req.APIBase), "/"),
		Duration:     duration,
		Cast:         castHosts,
		Scenes:       scenes,
		Transitions:  showTransitions,
		Lines:        showLines,
		Outro:        &showOutro,
		BGM:          showBGM,
	}

	showRaw, err := json.Marshal(show)
	if err != nil {
		return performanceBuildResult{}, fmt.Errorf("序列化演出数据失败：%w", err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "show.json"), append(showRaw, '\n'), 0o644); err != nil {
		return performanceBuildResult{}, fmt.Errorf("写入 show.json 失败：%w", err)
	}

	// 剧本文件（保留原始设定与归一化时间轴）。
	scriptDoc := req.Script
	scriptDoc.Title = title
	scriptDoc.Cast = castIDs
	scriptDoc.Transitions = req.Script.Transitions
	scriptDoc.Duration = duration
	scriptDoc.Outro = performanceOutro{Message: outroMessage, Signoff: outroSignoff, Teaser: showOutro.Teaser}
	scriptDoc.Lines = make([]performanceScriptLineDoc, 0, len(lines))
	for i := range lines {
		ln := lines[i].show
		vl := req.Voice.Lines[i]
		scriptDoc.Lines = append(scriptDoc.Lines, performanceScriptLineDoc{
			Index:        i + 1,
			Speaker:      ln.Speaker,
			SpeakerName:  ln.SpeakerName,
			Text:         ln.Text,
			Mood:         ln.Mood,
			Action:       ln.Action,
			SceneID:      ln.SceneID,
			VisualPrompt: strings.TrimSpace(vl.VisualPrompt),
			PauseAfter:   vl.PauseAfter,
		})
	}
	scriptDocRaw, err := json.MarshalIndent(scriptDoc, "", "  ")
	if err != nil {
		return performanceBuildResult{}, fmt.Errorf("序列化演出剧本失败：%w", err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "script.json"), append(scriptDocRaw, '\n'), 0o644); err != nil {
		return performanceBuildResult{}, fmt.Errorf("写入 script.json 失败：%w", err)
	}

	tlDoc := performanceTimelineDoc{
		Version: 1, Title: title, Duration: duration, Presentation: presentation,
		Lines: showLines, Transitions: showTransitions, Outro: &showOutro, BGM: showBGM,
	}
	tlRaw, err := json.MarshalIndent(tlDoc, "", "  ")
	if err != nil {
		return performanceBuildResult{}, fmt.Errorf("序列化演出时间轴失败：%w", err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "timeline.json"), append(tlRaw, '\n'), 0o644); err != nil {
		return performanceBuildResult{}, fmt.Errorf("写入 timeline.json 失败：%w", err)
	}

	// HTML 演出视频：注入 show 数据；内嵌主持动作帧 / 舞台背景 / 预生成 BGM 走 /api/performance/... HTTP API，
	// 只有本作品生成的逐句语音、配图、转场 CG、自定义背景与本地 BGM 使用同目录相对路径。
	htmlText, err := renderPerformanceHTML(string(showRaw))
	if err != nil {
		return performanceBuildResult{}, err
	}
	htmlAbs := filepath.Join(workDir, "performance.html")
	if err := os.WriteFile(htmlAbs, []byte(htmlText), 0o644); err != nil {
		return performanceBuildResult{}, fmt.Errorf("写入 performance.html 失败：%w", err)
	}
	htmlRef := performanceAssetRef{Name: "performance.html", Path: path.Join(dirRel, "performance.html"), URL: fileURLFor(path.Join(dirRel, "performance.html"))}
	scriptRef := performanceAssetRef{Name: "script.json", Path: path.Join(dirRel, "script.json"), URL: fileURLFor(path.Join(dirRel, "script.json"))}
	tlRef := performanceAssetRef{Name: "timeline.json", Path: path.Join(dirRel, "timeline.json"), URL: fileURLFor(path.Join(dirRel, "timeline.json"))}
	showRef := performanceAssetRef{Name: "show.json", Path: path.Join(dirRel, "show.json"), URL: fileURLFor(path.Join(dirRel, "show.json"))}

	// 12) 可选浏览器录制视频。
	var videoRef *performanceAssetRef
	if data, ext, ok, verr := decodeMVVideoDataURL(req.VideoDataURL); verr != nil {
		return performanceBuildResult{}, verr
	} else if ok {
		videoName := "performance" + ext
		videoAbs := filepath.Join(workDir, videoName)
		if err := os.WriteFile(videoAbs, data, 0o644); err != nil {
			return performanceBuildResult{}, fmt.Errorf("写入演出视频失败：%w", err)
		}
		rel := path.Join(dirRel, videoName)
		videoRef = &performanceAssetRef{Name: videoName, Path: rel, URL: fileURLFor(rel)}
	}

	// 13) 独立主题封面：优先采用前端画布按演出主题合成的封面（coverDataUrl）；
	// 未提供时按主题资源顺序兜底（转场 CG → 生成配图 → 自定义背景 → 内嵌舞台背景），
	// 始终落盘为作品夹内的独立 cover.* 文件，供作品列表、预览与视频 poster 使用。
	coverRef, coverErr := buildPerformanceCover(a, workDir, dirRel, strings.TrimSpace(req.CoverDataURL), scenes)
	if coverErr != nil {
		return performanceBuildResult{}, coverErr
	}
	poster := coverRef.URL

	cleanup = false
	return performanceBuildResult{
		Title:           title,
		Folder:          folder,
		Dir:             dirRel,
		Kind:            "performance",
		Duration:        duration,
		LineCount:       len(showLines),
		SceneCount:      len(scenes),
		TransitionCount: len(showTransitions),
		Cast:            castIDs,
		CastNames:       castNames,
		HTML:            htmlRef,
		Cover:           coverRef,
		Video:           videoRef,
		Script:          scriptRef,
		Timeline:        tlRef,
		Show:            showRef,
		AudioLines:      audioLineRefs,
		BGM:             bgmRef,
		Poster:          poster,
	}, nil
}

// buildPerformanceCover 产出作品夹内独立的封面图文件（cover.<ext>）。
func buildPerformanceCover(app *App, workDir, dirRel, coverDataURL string, scenes []performanceShowScene) (performanceAssetRef, error) {
	writeCover := func(name string, data []byte) (performanceAssetRef, error) {
		if err := os.WriteFile(filepath.Join(workDir, name), data, 0o644); err != nil {
			return performanceAssetRef{}, fmt.Errorf("写入演出封面失败：%w", err)
		}
		rel := path.Join(dirRel, name)
		return performanceAssetRef{Name: name, Path: rel, URL: fileURLFor(rel)}, nil
	}
	if coverDataURL != "" {
		data, mimeType, err := decodeDataURL(coverDataURL)
		if err != nil {
			return performanceAssetRef{}, fmt.Errorf("读取演出封面失败：%w", err)
		}
		ext := extFromMime(mimeType, imageExts, ".png")
		if !imageExts[ext] || len(data) == 0 {
			return performanceAssetRef{}, fmt.Errorf("演出封面不是受支持的图像")
		}
		if len(data) > 32<<20 {
			return performanceAssetRef{}, fmt.Errorf("演出封面文件过大")
		}
		return writeCover("cover"+ext, data)
	}
	// 兜底 1：本次生成的转场 CG / 讲解配图 / 自定义背景（作品夹内真实生成物，不复制内嵌资源）。
	for _, relDir := range []string{path.Join("assets", "transitions"), path.Join("assets", "visuals"), path.Join("assets", "backgrounds")} {
		entries, err := os.ReadDir(filepath.Join(workDir, filepath.FromSlash(relDir)))
		if err != nil {
			continue
		}
		names := make([]string, 0, len(entries))
		for _, en := range entries {
			if en.IsDir() {
				continue
			}
			ext := strings.ToLower(path.Ext(en.Name()))
			if imageExts[ext] && ext != ".gif" {
				names = append(names, en.Name())
			}
		}
		sort.Strings(names)
		if len(names) == 0 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(workDir, filepath.FromSlash(relDir), names[0]))
		if err != nil || len(data) == 0 {
			continue
		}
		return writeCover("cover"+strings.ToLower(path.Ext(names[0])), data)
	}
	// 兜底 2：首幕内嵌舞台背景作为封面底图（仅在无前端合成封面且无任何生成图时使用）。
	if len(scenes) > 0 {
		if data, err := assets.ReadArtStudioBackground(scenes[0].SceneType, scenes[0].Style); err == nil && len(data) > 0 {
			return writeCover("cover.webp", data)
		}
	}
	return performanceAssetRef{}, fmt.Errorf("无法生成演出封面：缺少封面数据与可用主题图片")
}

// 星月背景包场景选择：优先使用调用方指定的合法 sceneType/style，否则按剧本文案关键词匹配，
// 仍无匹配时按固定轮转保底，保证输出稳定可复现。
type perfSceneKeywordRule struct {
	Scene    string
	Keywords []string
}

var perfSceneKeywordRules = []perfSceneKeywordRule{
	{Scene: "starlit_observatory", Keywords: []string{"星", "夜", "月亮", "宇宙", "天文", "银河", "深夜", "梦", "观测"}},
	{Scene: "explainer_studio", Keywords: []string{"讲解", "原理", "实验", "图表", "数据", "机制", "科普", "拆解", "步骤", "解释", "为什么", "大屏", "图文", "示意图"}},
	{Scene: "roundtable_room", Keywords: []string{"圆桌", "讨论", "辩论", "观点", "争议", "话题", "互怼", "碰撞", "会诊", "白板", "围桌"}},
	{Scene: "chat_room", Keywords: []string{"闲聊", "聊天", "开场", "日常", "生活", "吐槽", "寒暄", "分享", "心情"}},
	{Scene: "interview_lounge", Keywords: []string{"访谈", "采访", "对谈", "问答", "连麦", "人物", "故事"}},
	{Scene: "formal_stage", Keywords: []string{"演讲", "发布", "报告", "总结", "正式", "陈述", "仪式"}},
}

var perfSceneRotation = []string{"explainer_studio", "roundtable_room", "starlit_observatory", "chat_room", "interview_lounge", "formal_stage"}

func perfSceneKnown(doc perfBackgroundDoc, id string) bool {
	for _, sc := range doc.Scenes {
		if sc.ID == id {
			return true
		}
	}
	return false
}

func perfStyleKnown(doc perfBackgroundDoc, id string) bool {
	for _, st := range doc.Styles {
		if st.ID == id {
			return true
		}
	}
	return false
}

func perfContainsAny(text string, keywords []string) bool {
	for _, kw := range keywords {
		if kw != "" && strings.Contains(text, kw) {
			return true
		}
	}
	return false
}

func choosePerfSceneVisual(title, purpose, prompt, mood, forcedScene, forcedStyle string, doc perfBackgroundDoc, index int) (string, string) {
	text := strings.Join([]string{title, purpose, prompt, mood}, " ")
	sceneType := strings.TrimSpace(forcedScene)
	if !perfSceneKnown(doc, sceneType) {
		bestScore := 0
		sceneType = ""
		for _, rule := range perfSceneKeywordRules {
			if !perfSceneKnown(doc, rule.Scene) {
				continue
			}
			score := 0
			for _, kw := range rule.Keywords {
				score += strings.Count(text, kw)
			}
			if score > bestScore {
				bestScore = score
				sceneType = rule.Scene
			}
		}
		if sceneType == "" {
			for k := 0; k < len(perfSceneRotation); k++ {
				candidate := perfSceneRotation[(index+k)%len(perfSceneRotation)]
				if perfSceneKnown(doc, candidate) {
					sceneType = candidate
					break
				}
			}
		}
		if sceneType == "" && len(doc.Scenes) > 0 {
			sceneType = doc.Scenes[0].ID
		}
	}
	styleID := strings.TrimSpace(forcedStyle)
	if !perfStyleKnown(doc, styleID) {
		switch sceneType {
		case "starlit_observatory":
			styleID = "starry"
		case "chat_room", "interview_lounge":
			styleID = "cozy"
		default:
			styleID = "clean"
			if perfContainsAny(text, []string{"宇宙", "天文", "物理", "科技", "星空", "银河"}) {
				styleID = "starry"
			}
		}
		if !perfStyleKnown(doc, styleID) && len(doc.Styles) > 0 {
			styleID = doc.Styles[0].ID
		}
	}
	return sceneType, styleID
}

func perfSceneLayoutFor(doc perfBackgroundDoc, sceneType string) *perfBackgroundLayout {
	byRatio, ok := doc.Layout[sceneType]
	if !ok {
		return nil
	}
	layout, ok := byRatio[perfBackgroundRatio]
	if !ok {
		return nil
	}
	copied := layout
	return &copied
}

// cleanPerformanceTeaser 去掉模型可能写在 teaser 开头、与片尾卡固定标签重复的同义前缀。
// 同一句里可能出现多层前缀（如「下期预告 · 下期聊：彩虹…」），逐层剥离；
// 「下期聊聊彩虹」中的「下期聊」是动词短语，不按标签前缀处理。
func cleanPerformanceTeaser(raw string) string {
	s := strings.TrimSpace(raw)
	for i := 0; i < 3; i++ {
		before := s
		for _, prefix := range []string{"下期预告", "下期看点", "下期聊", "下期见", "下期", "预告"} {
			if !strings.HasPrefix(s, prefix) {
				continue
			}
			if prefix == "下期聊" && strings.HasPrefix(s, "下期聊聊") {
				continue
			}
			if prefix == "下期" && (strings.HasPrefix(s, "下期预告") || strings.HasPrefix(s, "下期看点") || strings.HasPrefix(s, "下期聊") || strings.HasPrefix(s, "下期见")) {
				continue
			}
			s = strings.TrimSpace(strings.TrimLeft(strings.TrimPrefix(s, prefix), " \t:：·-—"))
			break
		}
		if s == before {
			break
		}
	}
	return strings.TrimSpace(s)
}

func normalizePerfPresentation(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "subtitle":
		return "subtitle"
	case "dialogue", "dialog", "bubble", "":
		return "dialogue"
	default:
		return "dialogue"
	}
}

func resolvePerfHostID(raw string, hostByID map[string]perfHostCatalog, aliasToID map[string]string) string {
	key := strings.ToLower(strings.TrimSpace(raw))
	if key == "" {
		return ""
	}
	if _, ok := hostByID[key]; ok {
		return key
	}
	if id, ok := aliasToID[key]; ok {
		return id
	}
	return ""
}

// readPerfMediaBytes 读取演出构建所需媒体：支持 dataURL、资源库路径、local_data 路径、
// assets_embed:performance/ 内嵌资源、/api/library/file/ 与 /api/performance/bgm/ 引用。
// 运行期不再读取开发期 environment/resource 目录。
func (a *App) readPerfMediaBytes(src perfMediaInput, allowed map[string]bool, fallbackExt string) ([]byte, string, error) {
	if raw := strings.TrimSpace(src.DataURL); raw != "" {
		data, mimeType, err := decodeDataURL(raw)
		if err != nil {
			return nil, "", err
		}
		ext := extFromMime(mimeType, allowed, fallbackExt)
		if !allowed[ext] {
			return nil, "", fmt.Errorf("不支持的媒体类型：%s", ext)
		}
		if len(data) == 0 {
			return nil, "", fmt.Errorf("媒体内容为空")
		}
		return data, ext, nil
	}

	ref := strings.TrimSpace(src.Path)
	if ref == "" {
		ref = strings.TrimSpace(src.URL)
	}
	if ref == "" {
		ref = strings.TrimSpace(src.Name)
	}
	if ref == "" {
		return nil, "", fmt.Errorf("缺少媒体内容")
	}
	if strings.HasPrefix(ref, "data:") {
		data, mimeType, err := decodeDataURL(ref)
		if err != nil {
			return nil, "", err
		}
		ext := extFromMime(mimeType, allowed, fallbackExt)
		if !allowed[ext] {
			return nil, "", fmt.Errorf("不支持的媒体类型：%s", ext)
		}
		return data, ext, nil
	}
	if idx := strings.Index(ref, "/api/performance/bgm/"); idx >= 0 {
		name := ref[idx+len("/api/performance/bgm/"):]
		if q := strings.IndexByte(name, '?'); q >= 0 {
			name = name[:q]
		}
		if decoded, err := url.PathUnescape(name); err == nil {
			name = decoded
		}
		if name == "" || filepath.Base(name) != name || strings.ContainsAny(name, `/\`) {
			return nil, "", fmt.Errorf("非法的背景音乐引用")
		}
		raw, err := assets.ReadArtStudioMusic(name)
		if err != nil {
			return nil, "", fmt.Errorf("背景音乐不存在：%w", err)
		}
		ext := strings.ToLower(filepath.Ext(name))
		return raw, ext, nil
	}

	clean := cleanMVAssetPath(ref)
	if clean == "" {
		return nil, "", fmt.Errorf("非法的媒体路径")
	}
	ext := strings.ToLower(filepath.Ext(clean))
	if !allowed[ext] {
		return nil, "", fmt.Errorf("不支持的媒体类型：%s", ext)
	}
	if strings.HasPrefix(clean, perfEmbedPrefix) {
		rel := strings.TrimPrefix(clean, perfEmbedPrefix)
		raw, err := fs.ReadFile(assets.ArtStudioPerformanceFS(), rel)
		if err != nil {
			return nil, "", fmt.Errorf("内嵌演出资源不存在：%w", err)
		}
		if len(raw) == 0 {
			return nil, "", fmt.Errorf("内嵌演出资源为空")
		}
		return raw, ext, nil
	}
	var abs string
	switch {
	case strings.HasPrefix(clean, "local_data/"):
		abs = filepath.Join(a.DataRoot, filepath.FromSlash(strings.TrimPrefix(clean, "local_data/")))
	case strings.HasPrefix(clean, "multimedia/"):
		abs = filepath.Join(a.DataRoot, filepath.FromSlash(clean))
	default:
		// 资源库条目可能为相对 local_data 的路径（如 multimedia/uploads/...）。
		candidate := filepath.Join(a.DataRoot, filepath.FromSlash(clean))
		if fileExists(candidate) {
			abs = candidate
		} else {
			return nil, "", fmt.Errorf("媒体路径必须位于 local_data 或内嵌演出资源下：%s", clean)
		}
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return nil, "", fmt.Errorf("读取媒体文件失败：%w", err)
	}
	if len(raw) == 0 {
		return nil, "", fmt.Errorf("媒体文件为空")
	}
	return raw, ext, nil
}

// renderPerformanceHTML 把 JSON 演出数据安全注入自包含播放器页面。
func renderPerformanceHTML(showJSON string) (string, error) {
	if strings.TrimSpace(performancePlayerHTML) == "" {
		return "", fmt.Errorf("演出 HTML 播放器模板缺失")
	}
	safe := strings.ReplaceAll(showJSON, "</", "<\\/")
	safe = strings.ReplaceAll(safe, "\u2028", "\\u2028")
	safe = strings.ReplaceAll(safe, "\u2029", "\\u2029")
	marker := "__PERFORMANCE_SHOW_JSON__"
	if !strings.Contains(performancePlayerHTML, marker) {
		return "", fmt.Errorf("演出 HTML 模板缺少数据占位符")
	}
	return strings.Replace(performancePlayerHTML, marker, safe, 1), nil
}
