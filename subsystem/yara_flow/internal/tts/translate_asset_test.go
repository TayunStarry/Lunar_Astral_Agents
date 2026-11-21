package tts

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestPickTranslateAssetPrefersExactLanguagePair(t *testing.T) {
	assets := []TranslateAsset{
		{Name: "wild", Languages: []TranslateLanguagePair{{Source: "*", Target: "ja"}}},
		{Name: "exact", Languages: []TranslateLanguagePair{{Source: "zh", Target: "ja"}}},
	}
	asset, ok := pickTranslateAsset(assets, "zh", "ja")
	if !ok || asset.Name != "exact" {
		t.Fatalf("picked %q ok=%v, want exact", asset.Name, ok)
	}
	if _, ok := pickTranslateAsset(assets, "en", "ja"); !ok {
		t.Fatal("wildcard should match en->ja")
	}
	if _, ok := pickTranslateAsset(assets, "zh", "en"); ok {
		t.Fatal("zh->en should have no asset")
	}
}

func TestBuildTranslatePromptKeepsTextOnce(t *testing.T) {
	prompt := buildTranslatePrompt(
		"Translate from {source_name} to {target_name}.\n{text}",
		"你好", "zh", "ja")
	if !strings.Contains(prompt, "Chinese") || !strings.Contains(prompt, "Japanese") {
		t.Fatalf("prompt missing language names: %s", prompt)
	}
	if strings.Count(prompt, "你好") != 1 {
		t.Fatalf("text should appear once: %s", prompt)
	}
	if prompt := buildTranslatePrompt("", "你好", "zh", "ja"); prompt == "" || !strings.Contains(prompt, "你好") {
		t.Fatal("empty template should still include text")
	}
	autoPrompt := buildTranslatePrompt("", "Привет", "", "ja")
	if !strings.Contains(autoPrompt, "Detect the source language automatically") || !strings.Contains(autoPrompt, "Japanese") {
		t.Fatalf("auto prompt = %s", autoPrompt)
	}
}

// 目标语言可用时，不再要求 translate.yaml 写死源语言对。
func TestPickTranslateAssetByTargetOnly(t *testing.T) {
	assets := []TranslateAsset{{Name: "multi", Languages: []TranslateLanguagePair{{Source: "zh", Target: "ja"}}}}
	if _, ok := pickTranslateAsset(assets, "ru", "ja"); !ok {
		t.Fatal("ru->ja should still use the model; source is detected at runtime")
	}
	if _, ok := pickTranslateAsset(assets, "ru", "en"); ok {
		t.Fatal("en target is not declared by this asset")
	}
}

func TestAssetTranslatorWithoutAssetsIsUnavailable(t *testing.T) {
	translator := NewAssetTranslator(nil, nil)
	_, err := translator.Translate(context.Background(), "你好", "zh", "ja")
	if !errors.Is(err, ErrTranslateUnavailable) {
		t.Fatalf("err = %v, want ErrTranslateUnavailable", err)
	}
	if reason := TranslateUnavailableReason(err); reason != "no_translate_asset" {
		t.Fatalf("reason = %q", reason)
	}
}

func TestTranslateEngineSpecBuildsLlamaServerArgs(t *testing.T) {
	asset := TranslateAsset{
		Name:        "demo",
		ModelPath:   filepath.Join("models", "translate", "demo", "model.gguf"),
		EnginePath:  filepath.Join("models", "llama.cpp", "llama-server.exe"),
		Port:        8091,
		Load:        TranslateLoad{ContextSize: 4096, NGpuLayers: 99},
		IdleTimeout: 120,
		Priority:    20,
		ResourceHint: EngineResourceHint{
			VramMB: 3000,
		},
	}
	spec := asset.EngineSpec()
	if spec.ID != "translate-demo" || spec.Port != 8091 || spec.Health.Path != "/health" {
		t.Fatalf("spec = %+v", spec)
	}
	joined := strings.Join(spec.Args, " ")
	for _, want := range []string{"-m ", "-c 4096", "-ngl 99", "--port 8091"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args %q missing %q", joined, want)
		}
	}
	if spec.UnloadMode != "process" || spec.IdleTimeout != 120 {
		t.Fatalf("lifecycle = %s/%d", spec.UnloadMode, spec.IdleTimeout)
	}
}
