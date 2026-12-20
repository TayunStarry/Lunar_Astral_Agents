package httpapi

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEncodeEmbeddingBase64LittleEndianFloat32(t *testing.T) {
	vec := []float64{1.5, -2.25, 0.125}
	encoded := encodeEmbeddingBase64(vec)
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != len(vec)*4 {
		t.Fatalf("base64 解码长度=%d，期望 %d", len(raw), len(vec)*4)
	}
	for i, want := range vec {
		got := math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
		if got != float32(want) {
			t.Fatalf("第 %d 个分量=%v，期望 %v", i, got, want)
		}
	}
}

func TestTranscriptionRejectsUnsupportedResponseFormat(t *testing.T) {
	for _, format := range []string{"srt", "vtt", "unknown"} {
		req := httptest.NewRequest(http.MethodPost, "/agent/audio/transcriptions",
			strings.NewReader(`{"audio_b64":"AA==","format":"wav","response_format":"`+format+`"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		TranscriptionsHandler(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("response_format=%s status=%d want 400: %s", format, rec.Code, rec.Body.String())
		}
		var body struct {
			Error chatError `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body.Error.Type != "invalid_request_error" || body.Error.Param != "response_format" {
			t.Fatalf("错误体不符合 OpenAI 形状: %s", rec.Body.String())
		}
	}
}

func TestTranscriptionRejectsOutOfRangeTemperature(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/agent/audio/transcriptions",
		strings.NewReader(`{"audio_b64":"AA==","format":"wav","temperature":1.5}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	TranscriptionsHandler(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"param":"temperature"`) {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func testWAV(durationSeconds float64) []byte {
	sampleRate := 16000
	dataSize := int(float64(sampleRate*2) * durationSeconds)
	out := make([]byte, 0, 44+dataSize)
	out = append(out, "RIFF"...)
	out = binary.LittleEndian.AppendUint32(out, uint32(36+dataSize))
	out = append(out, "WAVEfmt "...)
	out = binary.LittleEndian.AppendUint32(out, 16)
	out = binary.LittleEndian.AppendUint16(out, 1)
	out = binary.LittleEndian.AppendUint16(out, 1)
	out = binary.LittleEndian.AppendUint32(out, uint32(sampleRate))
	out = binary.LittleEndian.AppendUint32(out, uint32(sampleRate*2))
	out = binary.LittleEndian.AppendUint16(out, 2)
	out = binary.LittleEndian.AppendUint16(out, 16)
	out = append(out, "data"...)
	out = binary.LittleEndian.AppendUint32(out, uint32(dataSize))
	out = append(out, make([]byte, dataSize)...)
	return out
}

func TestWavDurationSeconds(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString(testWAV(1.5))
	if got := wavDurationSeconds(encoded); math.Abs(got-1.5) > 0.001 {
		t.Fatalf("duration=%v，期望 1.5", got)
	}
	if got := wavDurationSeconds("not-a-wav"); got != 0 {
		t.Fatalf("非 WAV 应返回 0，实际 %v", got)
	}
}