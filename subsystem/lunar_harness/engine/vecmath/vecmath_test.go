package vecmath

import (
	"math"
	"testing"
)

func TestCosineAndNormalize(t *testing.T) {
	a := []float32{1, 0}
	b := []float32{1, 0}
	if got := Cosine(a, b); math.Abs(got-1) > 1e-9 {
		t.Fatalf("Cosine 同向 = %v，期望 1", got)
	}
	if got := Cosine([]float32{1, 0}, []float32{0, 1}); math.Abs(got) > 1e-9 {
		t.Fatalf("Cosine 正交 = %v，期望 0", got)
	}
	if got := Cosine(nil, a); got != 0 {
		t.Fatalf("空向量 Cosine = %v，期望 0", got)
	}
	n := Normalize([]float32{3, 4})
	if math.Abs(float64(n[0])-0.6) > 1e-6 || math.Abs(float64(n[1])-0.8) > 1e-6 {
		t.Fatalf("Normalize = %v", n)
	}
	if zero := Normalize([]float32{0, 0}); len(zero) != 2 || zero[0] != 0 {
		t.Fatalf("零向量应原样返回: %v", zero)
	}
	v := []float32{3, 4}
	if !NormalizeInPlace(v) || math.Abs(float64(v[0])-0.6) > 1e-6 {
		t.Fatalf("NormalizeInPlace = %v", v)
	}
	if NormalizeInPlace([]float32{0, 0}) {
		t.Fatal("零向量 NormalizeInPlace 应返回 false")
	}
}
