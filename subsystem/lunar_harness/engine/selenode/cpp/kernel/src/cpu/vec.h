// Vectorized functions for fundamental operations

#pragma once

#include "impl.h"
#include "simd-mappings.h"
#include "selenode_kernel.h"
#include "selenode_cpu.h"

#if defined(SN_USE_ACCELERATE)
#include <Accelerate/Accelerate.h>
#endif

// floating point type used to accumulate sums
typedef double sn_float;

#if defined(__ARM_FEATURE_SVE)
inline static void sn_sve_f16_fma_widened(
        svfloat32_t * acc_lo,
        svfloat32_t * acc_hi,
        svfloat16_t x,
        svfloat16_t y) {
#if defined(__ARM_FEATURE_SVE2)
    *acc_lo = svmlalb_f32(*acc_lo, x, y);
    *acc_hi = svmlalt_f32(*acc_hi, x, y);
#else
    // Plain SVE fallback path if SVE2 instructions not available
    svfloat16_t x_even = svtrn1_f16(x, x);
    svfloat16_t x_odd = svtrn2_f16(x, x);

    svfloat16_t y_even = svtrn1_f16(y, y);
    svfloat16_t y_odd = svtrn2_f16(y, y);

    svbool_t pg = svptrue_b32();

    *acc_lo = svmla_f32_x(pg, *acc_lo, svcvt_f32_f16_x(pg, x_even), svcvt_f32_f16_x(pg, y_even));
    *acc_hi = svmla_f32_x(pg, *acc_hi, svcvt_f32_f16_x(pg, x_odd), svcvt_f32_f16_x(pg, y_odd));
#endif
}

inline static sn_float sn_sve_sum_f32x2(svfloat32_t sum_lo, svfloat32_t sum_hi) {
    return (sn_float) (svaddv_f32(svptrue_b32(), sum_lo) + svaddv_f32(svptrue_b32(), sum_hi));
}
#endif

#define SN_GELU_FP16

#define SN_SOFT_MAX_UNROLL 4
#define SN_VEC_DOT_UNROLL  2
#define SN_VEC_MAD_UNROLL  32

#ifdef __cplusplus
extern "C" {
#endif

//
// global data
//

// precomputed gelu table for f16 (128 KB)
extern sn_fp16_t sn_table_gelu_f16[1 << 16];

// precomputed quick gelu table for f16 (128 KB)
extern sn_fp16_t sn_table_gelu_quick_f16[1 << 16];

//
// fundamental operations
//

void sn_vec_dot_f32(int n, float * SN_RESTRICT s, size_t bs, const float * SN_RESTRICT x, size_t bx, const float * SN_RESTRICT y, size_t by, int nrc);
void sn_vec_dot_bf16(int n, float * SN_RESTRICT s, size_t bs, sn_bf16_t * SN_RESTRICT x, size_t bx, sn_bf16_t * SN_RESTRICT y, size_t by, int nrc);
void sn_vec_dot_f16(int n, float * SN_RESTRICT s, size_t bs, sn_fp16_t * SN_RESTRICT x, size_t bx, sn_fp16_t * SN_RESTRICT y, size_t by, int nrc);
void sn_vec_dot_f16_f32(int n, float * SN_RESTRICT s, size_t bs, const sn_fp16_t * SN_RESTRICT x, size_t bx, const float * SN_RESTRICT y, size_t by, int nrc);

void sn_vec_silu_f32(const int n, float * y, const float * x);
sn_float sn_vec_cvar_f32(const int n, float * y, const float * x, const float mean); //it will also center y ( y = y - mean )
sn_float sn_vec_soft_max_f32(const int n, float * y, const float * x, float max);
sn_float sn_vec_log_soft_max_f32(const int n, float * y, const float * x, float max);

inline static void sn_vec_set_i8(const int n, int8_t * x, const int8_t v) { for (int i = 0; i < n; ++i) x[i] = v; }
inline static void sn_vec_set_i16(const int n, int16_t * x, const int16_t v) { for (int i = 0; i < n; ++i) x[i] = v; }

inline static void sn_vec_set_i32(const int n, int32_t * x, const int32_t   v) { for (int i = 0; i < n; ++i) x[i] = v;    }
inline static void sn_vec_cpy_i32(const int n, int32_t * y, const int32_t * x) { for (int i = 0; i < n; ++i) y[i] = x[i]; }

inline static void sn_vec_set_f16(const int n, sn_fp16_t * x, const sn_fp16_t v) { for (int i = 0; i < n; ++i) x[i] = v; }
inline static void sn_vec_set_bf16(const int n, sn_bf16_t * x, const sn_bf16_t v) { for (int i = 0; i < n; ++i) x[i] = v; }

inline static void sn_vec_add_f32 (const int n, float * z, const float * x, const float * y) {
    int i = 0;
#if defined(__AVX2__)
    for (; i + 7 < n; i += 8) {
        __m256 vx = _mm256_loadu_ps(x + i);
        __m256 vy = _mm256_loadu_ps(y + i);
        __m256 vz = _mm256_add_ps(vx, vy);
        _mm256_storeu_ps(z + i, vz);
    }
#endif
    for (; i < n; ++i) {
        z[i] = x[i] + y[i];
    }
}

inline static void sn_vec_add_f16 (const int n, sn_fp16_t * z, const sn_fp16_t * x, const sn_fp16_t * y) {
    for (int i = 0; i < n; ++i) {
        z[i] = SN_CPU_FP32_TO_FP16(SN_CPU_FP16_TO_FP32(x[i]) + SN_CPU_FP16_TO_FP32(y[i]));
    }
}
inline static void sn_vec_add1_f32(const int n, float * z, const float * x, const float   v) { for (int i = 0; i < n; ++i) z[i]  = x[i] + v;    }
inline static void sn_vec_acc_f32 (const int n, float * y, const float * x)                  { for (int i = 0; i < n; ++i) y[i] += x[i];        }
inline static void sn_vec_acc1_f32(const int n, float * y, const float   v)                  { for (int i = 0; i < n; ++i) y[i] += v;           }
inline static void sn_vec_sub_f32 (const int n, float * z, const float * x, const float * y) { for (int i = 0; i < n; ++i) z[i]  = x[i] - y[i]; }
inline static void sn_vec_sub_f16 (const int n, sn_fp16_t * z, const sn_fp16_t * x, const sn_fp16_t * y) {
    for (int i = 0; i < n; ++i) {
        z[i] = SN_CPU_FP32_TO_FP16(SN_CPU_FP16_TO_FP32(x[i]) - SN_CPU_FP16_TO_FP32(y[i]));
    }
}
inline static void sn_vec_set_f32 (const int n, float * x, const float   v)                  { for (int i = 0; i < n; ++i) x[i]  = v;           }
inline static void sn_vec_cpy_f32 (const int n, float * y, const float * x)                  { for (int i = 0; i < n; ++i) y[i]  = x[i];        }
inline static void sn_vec_neg_f32 (const int n, float * y, const float * x)                  { for (int i = 0; i < n; ++i) y[i]  = -x[i];       }
inline static void sn_vec_neg_f16 (const int n, sn_fp16_t * y, const sn_fp16_t * x) {
    for (int i = 0; i < n; ++i) {
        y[i] = SN_CPU_FP32_TO_FP16(-SN_CPU_FP16_TO_FP32(x[i]));
    }
}

inline static void sn_vec_mul_f32 (const int n, float * z, const float * x, const float * y) { for (int i = 0; i < n; ++i) z[i]  = x[i]*y[i];   }
inline static void sn_vec_mul_f16 (const int n, sn_fp16_t * z, const sn_fp16_t * x, const sn_fp16_t * y) {
    for (int i = 0; i < n; ++i) {
        z[i] = SN_CPU_FP32_TO_FP16(SN_CPU_FP16_TO_FP32(x[i]) * SN_CPU_FP16_TO_FP32(y[i]));
    }
}
inline static void sn_vec_div_f32 (const int n, float * z, const float * x, const float * y) { for (int i = 0; i < n; ++i) z[i]  = x[i]/y[i];   }
inline static void sn_vec_div_f16 (const int n, sn_fp16_t * z, const sn_fp16_t * x, const sn_fp16_t * y) {
    for (int i = 0; i < n; ++i) {
        z[i] = SN_CPU_FP32_TO_FP16(SN_CPU_FP16_TO_FP32(x[i]) / SN_CPU_FP16_TO_FP32(y[i]));
    }
}

// compute SN_VEC_DOT_UNROLL dot products at once
// xs - x row stride in bytes
inline static void sn_vec_dot_f16_unroll(const int n, const int xs, float * SN_RESTRICT s, void * SN_RESTRICT xv, sn_fp16_t * SN_RESTRICT y) {
    sn_float sumf[SN_VEC_DOT_UNROLL] = { 0.0 };

    sn_fp16_t * SN_RESTRICT x[SN_VEC_DOT_UNROLL];

    for (int i = 0; i < SN_VEC_DOT_UNROLL; ++i) {
        x[i] = (sn_fp16_t *) ((char *) xv + i*xs);
    }

#if defined(SN_SIMD)
    #if defined(__ARM_FEATURE_SVE)

        const int sn_f16_epr = svcnth();
        const int sn_f16_step = 2 * sn_f16_epr;
        int np = n - (n % sn_f16_step);
        int np2 = n - (n % sn_f16_epr);

        svfloat32_t sum_0_0_lo = svdup_n_f32(0.0f);
        svfloat32_t sum_0_0_hi = svdup_n_f32(0.0f);
        svfloat32_t sum_0_1_lo = svdup_n_f32(0.0f);
        svfloat32_t sum_0_1_hi = svdup_n_f32(0.0f);
        svfloat32_t sum_1_0_lo = svdup_n_f32(0.0f);
        svfloat32_t sum_1_0_hi = svdup_n_f32(0.0f);
        svfloat32_t sum_1_1_lo = svdup_n_f32(0.0f);
        svfloat32_t sum_1_1_hi = svdup_n_f32(0.0f);

        for (int i = 0; i < np; i += sn_f16_step) {
            const svfloat16_t ay0 = SN_F16x_VEC_LOAD(y + i, 0);
            const svfloat16_t ax00 = SN_F16x_VEC_LOAD(x[0] + i, 0);
            const svfloat16_t ax01 = SN_F16x_VEC_LOAD(x[1] + i, 0);

            sn_sve_f16_fma_widened(&sum_0_0_lo, &sum_0_0_hi, ax00, ay0);
            sn_sve_f16_fma_widened(&sum_1_0_lo, &sum_1_0_hi, ax01, ay0);

            const svfloat16_t ay1 = SN_F16x_VEC_LOAD(y + i + 1 * sn_f16_epr, 0);
            const svfloat16_t ax10 = SN_F16x_VEC_LOAD(x[0] + i + 1 * sn_f16_epr, 0);
            const svfloat16_t ax11 = SN_F16x_VEC_LOAD(x[1] + i + 1 * sn_f16_epr, 0);

            sn_sve_f16_fma_widened(&sum_0_1_lo, &sum_0_1_hi, ax10, ay1);
            sn_sve_f16_fma_widened(&sum_1_1_lo, &sum_1_1_hi, ax11, ay1);
        }

        for (int i = np; i < np2; i += sn_f16_epr) {
            const svfloat16_t ry = SN_F16x_VEC_LOAD(y + i, 0);
            const svfloat16_t rx0 = SN_F16x_VEC_LOAD(x[0] + i, 0);
            const svfloat16_t rx1 = SN_F16x_VEC_LOAD(x[1] + i, 0);

            sn_sve_f16_fma_widened(&sum_0_0_lo, &sum_0_0_hi, rx0, ry);
            sn_sve_f16_fma_widened(&sum_1_0_lo, &sum_1_0_hi, rx1, ry);
        }

        if (np2 < n) {
            const svbool_t pg = svwhilelt_b16(np2, n);
            const svfloat16_t ay = svld1_f16(pg, (const __fp16 *)(y + np2));
            const svfloat16_t ax0 = svld1_f16(pg, (const __fp16 *)(x[0] + np2));
            const svfloat16_t ax1 = svld1_f16(pg, (const __fp16 *)(x[1] + np2));

            sn_sve_f16_fma_widened(&sum_0_0_lo, &sum_0_0_hi, ax0, ay);
            sn_sve_f16_fma_widened(&sum_1_0_lo, &sum_1_0_hi, ax1, ay);
        }

        svfloat32_t sum_0_lo = svadd_f32_x(DEFAULT_PG32, sum_0_0_lo, sum_0_1_lo);
        svfloat32_t sum_0_hi = svadd_f32_x(DEFAULT_PG32, sum_0_0_hi, sum_0_1_hi);
        svfloat32_t sum_1_lo = svadd_f32_x(DEFAULT_PG32, sum_1_0_lo, sum_1_1_lo);
        svfloat32_t sum_1_hi = svadd_f32_x(DEFAULT_PG32, sum_1_0_hi, sum_1_1_hi);
        sumf[0] = sn_sve_sum_f32x2(sum_0_lo, sum_0_hi);
        sumf[1] = sn_sve_sum_f32x2(sum_1_lo, sum_1_hi);
        np = n;
    #elif defined(__riscv_v)
        #if defined(__riscv_zvfh)
            size_t vl = __riscv_vsetvlmax_e32m4();

            // initialize accumulators to all zeroes
            vfloat32m4_t vsum0_0 = __riscv_vfmv_v_f_f32m4(0.0f, vl);
            vfloat32m4_t vsum0_1 = __riscv_vfmv_v_f_f32m4(0.0f, vl);
            vfloat32m4_t vsum1_0 = __riscv_vfmv_v_f_f32m4(0.0f, vl);
            vfloat32m4_t vsum1_1 = __riscv_vfmv_v_f_f32m4(0.0f, vl);

            // calculate step size
            const size_t epr = __riscv_vsetvlmax_e16m2();
            const size_t step = epr * 2;
            int np = (n & ~(step - 1));

            // unroll by 2 along the row dimension
            for (int i = 0; i < np; i += step) {
                vfloat16m2_t ay0 = __riscv_vle16_v_f16m2((const _Float16 *)(y + i), epr);
                vfloat16m2_t ax0_0 = __riscv_vle16_v_f16m2((const _Float16 *)(x[0] + i), epr);
                vfloat16m2_t ax1_0 = __riscv_vle16_v_f16m2((const _Float16 *)(x[1] + i), epr);
                vsum0_0 = __riscv_vfwmacc_vv_f32m4(vsum0_0, ax0_0, ay0, epr);
                vsum1_0 = __riscv_vfwmacc_vv_f32m4(vsum1_0, ax1_0, ay0, epr);

                vfloat16m2_t ay1 = __riscv_vle16_v_f16m2((const _Float16 *)(y + i + epr), epr);
                vfloat16m2_t ax0_1 = __riscv_vle16_v_f16m2((const _Float16 *)(x[0] + i + epr), epr);
                vfloat16m2_t ax1_1 = __riscv_vle16_v_f16m2((const _Float16 *)(x[1] + i + epr), epr);
                vsum0_1 = __riscv_vfwmacc_vv_f32m4(vsum0_1, ax0_1, ay1, epr);
                vsum1_1 = __riscv_vfwmacc_vv_f32m4(vsum1_1, ax1_1, ay1, epr);
            }

            vfloat32m4_t vsum0 = __riscv_vfadd_vv_f32m4(vsum0_0, vsum0_1, vl);
            vfloat32m4_t vsum1 = __riscv_vfadd_vv_f32m4(vsum1_0, vsum1_1, vl);

            // leftovers
            for (int i = np; i < n; i += vl) {
                vl = __riscv_vsetvl_e16m2(n - i);
                vfloat16m2_t ay = __riscv_vle16_v_f16m2((const _Float16 *)(y + i), vl);
                vfloat16m2_t ax0 = __riscv_vle16_v_f16m2((const _Float16 *)(x[0] + i), vl);
                vfloat16m2_t ax1 = __riscv_vle16_v_f16m2((const _Float16 *)(x[1] + i), vl);

                vsum0 = __riscv_vfwmacc_vv_f32m4(vsum0, ax0, ay, vl);
                vsum1 = __riscv_vfwmacc_vv_f32m4(vsum1, ax1, ay, vl);
            }

            // reduce
            vl = __riscv_vsetvlmax_e32m2();
            vfloat32m2_t acc0_0 = __riscv_vfadd_vv_f32m2(__riscv_vget_v_f32m4_f32m2(vsum0, 0),
                                        __riscv_vget_v_f32m4_f32m2(vsum0, 1), vl);
            vl = __riscv_vsetvlmax_e32m1();
            vfloat32m1_t acc0_1 = __riscv_vfadd_vv_f32m1(__riscv_vget_v_f32m2_f32m1(acc0_0, 0),
            __riscv_vget_v_f32m2_f32m1(acc0_0, 1), vl);
            vfloat32m1_t redsum0 = __riscv_vfredusum_vs_f32m1_f32m1(
                                        acc0_1, __riscv_vfmv_v_f_f32m1(0.0f, 1), vl);

            vl = __riscv_vsetvlmax_e32m2();
            vfloat32m2_t acc1_0 = __riscv_vfadd_vv_f32m2(__riscv_vget_v_f32m4_f32m2(vsum1, 0),
                                        __riscv_vget_v_f32m4_f32m2(vsum1, 1), vl);
            vl = __riscv_vsetvlmax_e32m1();
            vfloat32m1_t acc1_1 = __riscv_vfadd_vv_f32m1(__riscv_vget_v_f32m2_f32m1(acc1_0, 0),
                                        __riscv_vget_v_f32m2_f32m1(acc1_0, 1), vl);
            vfloat32m1_t redsum1 = __riscv_vfredusum_vs_f32m1_f32m1(
                                        acc1_1, __riscv_vfmv_v_f_f32m1(0.0f, 1), vl);
            sumf[0] = __riscv_vfmv_f_s_f32m1_f32(redsum0);
            sumf[1] = __riscv_vfmv_f_s_f32m1_f32(redsum1);
            np = n;
        #else
            const int np = 0;
        #endif
    #else
        const int np = (n & ~(SN_F16_DOT_STEP - 1));

        SN_F16_DOT_VEC sum[SN_VEC_DOT_UNROLL][SN_F16_DOT_ARR] = { { SN_F16_DOT_VEC_ZERO } };

        SN_F16_DOT_VEC ax[SN_F16_DOT_ARR];
        SN_F16_DOT_VEC ay[SN_F16_DOT_ARR];

        for (int i = 0; i < np; i += SN_F16_DOT_STEP) {
            for (int j = 0; j < SN_F16_DOT_ARR; j++) {
                ay[j] = SN_F16_DOT_VEC_LOAD(y + i + j*SN_F16_DOT_EPR, j);

                for (int k = 0; k < SN_VEC_DOT_UNROLL; ++k) {
                    ax[j] = SN_F16_DOT_VEC_LOAD(x[k] + i + j*SN_F16_DOT_EPR, j);

                    sum[k][j] = SN_F16_DOT_VEC_FMA(sum[k][j], ax[j], ay[j]);
                }
            }
        }

        // reduce sum0..sum3 to sum0
        for (int k = 0; k < SN_VEC_DOT_UNROLL; ++k) {
            SN_F16_DOT_VEC_REDUCE(sumf[k], sum[k]);
        }
    #endif
#else
    // scalar path
    const int np = 0;
#endif
    // scalar and leftovers
    for (int i = np; i < n; ++i) {
        for (int j = 0; j < SN_VEC_DOT_UNROLL; ++j) {
            sumf[j] += (sn_float)(SN_CPU_FP16_TO_FP32(x[j][i])*SN_CPU_FP16_TO_FP32(y[i]));
        }
    }

    for (int i = 0; i < SN_VEC_DOT_UNROLL; ++i) {
        s[i] = (float)sumf[i];
    }
}

inline static void sn_vec_mad_f32(const int n, float * SN_RESTRICT y, const float * SN_RESTRICT x, const float v) {
#if defined(SN_SIMD)
    #if defined(__ARM_FEATURE_SVE)

        const int sve_register_length = sn_cpu_get_sve_cnt() * 8;
        const int sn_f32_epr = sve_register_length / 32;//8;//svcntw(); // SVE128:4, SVE256:8, SVE512:16
        const int sn_f32_step = 8 * sn_f32_epr; // choose 8 SVE registers
        SN_F32_VEC vx = SN_F32_VEC_SET1(v);

        const int np = (n & ~(sn_f32_step - 1));
        svfloat32_t ax1, ax2, ax3, ax4, ax5, ax6, ax7, ax8;
        svfloat32_t ay1, ay2, ay3, ay4, ay5, ay6, ay7, ay8;
        for (int i = 0; i < np; i += sn_f32_step) {

            ax1 = SN_F32_VEC_LOAD(x + i);
            ay1 = SN_F32_VEC_LOAD(y + i);
            ay1 = SN_F32_VEC_FMA(ay1, ax1, vx);

            SN_F32_VEC_STORE(y + i, ay1);

            ax2 = SN_F32_VEC_LOAD(x + i + 1*sn_f32_epr);
            ay2 = SN_F32_VEC_LOAD(y + i + 1*sn_f32_epr);
            ay2 = SN_F32_VEC_FMA(ay2, ax2, vx);

            SN_F32_VEC_STORE(y + i + 1*sn_f32_epr, ay2);

            ax3 = SN_F32_VEC_LOAD(x + i + 2*sn_f32_epr);
            ay3 = SN_F32_VEC_LOAD(y + i + 2*sn_f32_epr);
            ay3 = SN_F32_VEC_FMA(ay3, ax3, vx);

            SN_F32_VEC_STORE(y + i + 2*sn_f32_epr, ay3);

            ax4 = SN_F32_VEC_LOAD(x + i + 3*sn_f32_epr);
            ay4 = SN_F32_VEC_LOAD(y + i + 3*sn_f32_epr);
            ay4 = SN_F32_VEC_FMA(ay4, ax4, vx);

            SN_F32_VEC_STORE(y + i + 3*sn_f32_epr, ay4);

            ax5 = SN_F32_VEC_LOAD(x + i + 4*sn_f32_epr);
            ay5 = SN_F32_VEC_LOAD(y + i + 4*sn_f32_epr);
            ay5 = SN_F32_VEC_FMA(ay5, ax5, vx);

            SN_F32_VEC_STORE(y + i + 4*sn_f32_epr, ay5);

            ax6 = SN_F32_VEC_LOAD(x + i + 5*sn_f32_epr);
            ay6 = SN_F32_VEC_LOAD(y + i + 5*sn_f32_epr);
            ay6 = SN_F32_VEC_FMA(ay6, ax6, vx);

            SN_F32_VEC_STORE(y + i + 5*sn_f32_epr, ay6);

            ax7 = SN_F32_VEC_LOAD(x + i + 6*sn_f32_epr);
            ay7 = SN_F32_VEC_LOAD(y + i + 6*sn_f32_epr);
            ay7 = SN_F32_VEC_FMA(ay7, ax7, vx);

            SN_F32_VEC_STORE(y + i + 6*sn_f32_epr, ay7);

            ax8 = SN_F32_VEC_LOAD(x + i + 7*sn_f32_epr);
            ay8 = SN_F32_VEC_LOAD(y + i + 7*sn_f32_epr);
            ay8 = SN_F32_VEC_FMA(ay8, ax8, vx);

            SN_F32_VEC_STORE(y + i + 7*sn_f32_epr, ay8);
        }
        // leftovers
        // Since 8 unrolls are done in above loop, leftovers lie in range [0, sn_f32_step] which is handled in below loop
        const int np2 = (n & ~(sn_f32_epr - 1));
        for (int i = np; i < np2; i += sn_f32_epr) {
            ax1 = SN_F32_VEC_LOAD(x + i);
            ay1 = SN_F32_VEC_LOAD(y + i);
            ay1 = SN_F32_VEC_FMA(ay1, ax1, vx);

            SN_F32_VEC_STORE(y + i, ay1);
        }
        // maximum number of leftover elements will be less that sn_f32_epr. Apply predicated svmad on available elements only
        if (np2 < n) {
            svbool_t pg =svwhilelt_b32(np2, n);
            ax1 = svld1_f32(pg, x + np2);
            ay1 = svld1_f32(pg, y + np2);
            ay1 = svmad_f32_m(pg, ax1, vx, ay1);

            svst1_f32(pg, y + np2, ay1);
        }
    #elif defined(__riscv_v)
        for (int i = 0, avl; i < n; i += avl) {
            avl = __riscv_vsetvl_e32m8(n - i);
            vfloat32m8_t ax = __riscv_vle32_v_f32m8(&x[i], avl);
            vfloat32m8_t ay = __riscv_vle32_v_f32m8(&y[i], avl);
            vfloat32m8_t ny = __riscv_vfmadd_vf_f32m8(ax, v, ay, avl);
            __riscv_vse32_v_f32m8(&y[i], ny, avl);
        }
    #else
        const int np = (n & ~(SN_F32_STEP - 1));

        SN_F32_VEC vx = SN_F32_VEC_SET1(v);

        SN_F32_VEC ax[SN_F32_ARR];
        SN_F32_VEC ay[SN_F32_ARR];

        for (int i = 0; i < np; i += SN_F32_STEP) {
            for (int j = 0; j < SN_F32_ARR; j++) {
                ax[j] = SN_F32_VEC_LOAD(x + i + j*SN_F32_EPR);
                ay[j] = SN_F32_VEC_LOAD(y + i + j*SN_F32_EPR);
                ay[j] = SN_F32_VEC_FMA(ay[j], ax[j], vx);

                SN_F32_VEC_STORE(y + i + j*SN_F32_EPR, ay[j]);
            }
        }

        // leftovers
        for (int i = np; i < n; ++i) {
            y[i] += x[i]*v;
        }
    #endif
#else
    // scalar
    for (int i = 0; i < n; ++i) {
        y[i] += x[i]*v;
    }
#endif
}

// y (F32) += x (F16)*v
// on AVX512, AVX with F16C, NEON and RVV, x is widened to F32 in-register and fused into the multiply-add
inline static void sn_vec_mad_f16_f32(const int n, float * SN_RESTRICT y, const sn_fp16_t * SN_RESTRICT x, const float v) {
    int i = 0;
#if defined(__AVX512F__)
    const __m512 vx = _mm512_set1_ps(v);
    for (; i + 16 <= n; i += 16) {
        const __m512 ax = _mm512_cvtph_ps(_mm256_loadu_si256((const __m256i *)(x + i)));
        _mm512_storeu_ps(y + i, _mm512_fmadd_ps(ax, vx, _mm512_loadu_ps(y + i)));
    }
#elif defined(__AVX__) && defined(__F16C__)
    const __m256 vx = _mm256_set1_ps(v);
    for (; i + 8 <= n; i += 8) {
        const __m256 ax = _mm256_cvtph_ps(_mm_loadu_si128((const __m128i *)(x + i)));
        _mm256_storeu_ps(y + i, SN_F32x8_FMA(_mm256_loadu_ps(y + i), ax, vx));
    }
#elif defined(__ARM_NEON) && defined(__ARM_FEATURE_FMA) && defined(__ARM_FP16_FORMAT_IEEE)
    const float32x4_t vx = vdupq_n_f32(v);
    for (; i + 8 <= n; i += 8) {
        const float16x8_t ax = vld1q_f16((const __fp16 *)(x + i));
        vst1q_f32(y + i + 0, vfmaq_f32(vld1q_f32(y + i + 0), vcvt_f32_f16(vget_low_f16 (ax)), vx));
        vst1q_f32(y + i + 4, vfmaq_f32(vld1q_f32(y + i + 4), vcvt_f32_f16(vget_high_f16(ax)), vx));
    }
#elif defined(__riscv_v_intrinsic) && defined(__riscv_zvfhmin)
    for (int vl; i < n; i += vl) {
        vl = __riscv_vsetvl_e16m2(n - i);
        const vfloat32m4_t ax = __riscv_vfwcvt_f_f_v_f32m4(__riscv_vle16_v_f16m2((const _Float16 *)x + i, vl), vl);
        __riscv_vse32_v_f32m4(y + i, __riscv_vfmacc_vf_f32m4(__riscv_vle32_v_f32m4(y + i, vl), v, ax, vl), vl);
    }
#endif
    for (; i < n; ++i) {
        y[i] += SN_CPU_FP16_TO_FP32(x[i])*v;
    }
}

inline static void sn_vec_mad_f16(const int n, sn_fp16_t * SN_RESTRICT y, const sn_fp16_t * SN_RESTRICT x, const float v) {
#if defined(SN_SIMD) && defined(__ARM_FEATURE_SVE)
    const int sve_register_length = svcntb() * 8;
    const int sn_f16_epr = sve_register_length / 16;
    const int sn_f16_step = 8 * sn_f16_epr;

    SN_F16x_VEC vx = SN_F16x_VEC_SET1(v);

    int np = (n & ~(sn_f16_step - 1));

    svfloat16_t ax1, ax2, ax3, ax4, ax5, ax6, ax7, ax8;
    svfloat16_t ay1, ay2, ay3, ay4, ay5, ay6, ay7, ay8;
    for (int i = 0; i < np; i += sn_f16_step) {
        ax1 = SN_F16x_VEC_LOAD(x + i + 0 * sn_f16_epr, 0);
        ay1 = SN_F16x_VEC_LOAD(y + i + 0 * sn_f16_epr, 0);
        ay1 = SN_F16x_VEC_FMA(ay1, ax1, vx);

        SN_F16x_VEC_STORE(y + i + 0 * sn_f16_epr, ay1, 0);

        ax2 = SN_F16x_VEC_LOAD(x + i + 1 * sn_f16_epr, 1);
        ay2 = SN_F16x_VEC_LOAD(y + i + 1 * sn_f16_epr, 1);
        ay2 = SN_F16x_VEC_FMA(ay2, ax2, vx);

        SN_F16x_VEC_STORE(y + i + 1 * sn_f16_epr, ay2, 1);

        ax3 = SN_F16x_VEC_LOAD(x + i + 2 * sn_f16_epr, 2);
        ay3 = SN_F16x_VEC_LOAD(y + i + 2 * sn_f16_epr, 2);
        ay3 = SN_F16x_VEC_FMA(ay3, ax3, vx);

        SN_F16x_VEC_STORE(y + i + 2 * sn_f16_epr, ay3, 2);

        ax4 = SN_F16x_VEC_LOAD(x + i + 3 * sn_f16_epr, 3);
        ay4 = SN_F16x_VEC_LOAD(y + i + 3 * sn_f16_epr, 3);
        ay4 = SN_F16x_VEC_FMA(ay4, ax4, vx);

        SN_F16x_VEC_STORE(y + i + 3 * sn_f16_epr, ay4, 3);

        ax5 = SN_F16x_VEC_LOAD(x + i + 4 * sn_f16_epr, 4);
        ay5 = SN_F16x_VEC_LOAD(y + i + 4 * sn_f16_epr, 4);
        ay5 = SN_F16x_VEC_FMA(ay5, ax5, vx);

        SN_F16x_VEC_STORE(y + i + 4 * sn_f16_epr, ay5, 4);

        ax6 = SN_F16x_VEC_LOAD(x + i + 5 * sn_f16_epr, 5);
        ay6 = SN_F16x_VEC_LOAD(y + i + 5 * sn_f16_epr, 5);
        ay6 = SN_F16x_VEC_FMA(ay6, ax6, vx);

        SN_F16x_VEC_STORE(y + i + 5 * sn_f16_epr, ay6, 5);

        ax7 = SN_F16x_VEC_LOAD(x + i + 6 * sn_f16_epr, 6);
        ay7 = SN_F16x_VEC_LOAD(y + i + 6 * sn_f16_epr, 6);
        ay7 = SN_F16x_VEC_FMA(ay7, ax7, vx);

        SN_F16x_VEC_STORE(y + i + 6 * sn_f16_epr, ay7, 6);

        ax8 = SN_F16x_VEC_LOAD(x + i + 7 * sn_f16_epr, 7);
        ay8 = SN_F16x_VEC_LOAD(y + i + 7 * sn_f16_epr, 7);
        ay8 = SN_F16x_VEC_FMA(ay8, ax8, vx);

        SN_F16x_VEC_STORE(y + i + 7 * sn_f16_epr, ay8, 7);
    }
    const int np2 = (n & ~(sn_f16_epr - 1));
    for (int k = np; k < np2; k += sn_f16_epr) {
        svfloat16_t rx = SN_F16x_VEC_LOAD(x + k, 0);
        svfloat16_t ry = SN_F16x_VEC_LOAD(y + k, 0);
        ry = SN_F16x_VEC_FMA(ry, rx, vx);

        SN_F16x_VEC_STORE(y + k, ry, 0);
    }

    if (np2 < n) {
        svbool_t pg = svwhilelt_b16(np2, n);
        svfloat16_t hx = svld1_f16(pg, (const __fp16 *)(x + np2));
        svfloat16_t hy = svld1_f16(pg, (const __fp16 *)(y + np2));
        hy = svmad_f16_x(pg, hx, vx, hy);
        svst1_f16(pg, (__fp16 *)(y + np2), hy);
    }
    np = n;
#elif defined(__riscv_v)
    #if defined (__riscv_zvfh)
        const sn_fp16_t s = SN_CPU_FP32_TO_FP16(v);
        const _Float16 scale = *(const _Float16*)(&s);

        // calculate step size
        const int epr = __riscv_vsetvlmax_e16m4();
        const int step = epr * 2;
        int np = (n & ~(step - 1));

        // unroll by 2
        for (int i = 0; i < np; i += step) {
            vfloat16m4_t ax0 = __riscv_vle16_v_f16m4((const _Float16*)x + i, epr);
            vfloat16m4_t ay0 = __riscv_vle16_v_f16m4((const _Float16*)y + i, epr);
            ay0 = __riscv_vfmacc_vf_f16m4(ay0, scale, ax0, epr);
            __riscv_vse16_v_f16m4((_Float16*)y + i, ay0, epr);
            __asm__ __volatile__ ("" ::: "memory");

            vfloat16m4_t ax1 = __riscv_vle16_v_f16m4((const _Float16*)x + i + epr, epr);
            vfloat16m4_t ay1 = __riscv_vle16_v_f16m4((const _Float16*)y + i + epr, epr);
            ay1 = __riscv_vfmacc_vf_f16m4(ay1, scale, ax1, epr);
            __riscv_vse16_v_f16m4((_Float16*)y + i + epr, ay1, epr);
            __asm__ __volatile__ ("" ::: "memory");
        }

        // leftovers
        int vl;
        for (int i = np; i < n; i += vl) {
            vl = __riscv_vsetvl_e16m4(n - i);
            vfloat16m4_t ax0 = __riscv_vle16_v_f16m4((const _Float16*)x + i, vl);
            vfloat16m4_t ay0 = __riscv_vle16_v_f16m4((const _Float16*)y + i, vl);
            ay0 = __riscv_vfmacc_vf_f16m4(ay0, scale, ax0, vl);
            __riscv_vse16_v_f16m4((_Float16*)y + i, ay0, vl);
        }
        np = n;
    #else
        // fall to scalar path
        const int np = 0;
    #endif
#elif defined(SN_SIMD)
    const int np = (n & ~(SN_F16_STEP - 1));

    SN_F16_VEC vx = SN_F16_VEC_SET1(v);

    SN_F16_VEC ax[SN_F16_ARR];
    SN_F16_VEC ay[SN_F16_ARR];

    for (int i = 0; i < np; i += SN_F16_STEP) {
        for (int j = 0; j < SN_F16_ARR; j++) {
            ax[j] = SN_F16_VEC_LOAD(x + i + j*SN_F16_EPR, j);
            ay[j] = SN_F16_VEC_LOAD(y + i + j*SN_F16_EPR, j);
            ay[j] = SN_F16_VEC_FMA(ay[j], ax[j], vx);

            SN_F16_VEC_STORE(y + i + j*SN_F16_EPR, ay, j);
        }
    }
#else
    // scalar path
    const int np = 0;
#endif

    // scalar and leftovers
    for (int i = np; i < n; ++i) {
        y[i] = SN_CPU_FP32_TO_FP16(SN_CPU_FP16_TO_FP32(y[i]) + SN_CPU_FP16_TO_FP32(x[i])*v);
    }
}

// xs and vs are byte strides of x and v
inline static void sn_vec_mad_f32_unroll(const int n, const int xs, const int vs, float * SN_RESTRICT y, const float * SN_RESTRICT xv, const float * SN_RESTRICT vv) {

    const float * SN_RESTRICT x[SN_VEC_MAD_UNROLL];
    const float * SN_RESTRICT v[SN_VEC_MAD_UNROLL];

    for (int i = 0; i < SN_VEC_MAD_UNROLL; ++i) {
        x[i] = (const float *) ((const char *) xv + i*xs);
        v[i] = (const float *) ((const char *) vv + i*vs);
    }

#if defined(SN_SIMD)
    #if defined(__ARM_FEATURE_SVE)
        // scalar Route to scalar implementation       //TODO: Write SVE code
        for (int k = 0; k < SN_VEC_MAD_UNROLL; ++k) {
            for (int i = 0; i < n; ++i) {
                y[i] += x[k][i]*v[k][0];
            }
        }
    #elif defined(__riscv_v)
        for (int i = 0, avl; i < n; i += avl) {
            avl = __riscv_vsetvl_e32m8(n - i);
            vfloat32m8_t ay = __riscv_vle32_v_f32m8(&y[i], avl);
            for (int k = 0; k < SN_VEC_MAD_UNROLL; k++) {
                vfloat32m8_t ax = __riscv_vle32_v_f32m8(&x[k][i], avl);
                ay = __riscv_vfmadd_vf_f32m8(ax, v[k][0], ay, avl);
            }
            __riscv_vse32_v_f32m8(&y[i], ay, avl);
        }
    #else
        const int np = (n & ~(SN_F32_STEP - 1));

        SN_F32_VEC vx[SN_VEC_MAD_UNROLL];

        for (int k = 0; k < SN_VEC_MAD_UNROLL; ++k) {
            vx[k] = SN_F32_VEC_SET1(v[k][0]);
        }

        SN_F32_VEC ax[SN_VEC_MAD_UNROLL][SN_F32_ARR];
        SN_F32_VEC ay[SN_F32_ARR];

        for (int i = 0; i < np; i += SN_F32_STEP) {
            for (int j = 0; j < SN_F32_ARR; j++) {
                ay[j] = SN_F32_VEC_LOAD(y + i + j*SN_F32_EPR);

                for (int k = 0; k < SN_VEC_MAD_UNROLL; ++k) {
                    ax[k][j] = SN_F32_VEC_LOAD(x[k] + i + j*SN_F32_EPR);
                    ay[j] = SN_F32_VEC_FMA(ay[j], ax[k][j], vx[k]);
                }

                SN_F32_VEC_STORE(y + i + j*SN_F32_EPR, ay[j]);
            }
        }

        // leftovers
        for (int k = 0; k < SN_VEC_MAD_UNROLL; ++k) {
            for (int i = np; i < n; ++i) {
                y[i] += x[k][i]*v[k][0];
            }
        }
    #endif
#else
    // scalar
    for (int k = 0; k < SN_VEC_MAD_UNROLL; ++k) {
        for (int i = 0; i < n; ++i) {
            y[i] += x[k][i]*v[k][0];
        }
    }
#endif
}

inline static void sn_vec_mad1_f32(const int n, float * y, const float * x, const float s, const float b) {
#if defined(SN_USE_ACCELERATE)
    vDSP_vsmsa(x, 1, &s, &b, y, 1, n);
#elif defined(SN_SIMD)
    #if defined(__ARM_FEATURE_SVE)
        // scalar ; TODO: Write SVE code
        for (int i = 0; i < n; ++i) {
            y[i] = x[i]*s + b;
        }
    #elif defined(__riscv_v)
        for (int i = 0, avl; i < n; i += avl) {
            avl = __riscv_vsetvl_e32m8(n - i);
            vfloat32m8_t ax = __riscv_vle32_v_f32m8(&x[i], avl);
            vfloat32m8_t vb = __riscv_vfmv_v_f_f32m8(b, avl);
            vfloat32m8_t ny = __riscv_vfmadd_vf_f32m8(ax, s, vb, avl);
            __riscv_vse32_v_f32m8(&y[i], ny, avl);
        }
    #else
        const int np = (n & ~(SN_F32_STEP - 1));

        SN_F32_VEC vs = SN_F32_VEC_SET1(s);
        SN_F32_VEC vb = SN_F32_VEC_SET1(b);

        SN_F32_VEC ay[SN_F32_ARR];

        for (int i = 0; i < np; i += SN_F32_STEP) {
            for (int j = 0; j < SN_F32_ARR; j++) {
                ay[j] = SN_F32_VEC_LOAD(x + i + j*SN_F32_EPR);
                ay[j] = SN_F32_VEC_FMA(vb, ay[j], vs);

                SN_F32_VEC_STORE(y + i + j*SN_F32_EPR, ay[j]);
            }
        }

        // leftovers
        for (int i = np; i < n; ++i) {
            y[i] = x[i]*s + b;
        }
    #endif
#else
    // scalar
    for (int i = 0; i < n; ++i) {
        y[i] = x[i]*s + b;
    }
#endif
}

//inline static void sn_vec_scale_f32(const int n, float * y, const float   v) { for (int i = 0; i < n; ++i) y[i] *= v;          }
inline static void sn_vec_scale_f32(const int n, float * y, const float   v) {
#if defined(SN_USE_ACCELERATE)
    vDSP_vsmul(y, 1, &v, y, 1, n);
#elif defined(SN_SIMD)
    #if defined(__ARM_FEATURE_SVE)
        const int sve_register_length = sn_cpu_get_sve_cnt() * 8;
        const int sn_f32_epr = sve_register_length / 32;//8;//svcntw(); // SVE128:4, SVE256:8, SVE512:16
        const int sn_f32_step = 2 * sn_f32_epr;

        SN_F32_VEC vx = SN_F32_VEC_SET1(v);
        const int np = (n & ~(sn_f32_step - 1));
        svfloat32_t ay1;
        svfloat32_t ay2;
        for (int i = 0; i < np; i += sn_f32_step) {
            ay1 = SN_F32_VEC_LOAD(y + i);
            ay1 = SN_F32_VEC_MUL(ay1, vx);
            SN_F32_VEC_STORE(y + i, ay1);

            ay2 = SN_F32_VEC_LOAD(y + i + 1*sn_f32_epr);
            ay2 = SN_F32_VEC_MUL(ay2, vx);
            SN_F32_VEC_STORE(y + i + 1*sn_f32_epr, ay2);
        }
        // leftovers
        // maximum number of leftover elements will be less that sn_f32_epr. Apply predicated svmad on available elements only
        for (int i = np; i < n; i += sn_f32_epr) {
            svbool_t pg = svwhilelt_b32(i, n);
            ay1 = svld1_f32(pg, y + i);
            ay1 = svmul_f32_m(pg, ay1, vx);
            svst1_f32(pg, y + i, ay1);
        }
    #elif defined(__riscv_v)
        for (int i = 0, avl; i < n; i += avl) {
            avl = __riscv_vsetvl_e32m8(n - i);
            vfloat32m8_t ay = __riscv_vle32_v_f32m8(&y[i], avl);
            vfloat32m8_t ny = __riscv_vfmul_vf_f32m8(ay, v, avl);
            __riscv_vse32_v_f32m8(&y[i], ny, avl);
        }
    #else
        const int np = (n & ~(SN_F32_STEP - 1));

        SN_F32_VEC vx = SN_F32_VEC_SET1(v);

        SN_F32_VEC ay[SN_F32_ARR];

        for (int i = 0; i < np; i += SN_F32_STEP) {
            for (int j = 0; j < SN_F32_ARR; j++) {
                ay[j] = SN_F32_VEC_LOAD(y + i + j*SN_F32_EPR);
                ay[j] = SN_F32_VEC_MUL(ay[j], vx);

                SN_F32_VEC_STORE(y + i + j*SN_F32_EPR, ay[j]);
            }
        }

        // leftovers
        for (int i = np; i < n; ++i) {
            y[i] *= v;
        }
    #endif
#else
    // scalar
    for (int i = 0; i < n; ++i) {
        y[i] *= v;
    }
#endif
}

inline static void sn_vec_scale_f16(const int n, sn_fp16_t * y, const float v) {
#if defined(SN_SIMD) && defined(__ARM_FEATURE_SVE)
    const int sve_register_length = svcntb() * 8;
    const int sn_f16_epr = sve_register_length / 16;
    const int sn_f16_step = 2 * sn_f16_epr;

    SN_F16x_VEC vx =  SN_F16x_VEC_SET1(v);
    int np = (n & ~(sn_f16_step - 1));
    svfloat16_t ay1, ay2;

    for (int i = 0; i < np; i += sn_f16_step) {
        ay1 = SN_F16x_VEC_LOAD(y + i + 0*sn_f16_epr, 0);
        ay1 = SN_F16x_VEC_MUL(ay1, vx);
        SN_F16x_VEC_STORE(y + i + 0*sn_f16_epr, ay1, 0);

        ay2 = SN_F16x_VEC_LOAD(y + i + 1*sn_f16_epr, 1);
        ay2 = SN_F16x_VEC_MUL(ay2, vx);
        SN_F16x_VEC_STORE(y + i + 1*sn_f16_epr, ay2, 1);
    }
    // leftovers
    // maximum number of leftover elements will be less that snF_16x_epr. Apply predicated svmad on available elements only
    if (np < n) {
        svbool_t pg = svwhilelt_b16(np, n);
        svfloat16_t hy = svld1_f16(pg, (__fp16 *)(y + np));
        svfloat16_t out = svmul_f16_m(pg, hy, vx);
        svst1_f16(pg, (__fp16 *)(y + np), out);
    }
    np = n;
#elif defined(__riscv_v)
    #if defined(__riscv_zvfh)
        const sn_fp16_t s = SN_CPU_FP32_TO_FP16(v);
        const _Float16 scale = *(const _Float16*)(&s);

        // calculate step size
        const int epr = __riscv_vsetvlmax_e16m4();
        const int step = epr * 2;
        int np = (n & ~(step - 1));

        // unroll by 2
        for (int i = 0; i < np; i += step) {
            vfloat16m4_t ay0 = __riscv_vle16_v_f16m4((const _Float16*)y + i, epr);
            ay0 = __riscv_vfmul_vf_f16m4(ay0, scale, epr);
            __riscv_vse16_v_f16m4((_Float16*)y + i, ay0, epr);
            __asm__ __volatile__ ("" ::: "memory");

            vfloat16m4_t ay1 = __riscv_vle16_v_f16m4((const _Float16*)y + i + epr, epr);
            ay1 = __riscv_vfmul_vf_f16m4(ay1, scale, epr);
            __riscv_vse16_v_f16m4((_Float16*)y + i + epr, ay1, epr);
            __asm__ __volatile__ ("" ::: "memory");
        }

        // leftovers
        int vl;
        for (int i = np; i < n; i += vl) {
            vl = __riscv_vsetvl_e16m4(n - i);
            vfloat16m4_t ay0 = __riscv_vle16_v_f16m4((const _Float16*)y + i, vl);
            ay0 = __riscv_vfmul_vf_f16m4(ay0, scale, vl);
            __riscv_vse16_v_f16m4((_Float16*)y + i, ay0, vl);
        }
        np = n;
    #else
        // fall to scalar path
        const int np = 0;
    #endif
#elif defined(SN_SIMD)
    const int np = (n & ~(SN_F16_STEP - 1));

    SN_F16_VEC vx = SN_F16_VEC_SET1(v);

    SN_F16_VEC ay[SN_F16_ARR];

    for (int i = 0; i < np; i += SN_F16_STEP) {
        for (int j = 0; j < SN_F16_ARR; j++) {
            ay[j] = SN_F16_VEC_LOAD(y + i + j*SN_F16_EPR, j);
            ay[j] = SN_F16_VEC_MUL(ay[j], vx);

            SN_F16_VEC_STORE(y + i + j*SN_F16_EPR, ay, j);
        }
    }
#else
    // scalar path
    const int np = 0;
#endif
    // scalar and leftovers
    for (int i = np; i < n; ++i) {
        y[i] = SN_CPU_FP32_TO_FP16(SN_CPU_FP16_TO_FP32(y[i])*v);
    }
}

inline static void sn_vec_norm_f32 (const int n, float * s, const float * x) { sn_vec_dot_f32(n, s, 0, x, 0, x, 0, 1); *s = sqrtf(*s);   }
inline static void sn_vec_sqr_f32  (const int n, float * y, const float * x) { for (int i = 0; i < n; ++i) y[i] = x[i]*x[i];   }
inline static void sn_vec_sqr_f16 (const int n, sn_fp16_t * y, const sn_fp16_t * x) {
    for (int i = 0; i < n; ++i) {
        float v = SN_CPU_FP16_TO_FP32(x[i]);
        y[i] = SN_CPU_FP32_TO_FP16(v*v);
    }
}
inline static void sn_vec_sqrt_f32 (const int n, float * y, const float * x) { for (int i = 0; i < n; ++i) y[i] = sqrtf(x[i]); }
inline static void sn_vec_sqrt_f16 (const int n, sn_fp16_t * y, const sn_fp16_t * x) {
    for (int i = 0; i < n; ++i) {
        y[i] = SN_CPU_FP32_TO_FP16(sqrtf(SN_CPU_FP16_TO_FP32(x[i])));
    }
}
inline static void sn_vec_log_f32  (const int n, float * y, const float * x) { for (int i = 0; i < n; ++i) y[i] = logf(x[i]);  }
inline static void sn_vec_log_f16 (const int n, sn_fp16_t * y, const sn_fp16_t * x) {
    for (int i = 0; i < n; ++i) {
        y[i] = SN_CPU_FP32_TO_FP16(logf(SN_CPU_FP16_TO_FP32(x[i])));
    }
}
inline static void sn_vec_sin_f32  (const int n, float * y, const float * x) { for (int i = 0; i < n; ++i) y[i] = sinf(x[i]);  }
inline static void sn_vec_sin_f16 (const int n, sn_fp16_t * y, const sn_fp16_t * x) {
    for (int i = 0; i < n; ++i) {
        y[i] = SN_CPU_FP32_TO_FP16(sinf(SN_CPU_FP16_TO_FP32(x[i])));
    }
}
inline static void sn_vec_cos_f32  (const int n, float * y, const float * x) { for (int i = 0; i < n; ++i) y[i] = cosf(x[i]);  }
inline static void sn_vec_cos_f16 (const int n, sn_fp16_t * y, const sn_fp16_t * x) {
    for (int i = 0; i < n; ++i) {
        y[i] = SN_CPU_FP32_TO_FP16(cosf(SN_CPU_FP16_TO_FP32(x[i])));
    }
}
inline static void sn_vec_abs_f32  (const int n, float * y, const float * x) { for (int i = 0; i < n; ++i) y[i] = fabsf(x[i]); }
inline static void sn_vec_abs_f16 (const int n, sn_fp16_t * y, const sn_fp16_t * x) {
    for (int i = 0; i < n; ++i) {
        y[i] = SN_CPU_FP32_TO_FP16(fabsf(SN_CPU_FP16_TO_FP32(x[i])));
    }
}
inline static void sn_vec_sgn_f32  (const int n, float * y, const float * x) { for (int i = 0; i < n; ++i) y[i] = (x[i] > 0.f) ? 1.f : ((x[i] < 0.f) ? -1.f : 0.f); }
inline static void sn_vec_sgn_f16 (const int n, sn_fp16_t * y, const sn_fp16_t * x) {
    for (int i = 0; i < n; ++i) {
        float v = SN_CPU_FP16_TO_FP32(x[i]);
        y[i] = SN_CPU_FP32_TO_FP16((v > 0.f) ? 1.f : ((v < 0.f) ? -1.f : 0.f));
    }
}
inline static void sn_vec_step_f32 (const int n, float * y, const float * x) { for (int i = 0; i < n; ++i) y[i] = (x[i] > 0.f) ? 1.f : 0.f; }
inline static void sn_vec_step_f16 (const int n, sn_fp16_t * y, const sn_fp16_t * x) {
    for (int i = 0; i < n; ++i) {
        y[i] = SN_CPU_FP32_TO_FP16((SN_CPU_FP16_TO_FP32(x[i]) > 0.f) ? 1.f : 0.f);
    }
}
inline static void sn_vec_tanh_f32 (const int n, float * y, const float * x) { for (int i = 0; i < n; ++i) y[i] = tanhf(x[i]);  }
inline static void sn_vec_tanh_f16 (const int n, sn_fp16_t * y, const sn_fp16_t * x) {
    for (int i = 0; i < n; ++i) {
        y[i] = SN_CPU_FP32_TO_FP16(tanhf(SN_CPU_FP16_TO_FP32(x[i])));
    }
}
inline static void sn_vec_elu_f32  (const int n, float * y, const float * x) { for (int i = 0; i < n; ++i) y[i] = (x[i] > 0.f) ? x[i] : expm1f(x[i]); }
inline static void sn_vec_elu_f16 (const int n, sn_fp16_t * y, const sn_fp16_t * x) {
    for (int i = 0; i < n; ++i) {
        const float v = SN_CPU_FP16_TO_FP32(x[i]);
        y[i] = SN_CPU_FP32_TO_FP16((v > 0.f) ? v : expm1f(v));
    }
}
inline static void sn_vec_relu_f32 (const int n, float * y, const float * x) { for (int i = 0; i < n; ++i) y[i] = (x[i] > 0.f) ? x[i] : 0.f; }
inline static void sn_vec_relu_f16 (const int n, sn_fp16_t * y, const sn_fp16_t * x) {
    for (int i = 0; i < n; ++i) {
        float v = SN_CPU_FP16_TO_FP32(x[i]);
        y[i] = SN_CPU_FP32_TO_FP16((v > 0.f) ? v : 0.f);
    }
}
inline static void sn_vec_leaky_relu_f32 (const int n, float * y, const float * x, const float ns) { for (int i = 0; i < n; ++i) y[i] = ((x[i] > 0.f) ? x[i] : 0.f) + ns * ((x[i] < 0.0f) ? x[i] : 0.f); }
inline static void sn_vec_sigmoid_f32 (const int n, float * y, const float * x) { for (int i = 0; i < n; ++i) y[i] = 1.f / (1.f + expf(-x[i])); }
inline static void sn_vec_sigmoid_f16 (const int n, sn_fp16_t * y, const sn_fp16_t * x) {
    for (int i = 0; i < n; ++i) {
        y[i] = SN_CPU_FP32_TO_FP16(1.f / (1.f + expf(-SN_CPU_FP16_TO_FP32(x[i]))));
    }
}
// TODO: optimize performance
inline static void sn_vec_hardswish_f32 (const int n, float * y, const float * x) { for (int i = 0; i < n; ++i) y[i] = x[i] * fminf(1.0f, fmaxf(0.0f, (x[i] + 3.0f) / 6.0f)); }
inline static void sn_vec_hardswish_f16 (const int n, sn_fp16_t * y, const sn_fp16_t * x) {
    for (int i = 0; i < n; ++i) {
        float v = SN_CPU_FP16_TO_FP32(x[i]);
        y[i] = SN_CPU_FP32_TO_FP16(v * fminf(1.0f, fmaxf(0.0f, (v + 3.0f) / 6.0f)));
    }
}
inline static void sn_vec_hardsigmoid_f32 (const int n, float * y, const float * x) { for (int i = 0; i < n; ++i) y[i] = fminf(1.0f, fmaxf(0.0f, (x[i] + 3.0f) / 6.0f)); }
inline static void sn_vec_hardsigmoid_f16 (const int n, sn_fp16_t * y, const sn_fp16_t * x) {
    for (int i = 0; i < n; ++i) {
        y[i] = SN_CPU_FP32_TO_FP16(fminf(1.0f, fmaxf(0.0f, (SN_CPU_FP16_TO_FP32(x[i]) + 3.0f) / 6.0f)));
    }
}
inline static void sn_vec_exp_f32 (const int n, float * y, const float * x) { for (int i = 0; i < n; ++i) y[i] = expf(x[i]); }
inline static void sn_vec_exp_f16 (const int n, sn_fp16_t * y, const sn_fp16_t * x) {
    for (int i = 0; i < n; ++i) {
        y[i] = SN_CPU_FP32_TO_FP16(expf(SN_CPU_FP16_TO_FP32(x[i])));
    }
}

static const float GELU_COEF_A     = 0.044715f;
static const float GELU_QUICK_COEF = -1.702f;
static const float SQRT_2_OVER_PI  = 0.79788456080286535587989211986876f;
static const float SQRT_2_INV      = 0.70710678118654752440084436210484f;

inline static float sn_gelu_f32(float x) {
    return 0.5f*x*(1.0f + tanhf(SQRT_2_OVER_PI*x*(1.0f + GELU_COEF_A*x*x)));
}

inline static void sn_vec_gelu_f16(const int n, sn_fp16_t * y, const sn_fp16_t * x) {
    const uint16_t * i16 = (const uint16_t *) x;
    for (int i = 0; i < n; ++i) {
        y[i] = sn_table_gelu_f16[i16[i]];
    }
}

inline static void sn_vec_gelu_bf16(const int n, sn_bf16_t * y, const sn_bf16_t * x) {
    for (int i = 0; i < n; ++i) {
        y[i] = SN_FP32_TO_BF16(sn_gelu_f32(SN_BF16_TO_FP32(x[i])));
    }
}

inline static void sn_vec_gelu_erf_f16(const int n, sn_fp16_t * y, const sn_fp16_t * x) {
    for (int i = 0; i < n; ++i) {
        float xi = SN_CPU_FP16_TO_FP32(x[i]);
        float res = 0.5f*xi*(1.0f + erff(xi*SQRT_2_INV));
        y[i] = SN_CPU_FP32_TO_FP16(res);
    }
}

inline static void sn_vec_gelu_erf_bf16(const int n, sn_bf16_t * y, const sn_bf16_t * x) {
    for (int i = 0; i < n; ++i) {
        float xi = SN_BF16_TO_FP32(x[i]);
        y[i] = SN_FP32_TO_BF16(0.5f*xi*(1.0f + erff(xi*SQRT_2_INV)));
    }
}

#ifdef SN_GELU_FP16
inline static void sn_vec_gelu_f32(const int n, float * y, const float * x) {
    uint16_t t;
    for (int i = 0; i < n; ++i) {
        if (x[i] <= -10.0f) {
            y[i] = 0.0f;
        } else if (x[i] >= 10.0f) {
            y[i] = x[i];
        } else {
            sn_fp16_t fp16 = SN_CPU_FP32_TO_FP16(x[i]);
            memcpy(&t, &fp16, sizeof(uint16_t));
            y[i] = SN_CPU_FP16_TO_FP32(sn_table_gelu_f16[t]);
        }
    }
}
#else
inline static void sn_vec_gelu_f32(const int n, float * y, const float * x) {
    for (int i = 0; i < n; ++i) {
        y[i] = sn_gelu_f32(x[i]);
    }
}
#endif

inline static void sn_vec_gelu_erf_f32(const int n, float * y, const float * x) {
    for (int i = 0; i < n; ++i) {
        float xi = x[i];
        y[i] = 0.5f*xi*(1.0f + erff(xi*SQRT_2_INV));
    }
}

inline static float sn_gelu_quick_f32(float x) {
    return x*(1.0f/(1.0f+expf(GELU_QUICK_COEF*x)));
}

inline static void sn_vec_gelu_quick_f16(const int n, sn_fp16_t * y, const sn_fp16_t * x) {
    const uint16_t * i16 = (const uint16_t *) x;
    for (int i = 0; i < n; ++i) {
        y[i] = sn_table_gelu_quick_f16[i16[i]];
    }
}

inline static void sn_vec_gelu_quick_bf16(const int n, sn_bf16_t * y, const sn_bf16_t * x) {
    for (int i = 0; i < n; ++i) {
        y[i] = SN_FP32_TO_BF16(sn_gelu_quick_f32(SN_BF16_TO_FP32(x[i])));
    }
}

#ifdef SN_GELU_QUICK_FP16
inline static void sn_vec_gelu_quick_f32(const int n, float * y, const float * x) {
    uint16_t t;
    for (int i = 0; i < n; ++i) {
        sn_fp16_t fp16 = SN_CPU_FP32_TO_FP16(x[i]);
        memcpy(&t, &fp16, sizeof(uint16_t));
        y[i] = SN_CPU_FP16_TO_FP32(sn_table_gelu_quick_f16[t]);
    }
}
#else
void sn_vec_gelu_quick_f32(const int n, float * y, const float * x);
#endif

// Sigmoid Linear Unit (SiLU) function
inline static float sn_silu_f32(float x) {
    return x/(1.0f + expf(-x));
}
inline static sn_fp16_t sn_silu_f16(sn_fp16_t x) {
    float v = SN_CPU_FP16_TO_FP32(x);
    return SN_CPU_FP32_TO_FP16(v/(1.0f + expf(-v)));
}

#if __FINITE_MATH_ONLY__
#error "some routines in sn.c require non-finite math arithmetics -- pass -fno-finite-math-only to the compiler to fix"
#endif

/* 该 exp 的 SVE 实现按 OpenVINO 的 scaled_attn 内核改写（Apache-2.0）。 */
#if defined(__ARM_FEATURE_SVE) && defined(__aarch64__)
    inline static svfloat32_t exp_ps_sve(svbool_t pg, svfloat32_t src) {
        // Constants
        const svfloat32_t log2_e = svdup_n_f32(1.4426950409f);
        const svfloat32_t ln2 = svdup_n_f32(0.6931473921f);
        const svfloat32_t half_ln2_sq = svdup_n_f32(0.2413862043f);
        const svuint32_t not_mask17 = svdup_n_u32(~((1u << 17) - 1));
        const svfloat32_t one = svdup_n_f32(1.0f);
        const svfloat32_t inactive1 = svdup_n_f32(0.0f);
        const svint32_t inactive2 = svdup_n_s32(0);

        // Algorithm starts here
        svfloat32_t t0 = svmul_f32_m(pg, src, log2_e);  // y = x * log2(e)
        svfloat32_t t1 = svrintm_f32_m(inactive1, pg, t0);         // rount to int (float)
        svint32_t t2 = svcvt_s32_f32_m(inactive2, pg, t1);         // n

        t1 = svsub_f32_m(pg, t0, t1);   // a = y - floor(y)
        t1 = svadd_f32_m(pg, t1, one);  // b = a + 1

        svuint32_t t3 = svlsr_n_u32_m(pg, svreinterpret_u32_f32(t1), 17);  // v = b >> 17 (u32)
        svfloat32_t t4 = svexpa_f32(t3);                                   // c = fexpa(v)
        t4 = svscale_f32_m(pg, t4, t2);                                    // fexpa(v) * 2^(n)

        // and_(t2.d, t1.d, not_mask17.d)
        svfloat32_t t5 = svreinterpret_f32_u32(svand_u32_m(pg, svreinterpret_u32_f32(t1), not_mask17));
        t5 = svsub_f32_m(pg, t1, t5);                // z
        t0 = svmla_f32_m(pg, ln2, t5, half_ln2_sq);  // ln2 + half_ln2_sq * z
        t0 = svmla_f32_m(pg, one, t5, t0);           // 1 + (ln2 * z) + (half_ln2_sq * z * z)
        t0 = svmul_f32_m(pg, t0, t4);                // Final result

        return t0;
    }
#endif

#if defined(__ARM_FEATURE_SVE) && defined(__aarch64__)

inline static svfloat32_t sn_v_expf(svbool_t pg, svfloat32_t x) {
    const svfloat32_t r = svdup_n_f32_x(pg, 0x1.8p23f);
    const svfloat32_t z = svmla_n_f32_x(pg, r, x, 0x1.715476p+0f);
    const svfloat32_t n = svsub_f32_x(pg, z, r);
    const svfloat32_t b = svmls_n_f32_x(pg, svmls_n_f32_x(pg, x, n, 0x1.62e4p-1f), n, 0x1.7f7d1cp-20f);
    const svuint32_t e = svlsl_n_u32_x(pg, svreinterpret_u32_f32(z), 23);
    const svfloat32_t k = svreinterpret_f32_u32(svadd_u32_x(pg, e, svreinterpret_u32_f32(svdup_n_f32_x(pg, 1))));
    const svbool_t c = svacgt_n_f32(pg, n, 126);
    const svfloat32_t u = svmul_f32_x(pg, b, b);
    const svfloat32_t j = svmla_f32_x(pg,
        svmul_n_f32_x(pg, b, 0x1.ffffecp-1f),
        svmla_f32_x(pg, svmla_f32_x(pg, svdup_n_f32_x(pg, 0x1.fffdb6p-2f), svdup_n_f32_x(pg, 0x1.555e66p-3f), b),
                        svmla_f32_x(pg, svdup_n_f32_x(pg, 0x1.573e2ep-5f), svdup_n_f32_x(pg, 0x1.0e4020p-7f), b), u), u);
    const svuint32_t d = svdup_n_u32_z(svcmple_n_f32(pg, n, 0.0), 0x82000000);
    const svfloat32_t s1 = svreinterpret_f32_u32(svadd_n_u32_x(pg, d, 0x7f000000));
    const svfloat32_t s2 = svreinterpret_f32_u32(svsub_u32_x(pg, e, d));
    return svsel_f32(svacgt_f32(pg, n, svdup_n_f32_x(pg, 192)), svmul_f32_x(pg, s1, s1),
                     svsel_f32(c, svmul_f32_x(pg, svmla_f32_x(pg, s2, s2, j), s1), svmla_f32_x(pg, k, k, j)));
}

// computes silu x/(1+exp(-x)) in single precision vector
inline static svfloat32_t sn_v_silu(svbool_t pg, svfloat32_t x) {
    const svfloat32_t one = svdup_n_f32_x(pg, 1.0f);
    const svfloat32_t zero = svdup_n_f32_x(pg, 0.0f);
    const svfloat32_t neg_x = svsub_f32_x(pg, zero, x);
    const svfloat32_t exp_neg_x = sn_v_expf(pg, neg_x);
    const svfloat32_t one_plus_exp_neg_x = svadd_f32_x(pg, one, exp_neg_x);
    return svdiv_f32_x(pg, x, one_plus_exp_neg_x);
}

// gelu_quick(x) = x / (1 + exp(-1.702 x)); x stays the numerator so it cannot overflow
inline static svfloat32_t sn_v_gelu_quick(svbool_t pg, svfloat32_t x) {
    const svfloat32_t one = svdup_n_f32_x(pg, 1.0f);
    const svfloat32_t exp_cx = sn_v_expf(pg, svmul_n_f32_x(pg, x, GELU_QUICK_COEF));
    return svdiv_f32_x(pg, x, svadd_f32_x(pg, one, exp_cx));
}

#elif defined(__ARM_NEON) && defined(__aarch64__)

// adapted from arm limited optimized routine
// the maximum error is 1.45358 plus 0.5 ulps
// numbers above 88.38 will flush to infinity
// numbers beneath -103.97 will flush to zero
inline static float32x4_t sn_v_expf(float32x4_t x) {
    const float32x4_t r = vdupq_n_f32(0x1.8p23f);
    const float32x4_t z = vfmaq_f32(r, x, vdupq_n_f32(0x1.715476p+0f));
    const float32x4_t n = vsubq_f32(z, r);
    const float32x4_t b = vfmsq_f32(vfmsq_f32(x, n, vdupq_n_f32(0x1.62e4p-1f)), n,
                                    vdupq_n_f32(0x1.7f7d1cp-20f));
    const uint32x4_t e = vshlq_n_u32(vreinterpretq_u32_f32(z), 23);
    const float32x4_t k = vreinterpretq_f32_u32(vaddq_u32(e, vreinterpretq_u32_f32(vdupq_n_f32(1))));
    const uint32x4_t c = vcagtq_f32(n, vdupq_n_f32(126));
    const float32x4_t u = vmulq_f32(b, b);
    const float32x4_t j = vfmaq_f32(
        vmulq_f32(vdupq_n_f32(0x1.ffffecp-1f), b),
        vfmaq_f32(vfmaq_f32(vdupq_n_f32(0x1.fffdb6p-2f), vdupq_n_f32(0x1.555e66p-3f), b),
                  vfmaq_f32(vdupq_n_f32(0x1.573e2ep-5f), vdupq_n_f32(0x1.0e4020p-7f), b), u), u);
    if (!vpaddd_u64(vreinterpretq_u64_u32(c)))
        return vfmaq_f32(k, j, k);
    const uint32x4_t d = vandq_u32(vclezq_f32(n), vdupq_n_u32(0x82000000));
    const float32x4_t s1 = vreinterpretq_f32_u32(vaddq_u32(d, vdupq_n_u32(0x7f000000)));
    const float32x4_t s2 = vreinterpretq_f32_u32(vsubq_u32(e, d));
    return vbslq_f32(vcagtq_f32(n, vdupq_n_f32(192)), vmulq_f32(s1, s1),
                     vbslq_f32(c, vmulq_f32(vfmaq_f32(s2, s2, j), s1), vfmaq_f32(k, k, j)));
}

// computes silu x/(1+exp(-x)) in single precision vector
inline static float32x4_t sn_v_silu(float32x4_t x) {
    const float32x4_t one = vdupq_n_f32(1.0f);
    const float32x4_t zero = vdupq_n_f32(0.0f);
    const float32x4_t neg_x = vsubq_f32(zero, x);
    const float32x4_t exp_neg_x = sn_v_expf(neg_x);
    const float32x4_t one_plus_exp_neg_x = vaddq_f32(one, exp_neg_x);
    return vdivq_f32(x, one_plus_exp_neg_x);
}

// gelu_quick(x) = x / (1 + exp(-1.702 x)); x stays the numerator so it cannot overflow
inline static float32x4_t sn_v_gelu_quick(float32x4_t x) {
    const float32x4_t one = vdupq_n_f32(1.0f);
    const float32x4_t exp_cx = sn_v_expf(vmulq_n_f32(x, GELU_QUICK_COEF));
    return vdivq_f32(x, vaddq_f32(one, exp_cx));
}

#elif defined(__AVX512F__) && defined(__AVX512DQ__)

// adapted from arm limited optimized routine
// the maximum error is 1.45358 plus 0.5 ulps
// numbers above 88.38 will flush to infinity
// numbers beneath -103.97 will flush to zero
inline static __m512 sn_v_expf(__m512 x) {
  const __m512 r = _mm512_set1_ps(0x1.8p23f);
  const __m512 z = _mm512_fmadd_ps(x, _mm512_set1_ps(0x1.715476p+0f), r);
  const __m512 n = _mm512_sub_ps(z, r);
  const __m512 b =
      _mm512_fnmadd_ps(n, _mm512_set1_ps(0x1.7f7d1cp-20f),
                       _mm512_fnmadd_ps(n, _mm512_set1_ps(0x1.62e4p-1f), x));
  const __mmask16 d =
      _mm512_cmp_ps_mask(_mm512_abs_ps(n), _mm512_set1_ps(192), _CMP_GT_OQ);
  const __m512 u = _mm512_mul_ps(b, b);
  const __m512 j = _mm512_fmadd_ps(
      _mm512_fmadd_ps(_mm512_fmadd_ps(_mm512_set1_ps(0x1.0e4020p-7f), b,
                                      _mm512_set1_ps(0x1.573e2ep-5f)),
                      u,
                      _mm512_fmadd_ps(_mm512_set1_ps(0x1.555e66p-3f), b,
                                      _mm512_set1_ps(0x1.fffdb6p-2f))),
      u,
      _mm512_fmadd_ps(_mm512_set1_ps(0x1.ffffecp-1f), b, _mm512_set1_ps(1.0F)));
  const __m512 res = _mm512_scalef_ps(j, n);
  if (_mm512_kortestz(d, d))
    return res;
  const __m512 zero = _mm512_setzero_ps();
  const __m512 alt = _mm512_mask_blend_ps(
      _mm512_cmp_ps_mask(n, zero, _CMP_LE_OQ), _mm512_set1_ps(INFINITY), zero);
  return _mm512_mask_blend_ps(d, res, alt);
}

// computes silu x/(1+exp(-x)) in single precision vector
inline static __m512 sn_v_silu(__m512 x) {
    const __m512 one = _mm512_set1_ps(1);
    const __m512 zero = _mm512_setzero_ps();
    const __m512 neg_x = _mm512_sub_ps(zero, x);
    const __m512 exp_neg_x = sn_v_expf(neg_x);
    const __m512 one_plus_exp_neg_x = _mm512_add_ps(one, exp_neg_x);
    return _mm512_div_ps(x, one_plus_exp_neg_x);
}

// gelu_quick(x) = x / (1 + exp(-1.702 x)); x stays the numerator so it cannot overflow
inline static __m512 sn_v_gelu_quick(__m512 x) {
    const __m512 one = _mm512_set1_ps(1);
    const __m512 exp_cx = sn_v_expf(_mm512_mul_ps(x, _mm512_set1_ps(GELU_QUICK_COEF)));
    return _mm512_div_ps(x, _mm512_add_ps(one, exp_cx));
}

#elif defined(__AVX2__) && defined(__FMA__)

// adapted from arm limited optimized routine
// the maximum error is 1.45358 plus 0.5 ulps
// numbers above 88.38 will flush to infinity
// numbers beneath -103.97 will flush to zero
inline static __m256 sn_v_expf(__m256 x) {
  const __m256 r = _mm256_set1_ps(0x1.8p23f);
  const __m256 z = _mm256_fmadd_ps(x, _mm256_set1_ps(0x1.715476p+0f), r);
  const __m256 n = _mm256_sub_ps(z, r);
  const __m256 b = _mm256_fnmadd_ps(n, _mm256_set1_ps(0x1.7f7d1cp-20f),
                                    _mm256_fnmadd_ps(n, _mm256_set1_ps(0x1.62e4p-1f), x));
  const __m256i e = _mm256_slli_epi32(_mm256_castps_si256(z), 23);
  const __m256 k = _mm256_castsi256_ps(
      _mm256_add_epi32(e, _mm256_castps_si256(_mm256_set1_ps(1))));
  const __m256i c = _mm256_castps_si256(
      _mm256_cmp_ps(_mm256_andnot_ps(_mm256_set1_ps(-0.f), n),
                    _mm256_set1_ps(126), _CMP_GT_OQ));
  const __m256 u = _mm256_mul_ps(b, b);
  const __m256 j = _mm256_fmadd_ps(_mm256_fmadd_ps(_mm256_fmadd_ps(_mm256_set1_ps(0x1.0e4020p-7f), b,
                                                                   _mm256_set1_ps(0x1.573e2ep-5f)), u,
                                                   _mm256_fmadd_ps(_mm256_set1_ps(0x1.555e66p-3f), b,
                                                                   _mm256_set1_ps(0x1.fffdb6p-2f))),
                                   u, _mm256_mul_ps(_mm256_set1_ps(0x1.ffffecp-1f), b));
  if (!_mm256_movemask_ps(_mm256_castsi256_ps(c)))
    return _mm256_fmadd_ps(j, k, k);
  const __m256i g = _mm256_and_si256(
      _mm256_castps_si256(_mm256_cmp_ps(n, _mm256_setzero_ps(), _CMP_LE_OQ)),
      _mm256_set1_epi32(0x82000000u));
  const __m256 s1 =
      _mm256_castsi256_ps(_mm256_add_epi32(g, _mm256_set1_epi32(0x7f000000u)));
  const __m256 s2 = _mm256_castsi256_ps(_mm256_sub_epi32(e, g));
  const __m256i d = _mm256_castps_si256(
      _mm256_cmp_ps(_mm256_andnot_ps(_mm256_set1_ps(-0.f), n),
                    _mm256_set1_ps(192), _CMP_GT_OQ));
  return _mm256_or_ps(
      _mm256_and_ps(_mm256_castsi256_ps(d), _mm256_mul_ps(s1, s1)),
      _mm256_andnot_ps(
          _mm256_castsi256_ps(d),
          _mm256_or_ps(
              _mm256_and_ps(_mm256_castsi256_ps(c),
                            _mm256_mul_ps(_mm256_fmadd_ps(s2, j, s2), s1)),
              _mm256_andnot_ps(_mm256_castsi256_ps(c), _mm256_fmadd_ps(k, j, k)))));
}

// computes silu x/(1+exp(-x)) in single precision vector
inline static __m256 sn_v_silu(__m256 x) {
    const __m256 one = _mm256_set1_ps(1);
    const __m256 zero = _mm256_setzero_ps();
    const __m256 neg_x = _mm256_sub_ps(zero, x);
    const __m256 exp_neg_x = sn_v_expf(neg_x);
    const __m256 one_plus_exp_neg_x = _mm256_add_ps(one, exp_neg_x);
    return _mm256_div_ps(x, one_plus_exp_neg_x);
}

// gelu_quick(x) = x / (1 + exp(-1.702 x)); x stays the numerator so it cannot overflow
inline static __m256 sn_v_gelu_quick(__m256 x) {
    const __m256 one = _mm256_set1_ps(1);
    const __m256 exp_cx = sn_v_expf(_mm256_mul_ps(x, _mm256_set1_ps(GELU_QUICK_COEF)));
    return _mm256_div_ps(x, _mm256_add_ps(one, exp_cx));
}

#elif defined(__SSE2__) // __AVX2__ / __ARM_NEON

#if defined(__FMA__)
#define MADD128(x, y, z) _mm_fmadd_ps(x, y, z)
#define NMADD128(x, y, z) _mm_fnmadd_ps(x, y, z)
#else
#define MADD128(x, y, z) _mm_add_ps(_mm_mul_ps(x, y), z)
#define NMADD128(x, y, z) _mm_sub_ps(z, _mm_mul_ps(x, y))
#endif

// adapted from arm limited optimized routine
// the maximum error is 1.45358 plus 0.5 ulps
// numbers above 88.38 will flush to infinity
// numbers beneath -103.97 will flush to zero
inline static __m128 sn_v_expf(__m128 x) {
    const __m128 r = _mm_set1_ps(0x1.8p23f);
    const __m128 z = MADD128(x, _mm_set1_ps(0x1.715476p+0f), r);
    const __m128 n = _mm_sub_ps(z, r);
    const __m128 b =
        NMADD128(n, _mm_set1_ps(0x1.7f7d1cp-20f), NMADD128(n, _mm_set1_ps(0x1.62e4p-1f), x));
    const __m128i e = _mm_slli_epi32(_mm_castps_si128(z), 23);
    const __m128 k = _mm_castsi128_ps(_mm_add_epi32(e, _mm_castps_si128(_mm_set1_ps(1))));
    const __m128i c =
        _mm_castps_si128(_mm_cmpgt_ps(_mm_andnot_ps(_mm_set1_ps(-0.f), n), _mm_set1_ps(126)));
    const __m128 u = _mm_mul_ps(b, b);
    const __m128 j =
        MADD128(MADD128(MADD128(_mm_set1_ps(0x1.0e4020p-7f), b, _mm_set1_ps(0x1.573e2ep-5f)), u,
                        MADD128(_mm_set1_ps(0x1.555e66p-3f), b, _mm_set1_ps(0x1.fffdb6p-2f))),
                u, _mm_mul_ps(_mm_set1_ps(0x1.ffffecp-1f), b));
    if (!_mm_movemask_epi8(c))
        return MADD128(j, k, k);
    const __m128i g = _mm_and_si128(_mm_castps_si128(_mm_cmple_ps(n, _mm_setzero_ps())),
                                    _mm_set1_epi32(0x82000000u));
    const __m128 s1 = _mm_castsi128_ps(_mm_add_epi32(g, _mm_set1_epi32(0x7f000000u)));
    const __m128 s2 = _mm_castsi128_ps(_mm_sub_epi32(e, g));
    const __m128i d =
        _mm_castps_si128(_mm_cmpgt_ps(_mm_andnot_ps(_mm_set1_ps(-0.f), n), _mm_set1_ps(192)));
    return _mm_or_ps(
        _mm_and_ps(_mm_castsi128_ps(d), _mm_mul_ps(s1, s1)),
        _mm_andnot_ps(_mm_castsi128_ps(d),
                      _mm_or_ps(_mm_and_ps(_mm_castsi128_ps(c), _mm_mul_ps(MADD128(s2, j, s2), s1)),
                                _mm_andnot_ps(_mm_castsi128_ps(c), MADD128(k, j, k)))));
}

// computes silu x/(1+exp(-x)) in single precision vector
inline static __m128 sn_v_silu(__m128 x) {
    const __m128 one = _mm_set1_ps(1);
    const __m128 zero = _mm_setzero_ps();
    const __m128 neg_x = _mm_sub_ps(zero, x);
    const __m128 exp_neg_x = sn_v_expf(neg_x);
    const __m128 one_plus_exp_neg_x = _mm_add_ps(one, exp_neg_x);
    return _mm_div_ps(x, one_plus_exp_neg_x);
}

// gelu_quick(x) = x / (1 + exp(-1.702 x)); x stays the numerator so it cannot overflow
inline static __m128 sn_v_gelu_quick(__m128 x) {
    const __m128 one = _mm_set1_ps(1);
    const __m128 exp_cx = sn_v_expf(_mm_mul_ps(x, _mm_set1_ps(GELU_QUICK_COEF)));
    return _mm_div_ps(x, _mm_add_ps(one, exp_cx));
}

#elif defined(__VXE__) || defined(__VXE2__)

// adapted from arm limited optimized routine
// the maximum error is 1.45358 plus 0.5 ulps
// numbers above 88.38 will flush to infinity
// numbers beneath -103.97 will flush to zero
inline static float32x4_t sn_v_expf(float32x4_t v_x) {
    const float32x4_t v_r = vec_splats(0x1.8p23f);
    const float32x4_t v_z = vec_madd(v_x, vec_splats(0x1.715476p+0f), v_r);
    const float32x4_t v_n = vec_sub(v_z, v_r);
    const float32x4_t v_b = vec_nmsub(v_n, vec_splats(0x1.7f7d1cp-20f),
                                      vec_nmsub(v_n, vec_splats(0x1.62e4p-1f), v_x));
    const uint32x4_t  v_e = vec_sl((uint32x4_t)v_z, 23);
    const float32x4_t v_k = (float32x4_t)vec_add(v_e, (uint32x4_t)vec_splats(1.0f));
    const uint32x4_t  v_c = (uint32x4_t)vec_cmpgt(vec_abs(v_n), vec_splats(126.0f));
    const float32x4_t v_u = vec_mul(v_b, v_b);
    const float32x4_t v_j = vec_madd(
        vec_madd(vec_madd(vec_splats(0x1.0e4020p-7f), v_b, vec_splats(0x1.573e2ep-5f)), v_u,
                 vec_madd(vec_splats(0x1.555e66p-3f), v_b, vec_splats(0x1.fffdb6p-2f))),
        v_u, vec_mul(vec_splats(0x1.ffffecp-1f), v_b));
    if (vec_all_eq(v_c, vec_splats(UINT32_C(0)))) {
        return vec_madd(v_j, v_k, v_k);
    }
    const uint32x4_t  v_d  = vec_and((uint32x4_t)vec_cmple(v_n, vec_splats(0.0f)), vec_splats(UINT32_C(0x82000000)));
    const float32x4_t v_s1 = (float32x4_t)vec_add(v_d, vec_splats(UINT32_C(0x7f000000)));
    const float32x4_t v_s2 = (float32x4_t)vec_sub(v_e, v_d);
    return vec_sel(vec_sel(vec_madd(v_k, v_j, v_k), vec_mul(vec_madd(v_s2, v_j, v_s2), v_s1), v_c),
                   vec_mul(v_s1, v_s1), (uint32x4_t)vec_cmpgt(vec_abs(v_n), vec_splats(192.0f)));
}

// computes silu x/(1+exp(-x)) in single precision vector
inline static float32x4_t sn_v_silu(float32x4_t v_x) {
    const float32x4_t v_one = vec_splats(1.0f);
    const float32x4_t v_zero = vec_splats(0.0f);
    const float32x4_t v_neg_x = vec_sub(v_zero, v_x);
    const float32x4_t v_exp_neg_x = sn_v_expf(v_neg_x);
    const float32x4_t v_one_plus_exp_neg_x = vec_add(v_one, v_exp_neg_x);
    return vec_div(v_x, v_one_plus_exp_neg_x);
}

// gelu_quick(x) = x / (1 + exp(-1.702 x)); x stays the numerator so it cannot overflow
inline static float32x4_t sn_v_gelu_quick(float32x4_t x) {
    const float32x4_t one = vec_splats(1.0f);
    const float32x4_t exp_cx = sn_v_expf(vec_mul(x, vec_splats(GELU_QUICK_COEF)));
    return vec_div(x, vec_add(one, exp_cx));
}

#elif defined(__riscv_v)

// adapted from arm limited optimized routine
// the maximum error is 1.45358 plus 0.5 ulps
// numbers above 88.38 will flush to infinity
// numbers beneath -103.97 will flush to zero
inline static vfloat32m2_t sn_v_expf_m2(vfloat32m2_t x, int vl) {
    const vfloat32m2_t r = __riscv_vfmv_v_f_f32m2(0x1.8p23f, vl);
#ifdef __riscv_xtheadvector
    // workaround for compiler bug (gcc 14.3.0: Error: unrecognized opcode `th.vmv1r.v v2,v4')
    vfloat32m2_t z = __riscv_vfadd_vf_f32m2(r, 0.0f, vl);
    z = __riscv_vfmacc_vf_f32m2(z, 0x1.715476p+0f, x, vl);
#else
    const vfloat32m2_t z = __riscv_vfmacc_vf_f32m2(r, 0x1.715476p+0f, x, vl);
#endif
    const vfloat32m2_t n = __riscv_vfsub_vv_f32m2(z, r, vl);
    const vfloat32m2_t b = __riscv_vfnmsac_vf_f32m2(__riscv_vfnmsac_vf_f32m2(x, 0x1.62e4p-1f, n, vl),
                                                    0x1.7f7d1cp-20f, n, vl);
    const vuint32m2_t e = __riscv_vsll_vx_u32m2(__riscv_vreinterpret_v_f32m2_u32m2(z), 23, vl);
    const vfloat32m2_t k = __riscv_vreinterpret_v_u32m2_f32m2(__riscv_vadd_vx_u32m2(e, 0x3f800000, vl)); // 1.0f
    const vbool16_t c = __riscv_vmfgt_vf_f32m2_b16(__riscv_vfabs_v_f32m2(n, vl), 126.0f, vl);
    const vfloat32m2_t u = __riscv_vfmul_vv_f32m2(b, b, vl);
    const vfloat32m2_t j = __riscv_vfmacc_vv_f32m2(
        __riscv_vfmul_vf_f32m2(b, 0x1.ffffecp-1f, vl),
        __riscv_vfmacc_vv_f32m2(
            __riscv_vfmacc_vf_f32m2(__riscv_vfmv_v_f_f32m2(0x1.fffdb6p-2f, vl), 0x1.555e66p-3f, b, vl),
            __riscv_vfmacc_vf_f32m2(__riscv_vfmv_v_f_f32m2(0x1.573e2ep-5f, vl), 0x1.0e4020p-7f, b, vl),
            u, vl), u, vl);
    if (!__riscv_vcpop_m_b16(c, vl))
        return __riscv_vfmacc_vv_f32m2(k, j, k, vl);
    const vbool16_t  dm = __riscv_vmfle_vf_f32m2_b16(n, 0.0f, vl);
    const vuint32m2_t d = __riscv_vmerge_vxm_u32m2(__riscv_vmv_v_x_u32m2(0, vl), 0x82000000, dm, vl);
    const vfloat32m2_t s1 = __riscv_vreinterpret_v_u32m2_f32m2(__riscv_vadd_vx_u32m2(d, 0x7f000000, vl));
    const vfloat32m2_t s2 = __riscv_vreinterpret_v_u32m2_f32m2(__riscv_vsub_vv_u32m2(e, d, vl));
    const vfloat32m2_t r1 = __riscv_vmerge_vvm_f32m2(
        __riscv_vfmacc_vv_f32m2(k, k, j, vl),
        __riscv_vfmul_vv_f32m2(__riscv_vfmacc_vv_f32m2(s2, s2, j, vl), s1, vl),
        c, vl);
    return __riscv_vmerge_vvm_f32m2(
        r1, __riscv_vfmul_vv_f32m2(s1, s1, vl),
        __riscv_vmfgt_vf_f32m2_b16(__riscv_vfabs_v_f32m2(n, vl), 192.0f, vl),
        vl);
}

// computes silu x/(1+exp(-x)) in single precision vector
inline static vfloat32m2_t sn_v_silu_m2(vfloat32m2_t x, int vl) {
    const vfloat32m2_t neg_x = __riscv_vfneg_v_f32m2(x, vl);
    const vfloat32m2_t exp_neg_x = sn_v_expf_m2(neg_x, vl);
    const vfloat32m2_t one_plus_exp_neg_x = __riscv_vfadd_vf_f32m2(exp_neg_x, 1.0f, vl);
    return __riscv_vfdiv_vv_f32m2(x, one_plus_exp_neg_x, vl);
}

// gelu_quick(x) = x / (1 + exp(-1.702 x)); x stays the numerator so it cannot overflow
inline static vfloat32m2_t sn_v_gelu_quick_m2(vfloat32m2_t x, int vl) {
    const vfloat32m2_t exp_cx = sn_v_expf_m2(__riscv_vfmul_vf_f32m2(x, GELU_QUICK_COEF, vl), vl);
    return __riscv_vfdiv_vv_f32m2(x, __riscv_vfadd_vf_f32m2(exp_cx, 1.0f, vl), vl);
}

#endif // __ARM_NEON / __AVX2__ / __SSE2__ / __VXE__ / __riscv_v

inline static void sn_vec_silu_f16(const int n, sn_fp16_t * y, const sn_fp16_t * x) {
    for (int i = 0; i < n; ++i) {
        y[i] = sn_silu_f16(x[i]);
    }
}

inline static void sn_vec_silu_bf16(const int n, sn_bf16_t * y, const sn_bf16_t * x) {
    for (int i = 0; i < n; ++i) {
        y[i] = SN_FP32_TO_BF16(sn_silu_f32(SN_BF16_TO_FP32(x[i])));
    }
}

inline static float sn_silu_backward_f32(float x, float dy) {
    const float s = 1.0f/(1.0f + expf(-x));
    return dy*s*(1.0f + x*(1.0f - s));
}

inline static sn_fp16_t sn_silu_backward_f16(sn_fp16_t x, sn_fp16_t dy) {
    const float v = SN_CPU_FP16_TO_FP32(x);
    const float s = 1.0f/(1.0f + expf(-v));
    return SN_CPU_FP32_TO_FP16(SN_CPU_FP16_TO_FP32(dy)*s*(1.0f + v*(1.0f - s)));
}

inline static void sn_vec_silu_backward_f32(const int n, float * dx, const float * x, const float * dy) {
    for (int i = 0; i < n; ++i) {
        dx[i] = sn_silu_backward_f32(x[i], dy[i]);
    }
}

inline static void sn_vec_silu_backward_f16(const int n, sn_fp16_t * dx, const sn_fp16_t * x, const sn_fp16_t * dy) {
    for (int i = 0; i < n; ++i) {
        dx[i] = sn_silu_backward_f16(x[i], dy[i]);
    }
}

inline static float sn_sigmoid_backward_f32(float x, float dy) {
    const float s = 1.0f/(1.0f + expf(-x));
    return dy*s*(1.0f - s);
}

inline static sn_fp16_t sn_sigmoid_backward_f16(sn_fp16_t x, sn_fp16_t dy) {
    const float v = SN_CPU_FP16_TO_FP32(x);
    const float s = 1.0f/(1.0f + expf(-v));
    return SN_CPU_FP32_TO_FP16(SN_CPU_FP16_TO_FP32(dy)*s*(1.0f - s));
}

inline static void sn_vec_sigmoid_backward_f32(const int n, float * dx, const float * x, const float * dy) {
    for (int i = 0; i < n; ++i) {
        dx[i] = sn_sigmoid_backward_f32(x[i], dy[i]);
    }
}

inline static void sn_vec_sigmoid_backward_f16(const int n, sn_fp16_t * dx, const sn_fp16_t * x, const sn_fp16_t * dy) {
    for (int i = 0; i < n; ++i) {
        dx[i] = sn_sigmoid_backward_f16(x[i], dy[i]);
    }
}

inline static void sn_vec_reglu_f32 (const int n, float * y, const float * x, const float * g) {
    for (int i = 0; i < n; ++i) {
        y[i] = (x[i] > 0.f) ? x[i] * g[i] : 0.f;
    }
}

inline static void sn_vec_reglu_f16 (const int n, sn_fp16_t * y, const sn_fp16_t * x, const sn_fp16_t * g) {
    for (int i = 0; i < n; ++i) {
        float v = SN_CPU_FP16_TO_FP32(x[i]);
        y[i] = SN_CPU_FP32_TO_FP16((v > 0.f) ? v * SN_CPU_FP16_TO_FP32(g[i]) : 0.f);
    }
}

inline static void sn_vec_reglu_bf16(const int n, sn_bf16_t * y, const sn_bf16_t * x, const sn_bf16_t * g) {
    for (int i = 0; i < n; ++i) {
        float v = SN_BF16_TO_FP32(x[i]);
        y[i] = SN_FP32_TO_BF16((v > 0.f) ? v * SN_BF16_TO_FP32(g[i]) : 0.f);
    }
}

#ifdef SN_GELU_FP16
inline static void sn_vec_geglu_f32(const int n, float * y, const float * x, const float * g) {
    uint16_t t;
    for (int i = 0; i < n; ++i) {
        if (x[i] <= -10.0f) {
            y[i] = 0.0f;
        } else if (x[i] >= 10.0f) {
            y[i] = x[i] * g[i];
        } else {
            sn_fp16_t fp16 = SN_CPU_FP32_TO_FP16(x[i]);
            memcpy(&t, &fp16, sizeof(uint16_t));
            y[i] = SN_CPU_FP16_TO_FP32(sn_table_gelu_f16[t]) * g[i];
        }
    }
}
#else
inline static void sn_vec_geglu_f32(const int n, float * y, const float * x, const float * g) {
    for (int i = 0; i < n; ++i) {
        y[i] = sn_gelu_f32(x[i]) * g[i];
    }
}
#endif

inline static void sn_vec_geglu_f16(const int n, sn_fp16_t * y, const sn_fp16_t * x, const sn_fp16_t * g) {
    const uint16_t * i16 = (const uint16_t *) x;
    for (int i = 0; i < n; ++i) {
        float v = SN_CPU_FP16_TO_FP32(g[i]);
        y[i] = SN_CPU_FP32_TO_FP16(SN_CPU_FP16_TO_FP32(sn_table_gelu_f16[i16[i]]) * v);
    }
}

inline static void sn_vec_geglu_bf16(const int n, sn_bf16_t * y, const sn_bf16_t * x, const sn_bf16_t * g) {
    for (int i = 0; i < n; ++i) {
        y[i] = SN_FP32_TO_BF16(sn_gelu_f32(SN_BF16_TO_FP32(x[i])) * SN_BF16_TO_FP32(g[i]));
    }
}

void sn_vec_swiglu_f32(const int n, float * y, const float * x, const float * g);

inline static void sn_vec_swiglu_f16(const int n, sn_fp16_t * y, const sn_fp16_t * x, const sn_fp16_t * g) {
    for (int i = 0; i < n; ++i) {
        float xi = SN_CPU_FP16_TO_FP32(x[i]);
        float gi = SN_CPU_FP16_TO_FP32(g[i]);
        y[i] = SN_CPU_FP32_TO_FP16((xi/(1.0f + expf(-xi))) * gi);
    }
}

inline static void sn_vec_swiglu_bf16(const int n, sn_bf16_t * y, const sn_bf16_t * x, const sn_bf16_t * g) {
    for (int i = 0; i < n; ++i) {
        float xi = SN_BF16_TO_FP32(x[i]);
        float gi = SN_BF16_TO_FP32(g[i]);
        y[i] = SN_FP32_TO_BF16((xi/(1.0f + expf(-xi))) * gi);
    }
}

inline static void sn_vec_geglu_erf_f32(const int n, float * y, const float * x, const float * g) {
    for (int i = 0; i < n; ++i) {
        float xi = x[i];
        y[i] = 0.5f * xi * (1.0f + erff(xi*SQRT_2_INV)) * g[i];
    }
}

inline static void sn_vec_geglu_erf_f16(const int n, sn_fp16_t * y, const sn_fp16_t * x, const sn_fp16_t * g) {
    for (int i = 0; i < n; ++i) {
        float xi = SN_CPU_FP16_TO_FP32(x[i]);
        float gi = SN_CPU_FP16_TO_FP32(g[i]);
        y[i] = SN_CPU_FP32_TO_FP16(0.5f * xi * (1.0f + erff(xi*SQRT_2_INV)) * gi);
    }
}

inline static void sn_vec_geglu_erf_bf16(const int n, sn_bf16_t * y, const sn_bf16_t * x, const sn_bf16_t * g) {
    for (int i = 0; i < n; ++i) {
        float xi = SN_BF16_TO_FP32(x[i]);
        float gi = SN_BF16_TO_FP32(g[i]);
        y[i] = SN_FP32_TO_BF16(0.5f * xi * (1.0f + erff(xi*SQRT_2_INV)) * gi);
    }
}

#ifdef SN_GELU_QUICK_FP16
inline static void sn_vec_geglu_quick_f32(const int n, float * y, const float * x, const float * g) {
    uint16_t t;
    for (int i = 0; i < n; ++i) {
        sn_fp16_t fp16 = SN_CPU_FP32_TO_FP16(x[i]);
        memcpy(&t, &fp16, sizeof(uint16_t));
        y[i] = SN_CPU_FP16_TO_FP32(sn_table_gelu_quick_f16[t]) * g[i];
    }
}
#else
void sn_vec_geglu_quick_f32(const int n, float * y, const float * x, const float * g);
#endif

inline static void sn_vec_geglu_quick_f16(const int n, sn_fp16_t * y, const sn_fp16_t * x, const sn_fp16_t * g) {
    const uint16_t * i16 = (const uint16_t *) x;
    for (int i = 0; i < n; ++i) {
        float v = SN_CPU_FP16_TO_FP32(g[i]);
        y[i] = SN_CPU_FP32_TO_FP16(SN_CPU_FP16_TO_FP32(sn_table_gelu_quick_f16[i16[i]]) * v);
    }
}

inline static void sn_vec_geglu_quick_bf16(const int n, sn_bf16_t * y, const sn_bf16_t * x, const sn_bf16_t * g) {
    for (int i = 0; i < n; ++i) {
        y[i] = SN_FP32_TO_BF16(sn_gelu_quick_f32(SN_BF16_TO_FP32(x[i])) * SN_BF16_TO_FP32(g[i]));
    }
}

inline static void sn_vec_sum_f32(const int n, float * s, const float * x) {
#ifndef SN_USE_ACCELERATE
    sn_float sum = 0.0;
    for (int i = 0; i < n; ++i) {
        sum += (sn_float)x[i];
    }
    *s = (float)sum;
#else
    vDSP_sve(x, 1, s, n);
#endif
}

inline static void sn_vec_cumsum_f32(const int n, float * y, const float * x) {
    for (int i = 0; i < n; ++i) {
        if (i == 0) {
            y[i] = x[i];
        } else {
            y[i] = y[i - 1] + x[i];
        }
    }
}

inline static void sn_vec_sum_f32_ggf(const int n, sn_float * s, const float * x) {
    sn_float sum = 0.0;
    for (int i = 0; i < n; ++i) {
        sum += (sn_float)x[i];
    }
    *s = sum;
}

inline static void sn_vec_sum_f16_ggf(const int n, float * s, const sn_fp16_t * x) {
    float sum = 0.0f;
    for (int i = 0; i < n; ++i) {
        sum += SN_CPU_FP16_TO_FP32(x[i]);
    }
    *s = sum;
}

inline static void sn_vec_sum_bf16_ggf(const int n, float * s, const sn_bf16_t * x) {
    float sum = 0.0f;
    for (int i = 0; i < n; ++i) {
        sum += SN_BF16_TO_FP32(x[i]);
    }
    *s = sum;
}

inline static void sn_vec_max_f32(const int n, float * s, const float * x) {
#ifndef SN_USE_ACCELERATE
    float max = -INFINITY;
    for (int i = 0; i < n; ++i) {
        max = MAX(max, x[i]);
    }
    *s = max;
#else
    vDSP_maxv(x, 1, s, n);
#endif
}

inline static void sn_vec_norm_inv_f32(const int n, float * s, const float * x) {
    sn_vec_norm_f32(n, s, x);
    *s = 1.f/(*s);
}

inline static void sn_vec_argmax_f32(const int n, int * s, const float * x) {
    float max = -INFINITY;
    int idx = 0;
    for (int i = 0; i < n; ++i) {
        max = MAX(max, x[i]);
        if (max == x[i]) { idx = i; }
    }
    *s = idx;
}

#ifdef __cplusplus
}
#endif
