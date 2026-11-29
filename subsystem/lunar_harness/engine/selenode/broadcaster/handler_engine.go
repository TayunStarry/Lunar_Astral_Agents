package broadcaster

import (
	"encoding/json"
	"net/http"

	"LunarSubsystem/LunarHarness/engine/selenode/speech"
)

// ==== 引擎专属能力端点 ====
//
// 仅存在于单一引擎的能力（语言表）在 /broadcaster/<engine>/ 名下声明专属端点。
// 专属端点调用前自动完成槽位对齐（Activate）。

// OmniVoiceLanguagesHandler /broadcaster/omnivoice/languages 语言列表：
// 激活 OmniVoice 槽位后输出引擎支持的语言（id/name）。
func OmniVoiceLanguagesHandler(w http.ResponseWriter, r *http.Request) {
	withEngineSlot(w, r, EngineOmniVoice, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Content-Type", "application/json")
		langs, err := speech.Languages(EngineOmniVoice)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{
				"success": false,
				"error":   err.Error(),
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"success":   true,
			"languages": langs,
			"count":     len(langs),
		})
	})
}

// withEngineSlot 引擎专属能力端点共用前置：槽位对齐到指定引擎后委托处理器。
func withEngineSlot(w http.ResponseWriter, r *http.Request, engine string, inner http.HandlerFunc) {
	if r.Method == http.MethodOptions {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := Activate(engine); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]any{"success": false, "error": engine + " 引擎加载失败: " + err.Error()})
		return
	}
	inner(w, r)
}
