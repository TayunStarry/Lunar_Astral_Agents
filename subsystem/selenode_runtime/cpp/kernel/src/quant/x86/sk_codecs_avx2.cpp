// src/quant/x86/sk_codecs_avx2.cpp - sk_codecs.cpp as the AVX2 tier (selenode::kernel::quant::sk::avx2), compiled with -mavx2 -mfma -mf16c (MSVC /arch:AVX2).
// Called only after selenode::kernel::quant::caps().avx2 (sk_dispatch.cpp).
#define SNK_SK_TIER_AVX2 1
#define SNK_SK_TIER_NS avx2
#include "../sk_codecs.cpp"
