#pragma once

#define SN_COMMON_DECL_C
#include "quant_types.h"

#include "selenode_kernel.h"

// SN CPU internal header

#ifdef __cplusplus
extern "C" {
#endif

// Quantization
void quantize_row_q1_0(const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);
void quantize_row_q2_0(const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);
void quantize_row_ptq1_0(const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);
void quantize_row_q4_0(const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);
void quantize_row_q4_1(const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);
void quantize_row_q5_0(const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);
void quantize_row_q5_1(const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);
void quantize_row_q8_0(const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);
void quantize_row_q8_1(const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);

void quantize_row_mxfp4(const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);
void quantize_row_nvfp4(const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);
void quantize_row_f8_e4m3(const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);

void quantize_row_q2_K(const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);
void quantize_row_q3_K(const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);
void quantize_row_q4_K(const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);
void quantize_row_q5_K(const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);
void quantize_row_q6_K(const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);
void quantize_row_q8_K(const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);

void quantize_row_tq1_0(const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);
void quantize_row_tq2_0(const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);

void quantize_row_iq4_nl (const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);
void quantize_row_iq4_xs (const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);

// Dot product
void sn_vec_dot_q1_0_q8_0(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_q2_0_q8_0(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_f8_e4m3_f32(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_q4_0_q8_0(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_q4_1_q8_1(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_q5_0_q8_0(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_q5_1_q8_1(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_q8_0_q8_0(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);

void sn_vec_dot_mxfp4_q8_0(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_nvfp4_q8_0(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);

void sn_vec_dot_q2_K_q8_K(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_q3_K_q8_K(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_q4_K_q8_K(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_q5_K_q8_K(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_q6_K_q8_K(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);

void sn_vec_dot_tq1_0_q8_K(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_ptq1_0_q8_0(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_tq2_0_q8_K(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);

void sn_vec_dot_iq2_xxs_q8_K(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_iq2_xs_q8_K (int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_iq2_s_q8_K  (int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_iq3_xxs_q8_K(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_iq1_s_q8_K  (int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_iq1_m_q8_K  (int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_iq4_nl_q8_0 (int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_iq4_xs_q8_K (int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_iq3_s_q8_K  (int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);

// Generic implementation
void quantize_row_q8_0_generic(const float * SN_RESTRICT x, void * SN_RESTRICT vy, int64_t k);
void quantize_row_q8_1_generic(const float * SN_RESTRICT x, void * SN_RESTRICT vy, int64_t k);
void quantize_row_q8_K_generic(const float * SN_RESTRICT x, void * SN_RESTRICT y, int64_t k);
void sn_vec_dot_q1_0_q8_0_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_q2_0_q8_0_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_q4_0_q8_0_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_q4_1_q8_1_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_q5_0_q8_0_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_q5_1_q8_1_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_q8_0_q8_0_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);

void sn_vec_dot_mxfp4_q8_0_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_nvfp4_q8_0_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);

void sn_vec_dot_ptq1_0_q8_0_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_tq1_0_q8_K_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_tq2_0_q8_K_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);

void sn_vec_dot_q2_K_q8_K_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_q3_K_q8_K_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_q4_K_q8_K_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_q5_K_q8_K_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy,  size_t by, int nrc);
void sn_vec_dot_q6_K_q8_K_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_iq2_xxs_q8_K_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_iq2_xs_q8_K_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_iq2_s_q8_K_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_iq3_xxs_q8_K_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_iq3_s_q8_K_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_iq1_s_q8_K_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_iq1_m_q8_K_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_iq4_nl_q8_0_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);
void sn_vec_dot_iq4_xs_q8_K_generic(int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT vx, size_t bx, const void * SN_RESTRICT vy, size_t by, int nrc);

#ifdef __cplusplus
}
#endif
