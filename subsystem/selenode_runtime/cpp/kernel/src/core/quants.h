#pragma once

#define SN_COMMON_DECL_C
#include "quant_types.h"

#include "selenode_kernel.h"

// SN internal header

#ifdef __cplusplus
extern "C" {
#endif

// NOTE: these functions are defined as SN_API because they used by the CPU backend

// Quantization
SN_API void quantize_row_q1_0_ref(const float * SN_RESTRICT x, block_q1_0 * SN_RESTRICT y, int64_t k);
SN_API void quantize_row_q2_0_ref(const float * SN_RESTRICT x, block_q2_0 * SN_RESTRICT y, int64_t k);
SN_API void quantize_row_q4_0_ref(const float * SN_RESTRICT x, block_q4_0 * SN_RESTRICT y, int64_t k);
SN_API void quantize_row_q4_1_ref(const float * SN_RESTRICT x, block_q4_1 * SN_RESTRICT y, int64_t k);
SN_API void quantize_row_q5_0_ref(const float * SN_RESTRICT x, block_q5_0 * SN_RESTRICT y, int64_t k);
SN_API void quantize_row_q5_1_ref(const float * SN_RESTRICT x, block_q5_1 * SN_RESTRICT y, int64_t k);
SN_API void quantize_row_q8_0_ref(const float * SN_RESTRICT x, block_q8_0 * SN_RESTRICT y, int64_t k);
SN_API void quantize_row_q8_1_ref(const float * SN_RESTRICT x, block_q8_1 * SN_RESTRICT y, int64_t k);

SN_API void quantize_row_mxfp4_ref(const float * SN_RESTRICT x, block_mxfp4 * SN_RESTRICT y, int64_t k);
SN_API void quantize_row_nvfp4_ref(const float * SN_RESTRICT x, block_nvfp4 * SN_RESTRICT y, int64_t k);
SN_API void quantize_row_f8_e4m3_ref(const float * SN_RESTRICT x, sn_fp8_e4m3_t * SN_RESTRICT y, int64_t k);

SN_API void quantize_row_q2_K_ref(const float * SN_RESTRICT x, block_q2_K * SN_RESTRICT y, int64_t k);
SN_API void quantize_row_q3_K_ref(const float * SN_RESTRICT x, block_q3_K * SN_RESTRICT y, int64_t k);
SN_API void quantize_row_q4_K_ref(const float * SN_RESTRICT x, block_q4_K * SN_RESTRICT y, int64_t k);
SN_API void quantize_row_q5_K_ref(const float * SN_RESTRICT x, block_q5_K * SN_RESTRICT y, int64_t k);
SN_API void quantize_row_q6_K_ref(const float * SN_RESTRICT x, block_q6_K * SN_RESTRICT y, int64_t k);
SN_API void quantize_row_q8_K_ref(const float * SN_RESTRICT x, block_q8_K * SN_RESTRICT y, int64_t k);

SN_API void quantize_row_tq1_0_ref(const float * SN_RESTRICT x, block_tq1_0 * SN_RESTRICT y, int64_t k);
SN_API void quantize_row_tq2_0_ref(const float * SN_RESTRICT x, block_tq2_0 * SN_RESTRICT y, int64_t k);
SN_API void quantize_row_ptq1_0_ref(const float * SN_RESTRICT x, block_ptq1_0 * SN_RESTRICT y, int64_t k);

SN_API void quantize_row_iq3_xxs_ref(const float * SN_RESTRICT x, block_iq3_xxs * SN_RESTRICT y, int64_t k);
SN_API void quantize_row_iq4_nl_ref (const float * SN_RESTRICT x, block_iq4_nl  * SN_RESTRICT y, int64_t k);
SN_API void quantize_row_iq4_xs_ref (const float * SN_RESTRICT x, block_iq4_xs  * SN_RESTRICT y, int64_t k);
SN_API void quantize_row_iq3_s_ref  (const float * SN_RESTRICT x, block_iq3_s   * SN_RESTRICT y, int64_t k);
SN_API void quantize_row_iq2_s_ref  (const float * SN_RESTRICT x, block_iq2_s   * SN_RESTRICT y, int64_t k);

// Dequantization
SN_API void dequantize_row_q1_0(const block_q1_0 * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_q2_0(const block_q2_0 * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_q4_0(const block_q4_0 * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_q4_1(const block_q4_1 * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_q5_0(const block_q5_0 * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_q5_1(const block_q5_1 * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_q8_0(const block_q8_0 * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
//SN_API void dequantize_row_q8_1(const block_q8_1 * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);

SN_API void dequantize_row_mxfp4(const block_mxfp4 * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_nvfp4(const block_nvfp4 * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_f8_e4m3(const sn_fp8_e4m3_t * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);

SN_API void dequantize_row_q2_K(const block_q2_K * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_q3_K(const block_q3_K * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_q4_K(const block_q4_K * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_q5_K(const block_q5_K * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_q6_K(const block_q6_K * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_q8_K(const block_q8_K * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);

SN_API void dequantize_row_tq1_0(const block_tq1_0 * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_tq2_0(const block_tq2_0 * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_ptq1_0(const block_ptq1_0 * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);

SN_API void dequantize_row_iq2_xxs(const block_iq2_xxs * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_iq2_xs (const block_iq2_xs  * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_iq2_s  (const block_iq2_s   * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_iq3_xxs(const block_iq3_xxs * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_iq1_s  (const block_iq1_s   * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_iq1_m  (const block_iq1_m   * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_iq4_nl (const block_iq4_nl  * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_iq4_xs (const block_iq4_xs  * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
SN_API void dequantize_row_iq3_s  (const block_iq3_s   * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);

// Quantization utilizing an importance matrix (a.k.a. "Activation aWare Quantization")
SN_API size_t quantize_iq2_xxs(const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_iq2_xs (const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_iq2_s  (const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_iq3_xxs(const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_iq1_s  (const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_iq1_m  (const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_iq4_nl (const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_iq4_xs (const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_iq3_s  (const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);

SN_API size_t quantize_tq1_0(const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_tq2_0(const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_ptq1_0(const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);

SN_API size_t quantize_q2_K(const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_q3_K(const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_q4_K(const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_q5_K(const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_q6_K(const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_q1_0(const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_q2_0(const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_q4_0(const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_q4_1(const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_q5_0(const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_q5_1(const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_q8_0(const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);

SN_API size_t quantize_mxfp4(const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_nvfp4(const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);
SN_API size_t quantize_f8_e4m3(const float * SN_RESTRICT src, void * SN_RESTRICT dst, int64_t nrows, int64_t n_per_row, const float * imatrix);

SN_API void iq2xs_init_impl(enum sn_type type);
SN_API void iq2xs_free_impl(enum sn_type type);
SN_API void iq3xs_init_impl(int grid_size);
SN_API void iq3xs_free_impl(int grid_size);

#ifdef __cplusplus
}
#endif
