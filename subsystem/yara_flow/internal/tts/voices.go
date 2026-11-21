package tts

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/paths"
	"gopkg.in/yaml.v3"
)

// ErrVoiceNotConfigured 目标语言没有绑定音色；调用方应明确提示，不得改用其他语言。
var ErrVoiceNotConfigured = errors.New("voice not configured")

// VoiceProfile 音色定义（模型侧不可见）：只描述参考音频与参考文本。
// 目录约定 models/TTS/voices/<language>/<name>/voice.yaml + ref.wav。
type VoiceProfile struct {
	Name         string   `yaml:"name"`
	DisplayName  string   `yaml:"display_name"`
	Language     string   `yaml:"language"`
	RefAudioPath string   `yaml:"ref_audio_path"`
	PromptText   string   `yaml:"prompt_text"`
	PromptLang   string   `yaml:"prompt_lang"`
	Speed        float64  `yaml:"speed"`
	Description  string   `yaml:"description"`
	Tags         []string `yaml:"tags"`
	SourcePath   string   `yaml:"-"`
}

// defaultVoices 供工具层校验语言映射；由 voiceOutput 初始化或保存配置时刷新。
var defaultVoices []VoiceProfile

func SetDefaultVoices(voices []VoiceProfile) {
	defaultVoices = append([]VoiceProfile{}, voices...)
}

func DefaultVoices() []VoiceProfile {
	return append([]VoiceProfile{}, defaultVoices...)
}

// LoadVoices 扫描 voices/<语言>/<音色>/voice.yaml；兼容旧的 voices/*.yaml 扁平布局。
func LoadVoices(dir string) []VoiceProfile {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		dir = paths.Join("models", "TTS", "voices")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		logger.Sugar.Infow("[TTS音色] 未发现 voices 目录", "dir", dir)
		return nil
	}
	var voices []VoiceProfile
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if entry.IsDir() {
			voices = append(voices, loadLanguageDir(dir, path, entry.Name())...)
			continue
		}
		if strings.HasSuffix(strings.ToLower(entry.Name()), ".yaml") {
			if voice, ok := loadVoiceFile(path, "", ""); ok {
				voices = append(voices, voice)
			}
		}
	}
	sort.Slice(voices, func(i, j int) bool {
		if voices[i].Language != voices[j].Language {
			return voices[i].Language < voices[j].Language
		}
		return voices[i].Name < voices[j].Name
	})
	logger.Sugar.Infow("[TTS音色] 已加载", "count", len(voices), "names", voiceNames(voices))
	return voices
}

// loadLanguageDir 读取 <语言>/<音色>/voice.yaml；也接受 <语言>/<音色>.yaml。
func loadLanguageDir(root, langDir, language string) []VoiceProfile {
	entries, err := os.ReadDir(langDir)
	if err != nil {
		logger.Sugar.Warnw("[TTS音色] 语言目录读取失败", "dir", langDir, "error", err)
		return nil
	}
	var voices []VoiceProfile
	for _, entry := range entries {
		path := filepath.Join(langDir, entry.Name())
		if entry.IsDir() {
			voicePath := filepath.Join(path, "voice.yaml")
			if voice, ok := loadVoiceFile(voicePath, entry.Name(), language); ok {
				voices = append(voices, voice)
			}
			continue
		}
		if strings.HasSuffix(strings.ToLower(entry.Name()), ".yaml") && entry.Name() != "voice_map.yaml" {
			if voice, ok := loadVoiceFile(path, strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name())), language); ok {
				voices = append(voices, voice)
			}
		}
	}
	return voices
}

func loadVoiceFile(path, dirName, language string) (VoiceProfile, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		logger.Sugar.Warnw("[TTS音色] 读取失败", "path", path, "error", err)
		return VoiceProfile{}, false
	}
	var voice VoiceProfile
	if err := yaml.Unmarshal(raw, &voice); err != nil {
		logger.Sugar.Warnw("[TTS音色] 解析失败", "path", path, "error", err)
		return VoiceProfile{}, false
	}
	voice.SourcePath = path
	if voice.Name == "" {
		voice.Name = dirName
	}
	if voice.Name == "" {
		voice.Name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	if voice.DisplayName == "" {
		voice.DisplayName = voice.Name
	}
	if voice.Language == "" {
		voice.Language = strings.ToLower(language)
	}
	voice.Language = NormalizeLanguage(voice.Language)
	if voice.PromptLang == "" {
		voice.PromptLang = voice.Language
	}
	if voice.Speed <= 0 {
		voice.Speed = 1
	}
	// 参考音频统一放在音色目录下，voice.yaml 不写路径时默认 ref.wav。
	voiceDir := filepath.Dir(path)
	if voice.RefAudioPath == "" {
		if _, err := os.Stat(filepath.Join(voiceDir, "ref.wav")); err == nil {
			voice.RefAudioPath = filepath.Join(voiceDir, "ref.wav")
		}
	} else if !filepath.IsAbs(voice.RefAudioPath) {
		voice.RefAudioPath = filepath.Join(voiceDir, voice.RefAudioPath)
	}
	if voice.Name == "" || voice.Language == "" {
		return VoiceProfile{}, false
	}
	checkPromptAudio(voice)
	return voice, true
}

// 参考文本每个发声单位的合理时长区间（秒）；超出即说明 prompt_text 与参考音频对不上。
var (
	promptPerUnitZh = [2]float64{0.18, 0.45}
	promptPerUnitEn = [2]float64{0.20, 0.75}
)

// checkPromptAudio 加载音色时校验 prompt_text 与参考音频时长是否明显不符。
// GPT-SoVITS 会把 prompt_text 里未被参考音频覆盖的尾部当成待合成文本念出来，
// 所以换参考素材必须同步改 prompt_text；这里只告警，不阻断加载。
func checkPromptAudio(voice VoiceProfile) {
	prompt := strings.TrimSpace(voice.PromptText)
	if prompt == "" || strings.TrimSpace(voice.RefAudioPath) == "" {
		return
	}
	dur, err := wavDurationSec(voice.RefAudioPath)
	if err != nil || dur <= 0 {
		return
	}
	units, lo, hi := promptUnits(prompt, voice.PromptLang)
	if units == 0 {
		return
	}
	per := dur / float64(units)
	if per < lo || per > hi {
		logger.Sugar.Warnw("[TTS音色] 参考音频与 prompt_text 可能不一致",
			"voice", voice.Name, "ref", voice.RefAudioPath,
			"ref_dur_sec", math.Round(dur*100)/100,
			"prompt_units", units,
			"sec_per_unit", math.Round(per*1000)/1000,
			"expect_sec_per_unit", fmt.Sprintf("%.2f-%.2f", lo, hi),
			"prompt", prompt)
	}
}

// promptUnits 把参考文本换算成发声单位：英文按词，中日文按非标点字符。
func promptUnits(prompt, lang string) (units int, lo, hi float64) {
	if NormalizeLanguage(lang) == "en" {
		return len(strings.Fields(prompt)), promptPerUnitEn[0], promptPerUnitEn[1]
	}
	const punct = "，。！？、；：,.!?;:\"'“”‘’…—~"
	for _, r := range prompt {
		if r == ' ' || r == '\t' || r == '\n' || strings.ContainsRune(punct, r) {
			continue
		}
		units++
	}
	return units, promptPerUnitZh[0], promptPerUnitZh[1]
}

// wavDurationSec 只读 WAV 头算时长，避免为一致性检查引入音频解码依赖。
func wavDurationSec(path string) (float64, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	if len(raw) < 12 || string(raw[:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		return 0, fmt.Errorf("不是 WAV 文件")
	}
	var byteRate uint32
	var dataSize int64 = -1
	for off := 12; off+8 <= len(raw); {
		id := string(raw[off : off+4])
		size := int64(binary.LittleEndian.Uint32(raw[off+4 : off+8]))
		body := off + 8
		if size > 0 {
			switch id {
			case "fmt ":
				// fmt 块：format(2) channels(2) sampleRate(4) byteRate(4) blockAlign(2) bits(2)
				if body+12 <= len(raw) {
					byteRate = binary.LittleEndian.Uint32(raw[body+8 : body+12])
				}
			case "data":
				dataSize = size
			}
		}
		step := size
		if step <= 0 {
			break
		}
		if step%2 == 1 {
			step++ // RIFF 块按偶数字节对齐
		}
		off = body + int(step)
	}
	if byteRate == 0 || dataSize <= 0 {
		return 0, fmt.Errorf("wav 头不完整")
	}
	return float64(dataSize) / float64(byteRate), nil
}

func voiceNames(voices []VoiceProfile) string {
	names := make([]string, 0, len(voices))
	for _, voice := range voices {
		names = append(names, voice.Language+"/"+voice.Name)
	}
	return strings.Join(names, ",")
}

// FindVoice 按名字找音色；也接受 "<语言>/<音色>" 形式（engine.yaml default_voice 就这么写）。
func FindVoice(voices []VoiceProfile, name string) (VoiceProfile, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return VoiceProfile{}, false
	}
	for _, voice := range voices {
		if voice.Name == name || voice.Language+"/"+voice.Name == name {
			return voice, true
		}
	}
	return VoiceProfile{}, false
}

// PickVoice 优先用显式音色；未指定时按语言选第一个。
func PickVoice(voices []VoiceProfile, requested, language, fallback string) (VoiceProfile, bool) {
	if voice, ok := FindVoice(voices, requested); ok {
		return voice, true
	}
	language = NormalizeLanguage(language)
	for _, voice := range voices {
		if voice.Language == language {
			return voice, true
		}
	}
	return FindVoice(voices, fallback)
}

// Languages 返回音色库覆盖的语言（去重有序），供页面下拉。
func Languages(voices []VoiceProfile) []string {
	seen := make(map[string]bool, len(voices))
	var out []string
	for _, voice := range voices {
		if voice.Language == "" || seen[voice.Language] {
			continue
		}
		seen[voice.Language] = true
		out = append(out, voice.Language)
	}
	sort.Strings(out)
	return out
}
