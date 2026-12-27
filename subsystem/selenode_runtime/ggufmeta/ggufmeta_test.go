package ggufmeta

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func writeTestGGUF(t *testing.T, body []byte, count uint64) string {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("GGUF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(3))
	_ = binary.Write(&b, binary.LittleEndian, uint64(0))
	_ = binary.Write(&b, binary.LittleEndian, count)
	b.Write(body)
	p := filepath.Join(t.TempDir(), "test.gguf")
	if err := os.WriteFile(p, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func kvString(key, val string) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.LittleEndian, uint64(len(key)))
	b.WriteString(key)
	_ = binary.Write(&b, binary.LittleEndian, uint32(8))
	_ = binary.Write(&b, binary.LittleEndian, uint64(len(val)))
	b.WriteString(val)
	return b.Bytes()
}

func TestReadStringsFiltersPrefixAndSkipsArrays(t *testing.T) {
	var all bytes.Buffer
	// 字符串数组 KV：读取器应跳过该值，并继续解析后续键。
	_ = binary.Write(&all, binary.LittleEndian, uint64(len("priori.modules")))
	all.WriteString("priori.modules")
	_ = binary.Write(&all, binary.LittleEndian, uint32(9)) // array
	_ = binary.Write(&all, binary.LittleEndian, uint32(8)) // string element
	_ = binary.Write(&all, binary.LittleEndian, uint64(2))
	for _, s := range []string{"core", "adapter.asr"} {
		_ = binary.Write(&all, binary.LittleEndian, uint64(len(s)))
		all.WriteString(s)
	}
	all.Write(kvString("priori.module.adapter.asr.lora_id", "unitool-asr-r16"))
	all.Write(kvString("priori.module.adapter.abstract.lora_id", "unitool-abstract-r16"))
	all.Write(kvString("general.architecture", "priori_routing"))

	path := writeTestGGUF(t, all.Bytes(), 4)
	got, err := ReadStrings(path, "priori.module.adapter.")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["asr.lora_id"] != "unitool-asr-r16" || got["abstract.lora_id"] != "unitool-abstract-r16" {
		t.Fatalf("读取结果异常: %+v", got)
	}
}