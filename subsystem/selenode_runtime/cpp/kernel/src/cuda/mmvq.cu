#include "mmvq.cuh"
#include "quantize.cuh"
#include "unary.cuh"
#include "vecdotq.cuh"

#include <cstdint>
#include <cstdlib>
#include <type_traits>

// only enabled on DGX Spark, where it is a gain on every type below. On the higher-bandwidth parts the kernel
// has little exposed latency left to hide and the extra requests cost more than they save.
#if __CUDA_ARCH__ == SN_CUDA_CC_GB10
// returns true only for those quants that benefit from prefetch and false otherwise
static constexpr __host__ __device__ bool mmvq_should_prefetch(sn_type type) {
    switch (type) {
        case SN_TYPE_Q4_0:
        case SN_TYPE_Q5_0:
        case SN_TYPE_Q8_0:
        case SN_TYPE_MXFP4:
        case SN_TYPE_Q3_K:
        case SN_TYPE_Q4_K:
        case SN_TYPE_Q5_K:
        case SN_TYPE_Q6_K:
        case SN_TYPE_IQ1_M:
        case SN_TYPE_IQ4_NL:
        case SN_TYPE_IQ4_XS:
            return true;
        default:
            return false;
    }
}
#endif

typedef float (*vec_dot_q_cuda_t)(const void * __restrict__ vbq, const block_q8_1 * __restrict__ bq8_1, const int & kbx, const int & iqs);

static constexpr __device__ vec_dot_q_cuda_t get_vec_dot_q_cuda(sn_type type) {
    switch (type) {
        case SN_TYPE_Q1_0:    return vec_dot_q1_0_q8_1;
        case SN_TYPE_Q2_0:    return vec_dot_q2_0_q8_1;
        case SN_TYPE_PTQ1_0:  return vec_dot_ptq1_0_q8_1;
        case SN_TYPE_Q4_0:    return vec_dot_q4_0_q8_1;
        case SN_TYPE_Q4_1:    return vec_dot_q4_1_q8_1;
        case SN_TYPE_Q5_0:    return vec_dot_q5_0_q8_1;
        case SN_TYPE_Q5_1:    return vec_dot_q5_1_q8_1;
        case SN_TYPE_Q8_0:    return vec_dot_q8_0_q8_1;
        case SN_TYPE_MXFP4:   return vec_dot_mxfp4_q8_1;
        case SN_TYPE_NVFP4:   return vec_dot_nvfp4_q8_1;
        case SN_TYPE_Q2_K:    return vec_dot_q2_K_q8_1;
        case SN_TYPE_Q3_K:    return vec_dot_q3_K_q8_1;
        case SN_TYPE_Q4_K:    return vec_dot_q4_K_q8_1;
        case SN_TYPE_Q5_K:    return vec_dot_q5_K_q8_1;
        case SN_TYPE_Q6_K:    return vec_dot_q6_K_q8_1;
        case SN_TYPE_IQ2_XXS: return vec_dot_iq2_xxs_q8_1;
        case SN_TYPE_IQ2_XS:  return vec_dot_iq2_xs_q8_1;
        case SN_TYPE_IQ2_S:   return vec_dot_iq2_s_q8_1;
        case SN_TYPE_IQ3_XXS: return vec_dot_iq3_xxs_q8_1;
        case SN_TYPE_IQ1_S:   return vec_dot_iq1_s_q8_1;
        case SN_TYPE_IQ1_M:   return vec_dot_iq1_m_q8_1;
        case SN_TYPE_IQ4_NL:  return vec_dot_iq4_nl_q8_1;
        case SN_TYPE_IQ4_XS:  return vec_dot_iq4_xs_q8_1;
        case SN_TYPE_IQ3_S:   return vec_dot_iq3_s_q8_1;
        default:                return nullptr;
    }
}

static constexpr __host__ __device__ int get_vdr_mmvq(sn_type type) {
    switch (type) {
        case SN_TYPE_Q1_0:    return VDR_Q1_0_Q8_1_MMVQ;
        case SN_TYPE_Q2_0:    return VDR_Q2_0_Q8_1_MMVQ;
        case SN_TYPE_PTQ1_0:  return VDR_PTQ1_0_Q8_1_MMVQ;
        case SN_TYPE_Q4_0:    return VDR_Q4_0_Q8_1_MMVQ;
        case SN_TYPE_Q4_1:    return VDR_Q4_1_Q8_1_MMVQ;
        case SN_TYPE_Q5_0:    return VDR_Q5_0_Q8_1_MMVQ;
        case SN_TYPE_Q5_1:    return VDR_Q5_1_Q8_1_MMVQ;
        case SN_TYPE_Q8_0:    return VDR_Q8_0_Q8_1_MMVQ;
        case SN_TYPE_MXFP4:   return VDR_MXFP4_Q8_1_MMVQ;
        case SN_TYPE_NVFP4:   return VDR_NVFP4_Q8_1_MMVQ;
        case SN_TYPE_Q2_K:    return VDR_Q2_K_Q8_1_MMVQ;
        case SN_TYPE_Q3_K:    return VDR_Q3_K_Q8_1_MMVQ;
        case SN_TYPE_Q4_K:    return VDR_Q4_K_Q8_1_MMVQ;
        case SN_TYPE_Q5_K:    return VDR_Q5_K_Q8_1_MMVQ;
        case SN_TYPE_Q6_K:    return VDR_Q6_K_Q8_1_MMVQ;
        case SN_TYPE_IQ2_XXS: return VDR_IQ2_XXS_Q8_1_MMVQ;
        case SN_TYPE_IQ2_XS:  return VDR_IQ2_XS_Q8_1_MMVQ;
        case SN_TYPE_IQ2_S:   return VDR_IQ2_S_Q8_1_MMVQ;
        case SN_TYPE_IQ3_XXS: return VDR_IQ3_XXS_Q8_1_MMVQ;
        case SN_TYPE_IQ3_S:   return VDR_IQ3_S_Q8_1_MMVQ;
        case SN_TYPE_IQ4_NL:  return VDR_IQ4_NL_Q8_1_MMVQ;
        case SN_TYPE_IQ4_XS:  return VDR_IQ4_XS_Q8_1_MMVQ;
        default:                return 1;
    }
}

enum mmvq_parameter_table_id {
    MMVQ_PARAMETERS_GENERIC = 0,
    MMVQ_PARAMETERS_TURING,
    MMVQ_PARAMETERS_GCN,
    MMVQ_PARAMETERS_RDNA1,
    MMVQ_PARAMETERS_RDNA2,
    MMVQ_PARAMETERS_RDNA3_0,
    MMVQ_PARAMETERS_RDNA4,
    MMVQ_PARAMETERS_GB10,
    MMVQ_PARAMETERS_ORIN
};

static constexpr __device__ mmvq_parameter_table_id get_device_table_id() {
#if defined(RDNA4)
    return MMVQ_PARAMETERS_RDNA4;
#elif defined(RDNA3_0)
    return MMVQ_PARAMETERS_RDNA3_0;
#elif defined(RDNA1)
    return MMVQ_PARAMETERS_RDNA1;
#elif defined(RDNA2) || defined(RDNA3_5) || defined(RDNA4_M)
    return MMVQ_PARAMETERS_RDNA2;
#elif defined(GCN) || defined(CDNA)
    return MMVQ_PARAMETERS_GCN;
#elif __CUDA_ARCH__ >= SN_CUDA_CC_VOLTA && __CUDA_ARCH__ < SN_CUDA_CC_AMPERE
    return MMVQ_PARAMETERS_TURING;
#elif __CUDA_ARCH__ == SN_CUDA_CC_GB10
    return MMVQ_PARAMETERS_GB10;
#elif __CUDA_ARCH__ == SN_CUDA_CC_ORIN
    return MMVQ_PARAMETERS_ORIN;
#else
    return MMVQ_PARAMETERS_GENERIC;
#endif
}

static __host__ mmvq_parameter_table_id get_device_table_id(int cc) {
    if (SN_CUDA_CC_IS_RDNA4(cc)) {
        return MMVQ_PARAMETERS_RDNA4;
    }
    if (SN_CUDA_CC_IS_RDNA3_0(cc)) {
        return MMVQ_PARAMETERS_RDNA3_0;
    }
    if (SN_CUDA_CC_IS_RDNA1(cc)) {
        return MMVQ_PARAMETERS_RDNA1;
    }
    if (SN_CUDA_CC_IS_RDNA2(cc) || SN_CUDA_CC_IS_RDNA3_5(cc) || SN_CUDA_CC_IS_RDNA4_M(cc)) {
        return MMVQ_PARAMETERS_RDNA2;
    }
    if (SN_CUDA_CC_IS_GCN(cc) || SN_CUDA_CC_IS_CDNA(cc)) {
        return MMVQ_PARAMETERS_GCN;
    }
    if (SN_CUDA_CC_IS_NVIDIA(cc) && sn_cuda_highest_compiled_arch(cc) >= SN_CUDA_CC_VOLTA && sn_cuda_highest_compiled_arch(cc) < SN_CUDA_CC_AMPERE) {
        return MMVQ_PARAMETERS_TURING;
    }
    if (SN_CUDA_CC_IS_NVIDIA(cc) && sn_cuda_highest_compiled_arch(cc) == SN_CUDA_CC_GB10) {
        return MMVQ_PARAMETERS_GB10;
    }
    if (SN_CUDA_CC_IS_NVIDIA(cc) && sn_cuda_highest_compiled_arch(cc) == SN_CUDA_CC_ORIN) {
        return MMVQ_PARAMETERS_ORIN;
    }
    return MMVQ_PARAMETERS_GENERIC;
}

// Per-architecture maximum batch size for which MMVQ should be used for MUL_MAT_ID.
// Returns a value <= MMVQ_MAX_BATCH_SIZE. Default is MMVQ_MAX_BATCH_SIZE.

static constexpr __host__ __device__ int get_mmvq_mmid_max_batch_pascal_older(sn_type type) {
    switch (type) {
        case SN_TYPE_IQ1_S:   return 6;
        case SN_TYPE_IQ1_M:   return 6;
        case SN_TYPE_IQ2_S:   return 4;
        case SN_TYPE_IQ2_XS:  return 5;
        case SN_TYPE_IQ2_XXS: return 5;
        case SN_TYPE_IQ3_S:   return 4;
        case SN_TYPE_IQ3_XXS: return 4;
        case SN_TYPE_IQ4_NL:  return 6;
        case SN_TYPE_IQ4_XS:  return 5;
        case SN_TYPE_MXFP4:   return 4;
        case SN_TYPE_NVFP4:   return 4;
        case SN_TYPE_Q2_K:    return 4;
        case SN_TYPE_Q3_K:    return 4;
        case SN_TYPE_Q4_0:    return 6;
        case SN_TYPE_Q4_1:    return 6;
        case SN_TYPE_Q4_K:    return 5;
        case SN_TYPE_Q5_0:    return 6;
        case SN_TYPE_Q5_1:    return 6;
        case SN_TYPE_Q5_K:    return 5;
        case SN_TYPE_Q6_K:    return 4;
        case SN_TYPE_Q8_0:    return 4;
        default:                return MMVQ_MAX_BATCH_SIZE;
    }
}

static constexpr __host__ __device__ int get_mmvq_mmid_max_batch_turing_plus(sn_type type) {
    switch (type) {
        case SN_TYPE_IQ2_S:   return 7;
        case SN_TYPE_IQ3_S:   return 6;
        case SN_TYPE_IQ3_XXS: return 7;
        case SN_TYPE_MXFP4:   return 7;
        case SN_TYPE_NVFP4:   return 8;
        case SN_TYPE_Q2_K:    return 7;
        case SN_TYPE_Q3_K:    return 5;
        default:                return MMVQ_MAX_BATCH_SIZE;
    }
}

static constexpr __host__ __device__ int get_mmvq_mmid_max_batch_gcn(sn_type type) {
    switch (type) {
        case SN_TYPE_IQ1_S:   return 5;
        case SN_TYPE_IQ1_M:   return 5;
        case SN_TYPE_IQ2_S:   return 4;
        case SN_TYPE_IQ2_XS:  return 4;
        case SN_TYPE_IQ2_XXS: return 4;
        case SN_TYPE_IQ3_S:   return 4;
        case SN_TYPE_IQ3_XXS: return 4;
        case SN_TYPE_IQ4_NL:  return 6;
        case SN_TYPE_IQ4_XS:  return 4;
        case SN_TYPE_Q2_K:    return 4;
        case SN_TYPE_Q3_K:    return 4;
        case SN_TYPE_Q4_0:    return 5;
        case SN_TYPE_Q4_1:    return 5;
        case SN_TYPE_Q4_K:    return 4;
        case SN_TYPE_Q5_K:    return 4;
        case SN_TYPE_Q6_K:    return 4;
        case SN_TYPE_Q8_0:    return 4;
        default:                return MMVQ_MAX_BATCH_SIZE;
    }
}

static constexpr __host__ __device__ int get_mmvq_mmid_max_batch_cdna(sn_type type) {
    switch (type) {
        case SN_TYPE_IQ2_S:   return 5;
        case SN_TYPE_IQ2_XS:  return 5;
        case SN_TYPE_IQ2_XXS: return 5;
        case SN_TYPE_IQ3_S:   return 4;
        case SN_TYPE_IQ3_XXS: return 5;
        default:                return MMVQ_MAX_BATCH_SIZE;
    }
}

static constexpr __host__ __device__ int get_mmvq_mmid_max_batch_rdna1_rdna2(sn_type type) {
    switch (type) {
        case SN_TYPE_IQ2_S:   return 4;
        case SN_TYPE_IQ2_XS:  return 4;
        case SN_TYPE_IQ2_XXS: return 4;
        case SN_TYPE_IQ3_S:   return 4;
        case SN_TYPE_IQ3_XXS: return 4;
        case SN_TYPE_Q2_K:    return 7;
        case SN_TYPE_Q3_K:    return 4;
        case SN_TYPE_Q4_K:    return 5;
        case SN_TYPE_Q5_K:    return 6;
        case SN_TYPE_Q6_K:    return 5;
        default:                return MMVQ_MAX_BATCH_SIZE;
    }
}

static constexpr __host__ __device__ int get_mmvq_mmid_max_batch_rdna3(sn_type type) {
    switch (type) {
        case SN_TYPE_IQ1_S:   return 6;
        case SN_TYPE_IQ1_M:   return 6;
        case SN_TYPE_IQ2_S:   return 4;
        case SN_TYPE_IQ2_XS:  return 4;
        case SN_TYPE_IQ2_XXS: return 4;
        case SN_TYPE_IQ3_S:   return 4;
        case SN_TYPE_IQ3_XXS: return 4;
        case SN_TYPE_IQ4_NL:  return 6;
        case SN_TYPE_IQ4_XS:  return 6;
        case SN_TYPE_Q4_K:    return 4;
        case SN_TYPE_Q5_K:    return 4;
        case SN_TYPE_Q6_K:    return 4;
        default:                return MMVQ_MAX_BATCH_SIZE;
    }
}

static constexpr __host__ __device__ int get_mmvq_mmid_max_batch_rdna4(sn_type type) {
    switch (type) {
        case SN_TYPE_IQ1_S:   return 7;
        case SN_TYPE_IQ1_M:   return 7;
        case SN_TYPE_IQ2_S:   return 4;
        case SN_TYPE_IQ2_XS:  return 4;
        case SN_TYPE_IQ2_XXS: return 4;
        case SN_TYPE_IQ3_S:   return 4;
        case SN_TYPE_IQ3_XXS: return 4;
        case SN_TYPE_IQ4_NL:  return 7;
        case SN_TYPE_IQ4_XS:  return 5;
        case SN_TYPE_MXFP4:   return 5;
        case SN_TYPE_NVFP4:   return 5;
        case SN_TYPE_Q3_K:    return 4;
        case SN_TYPE_Q4_0:    return 7;
        case SN_TYPE_Q4_1:    return 7;
        case SN_TYPE_Q4_K:    return 4;
        case SN_TYPE_Q5_0:    return 7;
        case SN_TYPE_Q5_1:    return 7;
        case SN_TYPE_Q5_K:    return 5;
        case SN_TYPE_Q6_K:    return 5;
        case SN_TYPE_Q8_0:    return 7;
        default:                return MMVQ_MAX_BATCH_SIZE;
    }
}

// Host function: returns the max batch size for the current arch+type at runtime.
int get_mmvq_mmid_max_batch(sn_type type, int cc) {
    // NVIDIA: P100, Volta, Ada Lovelace, and Blackwell always use MMVQ for MUL_MAT_ID.
    if (SN_CUDA_CC_IS_NVIDIA(cc)) {
        cc = sn_cuda_highest_compiled_arch(cc);
        if (cc == SN_CUDA_CC_PASCAL || cc == SN_CUDA_CC_VOLTA || cc >= SN_CUDA_CC_ADA_LOVELACE) {
            return MMVQ_MAX_BATCH_SIZE;
        }
        if (cc >= SN_CUDA_CC_TURING) {
            return get_mmvq_mmid_max_batch_turing_plus(type);
        }
        return get_mmvq_mmid_max_batch_pascal_older(type);
    }

    // AMD
    if (SN_CUDA_CC_IS_AMD(cc)) {
        if (SN_CUDA_CC_IS_RDNA4(cc)) {
            return get_mmvq_mmid_max_batch_rdna4(type);
        }
        if (SN_CUDA_CC_IS_RDNA3(cc) || SN_CUDA_CC_IS_RDNA4_M(cc)) {
            return get_mmvq_mmid_max_batch_rdna3(type);
        }
        if (SN_CUDA_CC_IS_RDNA1(cc) || SN_CUDA_CC_IS_RDNA2(cc)) {
            return get_mmvq_mmid_max_batch_rdna1_rdna2(type);
        }
        if (SN_CUDA_CC_IS_CDNA(cc)) {
            return get_mmvq_mmid_max_batch_cdna(type);
        }
        if (SN_CUDA_CC_IS_GCN(cc)) {
            return get_mmvq_mmid_max_batch_gcn(type);
        }
    }
    return MMVQ_MAX_BATCH_SIZE;
}

bool sn_cuda_should_use_mmvq(enum sn_type type, int cc, int64_t ne11) {
    if (!sn_is_quantized(type)) {
        return false;
    }
#if !defined(SN_USE_HIP)
    // PTQ1_0 goes to MMQ on Turing+ MMA. Two columns already win with MMQ:
    // MMVQ re-reads the weights per column, which multiplies the cost of the
    // small verification batches used by speculative decoding.
    if (type == SN_TYPE_PTQ1_0 && SN_CUDA_CC_IS_NVIDIA(cc) && cc >= SN_CUDA_CC_TURING) {
        return ne11 <= 1;
    }
#endif // !defined(SN_USE_HIP)
    // k-quants cost more to decode and mvq redoes that per column, so MMQ wins sooner.
    // Only list quant-types MMQ supports, others would fall back to cuBLAS.
    if (SN_CUDA_CC_IS_NVIDIA(cc) && cc == SN_CUDA_CC_ADA_LOVELACE) {
        switch (type) { // tuned on RTX 4090
            case SN_TYPE_Q2_K:
                return ne11 <= 4;
            case SN_TYPE_Q3_K:
                return ne11 <= 6;
            default:
                return ne11 <= MMVQ_MAX_BATCH_SIZE;
        }
    }
    if (SN_CUDA_CC_IS_NVIDIA(cc) && cc == SN_CUDA_CC_BLACKWELL) {
        switch (type) { // tuned on RTX 5090
            case SN_TYPE_Q2_K:
            case SN_TYPE_Q3_K:
            case SN_TYPE_Q4_K:
                return ne11 <= 5;
            case SN_TYPE_Q5_K:
                return ne11 <= 6;
            case SN_TYPE_Q6_K:
                return ne11 <= 7;
            default:
                return ne11 <= MMVQ_MAX_BATCH_SIZE;
        }
    }
    if (SN_CUDA_CC_IS_NVIDIA(cc) && cc == SN_CUDA_CC_GB10) {
        switch (type) { // tuned on DGX Spark GB10
            case SN_TYPE_Q2_K:
                return ne11 <= 6;
            default:
                return ne11 <= MMVQ_MAX_BATCH_SIZE;
        }
    }
    if (SN_CUDA_CC_IS_NVIDIA(cc) && cc == SN_CUDA_CC_ORIN) {
        switch (type) { // tuned for Jetson Orin
            case SN_TYPE_Q2_K:
            case SN_TYPE_Q3_K:
            case SN_TYPE_Q4_K:
            case SN_TYPE_Q5_K:
            case SN_TYPE_Q6_K:
                return ne11 <= 1;
            default:
                return ne11 <= MMVQ_MAX_BATCH_SIZE;
        }
    }
    if (SN_CUDA_CC_IS_NVIDIA(cc) && cc == SN_CUDA_CC_VOLTA) {
        switch (type) {
            case SN_TYPE_Q2_K:
                return ne11 <= 4;
            case SN_TYPE_Q3_K:
                return ne11 <= 6;
            case SN_TYPE_Q4_K:
                return ne11 <= 5;
            case SN_TYPE_Q5_K:
                return ne11 <= 6;
            case SN_TYPE_Q6_K:
                return ne11 <= 7;
            default:
                return ne11 <= MMVQ_MAX_BATCH_SIZE;
        }
    }
    if (SN_CUDA_CC_IS_RDNA3_5(cc)) {
        switch (type) { // tuned on Radeon 8060S (gfx1151)
            case SN_TYPE_Q8_0:
                return ne11 <= 6;
            default:
                return ne11 <= MMVQ_MAX_BATCH_SIZE;
        }
    }
    if (SN_CUDA_CC_IS_CDNA(cc)) {
        if (SN_CUDA_CC_IS_CDNA1(cc)) {
            switch (type) {
                case SN_TYPE_Q4_0:
                case SN_TYPE_Q4_1:
                    return ne11 <= 7;
                case SN_TYPE_Q5_1:
                    return ne11 <= 7;
                case SN_TYPE_Q8_0:
                    return ne11 <= 6;
                case SN_TYPE_Q2_K:
                    return ne11 <= 4;
                case SN_TYPE_Q3_K:
                    return ne11 <= 3;
                case SN_TYPE_Q4_K:
                    return ne11 <= 2;
                case SN_TYPE_Q5_K:
                    return ne11 <= 3;
                case SN_TYPE_Q6_K:
                    return ne11 <= 4;
                case SN_TYPE_IQ1_S:
                    return ne11 <= 5;
                case SN_TYPE_IQ2_XXS:
                case SN_TYPE_IQ3_S:
                case SN_TYPE_IQ4_XS:
                    return ne11 <= 6;
                default:
                    return ne11 <= MMVQ_MAX_BATCH_SIZE;
            }
        }
        switch (type) { // tuned for CDNA2
            case SN_TYPE_Q2_K:
                return ne11 <= 5;
            case SN_TYPE_Q3_K:
            case SN_TYPE_Q4_K:
            case SN_TYPE_Q5_K:
                return ne11 <= 3;
            case SN_TYPE_Q6_K:
                return ne11 <= 5;
            default:
                return ne11 <= MMVQ_MAX_BATCH_SIZE;
        }
    }
    return ne11 <= MMVQ_MAX_BATCH_SIZE;
}

// Device constexpr: returns the max batch size for the current arch+type at compile time.
template <sn_type type>
static constexpr __device__ int get_mmvq_mmid_max_batch_for_device() {
#if defined(RDNA4)
    return get_mmvq_mmid_max_batch_rdna4(type);
#elif defined(RDNA3) || defined(RDNA4_M)
    return get_mmvq_mmid_max_batch_rdna3(type);
#elif defined(RDNA2) || defined(RDNA1)
    return get_mmvq_mmid_max_batch_rdna1_rdna2(type);
#elif defined(CDNA)
    return get_mmvq_mmid_max_batch_cdna(type);
#elif defined(GCN)
    return get_mmvq_mmid_max_batch_gcn(type);
#elif !defined(SN_USE_MUSA) && (__CUDA_ARCH__ == SN_CUDA_CC_PASCAL || __CUDA_ARCH__ == SN_CUDA_CC_VOLTA || __CUDA_ARCH__ >= SN_CUDA_CC_ADA_LOVELACE)
    return MMVQ_MAX_BATCH_SIZE;
#elif !defined(SN_USE_MUSA) && __CUDA_ARCH__ >= SN_CUDA_CC_TURING
    return get_mmvq_mmid_max_batch_turing_plus(type);
#else
    return get_mmvq_mmid_max_batch_pascal_older(type);
#endif
}

static constexpr __host__ __device__ int calc_nwarps(sn_type type, int ncols_dst, mmvq_parameter_table_id table_id, bool small_k = false, bool halve_iters = false) {
    if (table_id == MMVQ_PARAMETERS_GENERIC) {
        switch (ncols_dst) {
            case 1:
            case 2:
            case 3:
            case 4:
                return 4;
            case 5:
            case 6:
            case 7:
            case 8:
                return 2;
            default:
                return 1;
        }
    } else if (table_id == MMVQ_PARAMETERS_GCN) {
        switch (ncols_dst) {
            case 1:
                return 2;
            case 2:
            case 3:
                return type == SN_TYPE_Q3_K ? 1 : 2;
            case 4:
                return type == SN_TYPE_Q6_K? 1 : 2;
            case 5:
            case 6:
            case 7:
            case 8:
            default:
                return 1;
        }
    }
    if (table_id == MMVQ_PARAMETERS_RDNA4) {
        // nwarps=8 benefits types with simple vec_dot on RDNA4 (ncols_dst=1).
        // Types with complex vec_dot (Q3_K, IQ2_*, IQ3_*) regress due to register
        // pressure and lookup table contention at higher thread counts.
        if (ncols_dst == 1) {
            switch (type) {
                case SN_TYPE_Q4_0:
                case SN_TYPE_Q4_1:
                case SN_TYPE_Q5_0:
                case SN_TYPE_Q5_1:
                case SN_TYPE_Q8_0:
                case SN_TYPE_Q2_K:
                case SN_TYPE_Q4_K:
                case SN_TYPE_Q5_K:
                case SN_TYPE_Q6_K:
                case SN_TYPE_IQ4_NL:
                case SN_TYPE_IQ4_XS:
                    return 8;
                default:
                    return 1;
            }
        }
        return 1;
    }
    if (table_id == MMVQ_PARAMETERS_RDNA3_0) {
        // RDNA3 (W7900): stricter whitelist than RDNA4.
        // Q2_K / Q5_K / IQ4_XS regress in full quant sweeps.
        if (ncols_dst == 1) {
            switch (type) {
                case SN_TYPE_Q4_0:
                case SN_TYPE_Q4_1:
                case SN_TYPE_Q5_0:
                case SN_TYPE_Q5_1:
                case SN_TYPE_Q8_0:
                    return 8;
                case SN_TYPE_Q6_K:
                    return 2;
                case SN_TYPE_IQ4_NL:
                    return 8;
                default:
                    return 1;
            }
        }
        return 1;
    }
    if (table_id == MMVQ_PARAMETERS_RDNA1) {
        switch (ncols_dst) {
            case 1:
                return 1;
            case 2:
            case 3:
            case 4:
                return 4;
            case 5:
            case 6:
            case 7:
            case 8:
                return 2;
            default:
                return 1;
        }
    }
    if (table_id == MMVQ_PARAMETERS_TURING) {
        if (ncols_dst == 1) {
            switch (type) {
                case SN_TYPE_Q2_K:
                case SN_TYPE_Q3_K:
                case SN_TYPE_Q4_K:
                case SN_TYPE_Q5_K:
                case SN_TYPE_Q6_K:
                    return 2;
                default:
                    return 4;
            }
        }
        switch (ncols_dst) {
            case 2:
            case 3:
            case 4:
                return 4;
            case 5:
            case 6:
            case 7:
            case 8:
                return 2;
            default:
                return 1;
        }
    }
    if (table_id == MMVQ_PARAMETERS_GB10) {
        const int generic = calc_nwarps(type, ncols_dst, MMVQ_PARAMETERS_GENERIC);
        // Only worth the wider block when it actually retires the K loop in half the trips (Observation)
        if (ncols_dst == 1 && !small_k && halve_iters) {
            switch (type) {
                case SN_TYPE_Q4_0:
                case SN_TYPE_Q4_1:
                case SN_TYPE_Q5_0:
                case SN_TYPE_Q5_1:
                case SN_TYPE_Q8_0:
                case SN_TYPE_Q4_K:
                case SN_TYPE_Q5_K:
                case SN_TYPE_Q6_K:
                case SN_TYPE_IQ4_NL:
                    return 2 * generic;
                default:
                    break;
            }
        }
        return generic;
    }
    if (table_id == MMVQ_PARAMETERS_ORIN) {
        return calc_nwarps(type, ncols_dst, MMVQ_PARAMETERS_GENERIC);
    }
    return 1;
}

// Low bit types load few weight bytes per thread, a second row per block shares the q8_1 loads and adds memory parallelism.
// 实测（RTX 4070 / Ada，GENERIC 表）：Q8_0 与 Q4_K 给到 2 行反而慢 17%（256 token: 31.0 → 25.6 tok/s），
// 稠密与专家权重维持单行；行并行度只对低位宽类型有益，与下面的表一致。
static constexpr __host__ __device__ bool mmvq_two_rows_ncols1(sn_type type) {
    switch (type) {
        case SN_TYPE_Q1_0:
        case SN_TYPE_Q2_K:
        case SN_TYPE_Q3_K:
        case SN_TYPE_IQ1_S:
        case SN_TYPE_IQ1_M:
            return true;
        default:
            return false;
    }
}

static constexpr __host__ __device__ int calc_rows_per_block(sn_type type, int ncols_dst, int table_id, bool small_k = false, int nwarps = 1) {
    if (table_id == MMVQ_PARAMETERS_GENERIC || table_id == MMVQ_PARAMETERS_GCN || table_id == MMVQ_PARAMETERS_TURING || table_id == MMVQ_PARAMETERS_GB10 || table_id == MMVQ_PARAMETERS_RDNA1) {
        switch (ncols_dst) {
            case 1:
                if (small_k) {
                    return nwarps;
                }
                if (table_id == MMVQ_PARAMETERS_GB10) {
                    return type == SN_TYPE_IQ2_S || type == SN_TYPE_IQ3_S ? 2 : 1;
                }
                return (table_id == MMVQ_PARAMETERS_GENERIC || table_id == MMVQ_PARAMETERS_RDNA1) && mmvq_two_rows_ncols1(type) ? 2 : 1;
            case 2:
            case 3:
            case 4:
            case 5:
            case 6:
            case 7:
            case 8:
                return 2;
            default:
                return 1;
        }
    }
    if (table_id == MMVQ_PARAMETERS_ORIN) {
        switch (ncols_dst) {
            case 1:
                if (small_k) {
                    return nwarps;
                }
                // One row per warp (more rows per block, more loads in flight) for these types, measured on Jetson Orin Nano.
                // Other types are faster in isolated mat-vec too, but gained at most 2 % end to end.
                switch (type) {
                    case SN_TYPE_Q4_0:
                    case SN_TYPE_Q4_1:
                    case SN_TYPE_Q5_0:
                    case SN_TYPE_Q5_1:
                    case SN_TYPE_Q8_0:
                    case SN_TYPE_Q4_K:
                    case SN_TYPE_Q5_K:
                    case SN_TYPE_Q6_K:
                    case SN_TYPE_IQ4_NL:
                        return nwarps;
                    default:
                        break;
                }
                return mmvq_two_rows_ncols1(type) ? 2 : 1;
            case 2:
            case 3:
            case 4:
            case 5:
            case 6:
            case 7:
            case 8:
                return 2;
            default:
                return 1;
        }
    }
    return 1;
}

template <sn_type type, int ncols_dst, bool has_fusion, bool small_k = false, bool halve_iters = false>
__launch_bounds__(calc_nwarps(type, ncols_dst, get_device_table_id(), small_k, halve_iters)*sn_cuda_get_physical_warp_size(), 1)
static __global__ void mul_mat_vec_q(
        const void * vx_ptr, const void * vy_ptr, const int32_t * ids_ptr, const sn_cuda_mm_fusion_args_device fusion, float * dst_ptr,
        const uint32_t ncols_x, const uint3 nchannels_y, const uint32_t stride_row_x, const uint32_t stride_col_y,
        uint32_t stride_col_dst, const uint3 channel_ratio, const uint32_t stride_channel_x,
        const uint32_t stride_channel_y, const uint32_t stride_channel_dst, const uint3 sample_ratio,
        const uint32_t stride_sample_x, const uint32_t stride_sample_y, const uint32_t stride_sample_dst,
        const uint32_t ids_stride) {
    const void    * SN_CUDA_RESTRICT vx  = vx_ptr;
    const void    * SN_CUDA_RESTRICT vy  = vy_ptr;
    const int32_t * SN_CUDA_RESTRICT ids = ids_ptr;
    float         * SN_CUDA_RESTRICT dst = dst_ptr;

    constexpr int qk  = sn_cuda_type_traits<type>::qk;
    constexpr int qi  = sn_cuda_type_traits<type>::qi;
    constexpr int vdr = get_vdr_mmvq(type);
    constexpr mmvq_parameter_table_id table_id = get_device_table_id();
    constexpr int nwarps = calc_nwarps(type, ncols_dst, table_id, small_k, halve_iters);
    constexpr int rows_per_cuda_block = calc_rows_per_block(type, ncols_dst, table_id, small_k, nwarps);
    constexpr int warp_size = sn_cuda_get_physical_warp_size();

    [[maybe_unused]] constexpr vec_dot_q_cuda_t vec_dot_q_cuda = get_vec_dot_q_cuda(type);

    const     int tid = warp_size*threadIdx.y + threadIdx.x;
    const     int row0 = rows_per_cuda_block*blockIdx.x;
    const     int blocks_per_row_x = ncols_x / qk;
    constexpr int blocks_per_iter = vdr * nwarps*warp_size / qi;

    const bool shared_expert = has_fusion && fusion.shared_up && blockIdx.y == gridDim.y - 1;
    const uint32_t channel_dst = shared_expert ? 0 : blockIdx.y;
    if (shared_expert) {
        vx = fusion.shared_up;
        dst = fusion.shared_dst;
        stride_col_dst = fusion.shared_stride_col_dst;
    }

    uint32_t channel_x;
    uint32_t channel_y;
    uint32_t sample_dst;

    sn_cuda_pdl_sync();
    channel_x  = shared_expert ? 0 : ncols_dst == 1 && ids ? ids[channel_dst] : fastdiv(channel_dst, channel_ratio);
    channel_y  = ncols_dst == 1 && ids ? fastmodulo(channel_dst, nchannels_y) : channel_dst;
    sample_dst = blockIdx.z;

    const uint32_t sample_x    = fastdiv(sample_dst, sample_ratio);
    const uint32_t sample_y    = sample_dst;

    bool use_gate = false;
    bool use_bias = false;
    bool use_gate_bias = false;
    bool use_scale = false;
    bool use_gate_scale = false;
    [[maybe_unused]] const void * vgate = nullptr;
    const float * x_bias = nullptr;
    const float * gate_bias = nullptr;
    const float * x_scale = nullptr;
    const float * gate_scale = nullptr;
    sn_glu_op active_glu;
    float glu_limit = 0.0f;

    if constexpr (has_fusion) {
        use_gate      = fusion.gate      != nullptr;
        use_bias      = fusion.x_bias    != nullptr;
        use_gate_bias = fusion.gate_bias != nullptr && use_gate;
        vgate         = shared_expert ? fusion.shared_gate : fusion.gate;
        x_bias        = (const float *) fusion.x_bias;
        gate_bias     = (const float *) fusion.gate_bias;
        active_glu    = fusion.glu_op;
        glu_limit     = fusion.glu_limit;
        if constexpr (type == SN_TYPE_NVFP4) {
            use_scale      = fusion.x_scale    != nullptr;
            use_gate_scale = fusion.gate_scale != nullptr && use_gate;
            x_scale        = (const float *) fusion.x_scale;
            gate_scale     = (const float *) fusion.gate_scale;
        }
    }


    [[maybe_unused]] float x_biases[ncols_dst]    = { 0.0f };
    [[maybe_unused]] float gate_biases[ncols_dst] = { 0.0f };
    [[maybe_unused]] float x_scales = 1.0f;
    [[maybe_unused]] float gate_scales = 1.0f;
    if constexpr (has_fusion) {
        // 1. Hide latency by prefetching bias, gates and scales here
        // 2. load only on threads that won't die after partial sum calculation
        const uint32_t channel_bias = ids ? channel_x : channel_dst;
        if (threadIdx.x < rows_per_cuda_block && threadIdx.y == 0 &&
            (rows_per_cuda_block == 1 || uint32_t(row0 + threadIdx.x) < stride_col_dst)) {
            if (use_bias) {
                x_bias = x_bias + sample_dst * stride_sample_dst + channel_bias * stride_channel_dst + row0;
#pragma unroll
                for (int j = 0; j < ncols_dst; ++j) {
                    x_biases[j] = x_bias[j * stride_col_dst + threadIdx.x];
                }
            }
            if (use_gate_bias) {
                gate_bias = gate_bias + sample_dst * stride_sample_dst + channel_bias * stride_channel_dst + row0;
#pragma unroll
                for (int j = 0; j < ncols_dst; ++j) {
                    gate_biases[j] = gate_bias[j * stride_col_dst + threadIdx.x];
                }
            }
            if constexpr (type == SN_TYPE_NVFP4) {
                if (use_scale) {
                    x_scales = x_scale[ids ? channel_x : 0];
                }
                if (use_gate_scale) {
                    gate_scales = gate_scale[ids ? channel_x : 0];
                }
            }
        }
    }

    // partial sum for each thread
    float tmp[ncols_dst][rows_per_cuda_block] = {{0.0f}};
    float tmp_gate[ncols_dst][rows_per_cuda_block] = {{0.0f}};

    const block_q8_1 * y = ((const block_q8_1 *) vy) + sample_y*stride_sample_y + channel_y*stride_channel_y;
    int kbx_offset = sample_x*stride_sample_x + channel_x*stride_channel_x + row0*stride_row_x;
    if (!shared_expert && fusion.expert_ptrs != nullptr) {
        // 专家指针表已经定位到 (layer, expert)：只保留专家内部的行偏移。
        vx = fusion.expert_ptrs[channel_x];
        kbx_offset = sample_x*stride_sample_x + row0*stride_row_x;
    }

    for (int kbx = tid / (qi/vdr); kbx < blocks_per_row_x; kbx += blocks_per_iter) {
        const int kby = kbx * (qk/QK8_1); // y block index that aligns with kbx

        // x block quant index when casting the quants to int
        const int kqs = vdr * (tid % (qi/vdr));

#if __CUDA_ARCH__ == SN_CUDA_CC_GB10
        // start the next iterations' weight loads early
        if constexpr (mmvq_should_prefetch(type)) {
            // loop iterations, not blocks; q3_K and q6_K keep the distance in blocks they had with vdr 1
            constexpr int pf_dist = type == SN_TYPE_Q3_K || type == SN_TYPE_Q6_K ? 1 : 2;
            const int kbx_pf = kbx + pf_dist*blocks_per_iter;
            if (kbx_pf < blocks_per_row_x) {
#pragma unroll
                for (int i = 0; i < rows_per_cuda_block; ++i) {
                    const size_t off = (size_t)(kbx_offset + i*stride_row_x + kbx_pf) * sn_cuda_type_traits<type>::bs;
                    sn_cuda_prefetch_l2((const char *) vx + off);
                    if constexpr (has_fusion) {
                        if (use_gate) {
                            sn_cuda_prefetch_l2((const char *) vgate + off);
                        }
                    }
                }
            }
        }
#endif

#if !defined(SN_USE_HIP)
        // PTQ1_0 decodes each weight block once for all columns instead of once per column.
        if constexpr (type == SN_TYPE_PTQ1_0 && ncols_dst > 1 && ncols_dst <= 3) {
#pragma unroll
            for (int i = 0; i < rows_per_cuda_block; ++i) {
                float dots[ncols_dst];
                vec_dot_ptq1_0_q8_1_multi<ncols_dst>(vx, &y[kby], kbx_offset + i*stride_row_x + kbx, kqs,
                                                     stride_col_y, dots);
#pragma unroll
                for (int j = 0; j < ncols_dst; ++j) {
                    tmp[j][i] += dots[j];
                }
                if constexpr (has_fusion) {
                    if (use_gate) {
                        vec_dot_ptq1_0_q8_1_multi<ncols_dst>(vgate, &y[kby], kbx_offset + i*stride_row_x + kbx, kqs,
                                                             stride_col_y, dots);
#pragma unroll
                        for (int j = 0; j < ncols_dst; ++j) {
                            tmp_gate[j][i] += dots[j];
                        }
                    }
                }
            }
        } else
#endif // !defined(SN_USE_HIP)
        {
#pragma unroll
            for (int j = 0; j < ncols_dst; ++j) {
#pragma unroll
                for (int i = 0; i < rows_per_cuda_block; ++i) {
                    tmp[j][i] += vec_dot_q_cuda(
                        vx, &y[j*stride_col_y + kby], kbx_offset + i*stride_row_x + kbx, kqs);
                    if constexpr (has_fusion) {
                        if (use_gate) {
                            tmp_gate[j][i] += vec_dot_q_cuda(
                                vgate, &y[j*stride_col_y + kby], kbx_offset + i*stride_row_x + kbx, kqs);
                        }
                    }
                }
            }
        }
    }

    __shared__ float tmp_shared[nwarps-1 > 0 ? nwarps-1 : 1][ncols_dst][rows_per_cuda_block][warp_size];
    [[maybe_unused]] __shared__ float tmp_shared_gate[(has_fusion && (nwarps-1 > 0)) ? nwarps-1 : 1][ncols_dst][rows_per_cuda_block][warp_size];

    if (threadIdx.y > 0) {
#pragma unroll
        for (int j = 0; j < ncols_dst; ++j) {
#pragma unroll
            for (int i = 0; i < rows_per_cuda_block; ++i) {
                tmp_shared[threadIdx.y-1][j][i][threadIdx.x] = tmp[j][i];
                if constexpr (has_fusion) {
                    if (use_gate) {
                        tmp_shared_gate[threadIdx.y-1][j][i][threadIdx.x] = tmp_gate[j][i];
                    }
                }
            }
        }
    }
    __syncthreads();
    if (threadIdx.y > 0) {
        return;
    }

    dst += sample_dst*stride_sample_dst + channel_dst*stride_channel_dst + row0;

    // sum up partial sums and write back result
#pragma unroll
    for (int j = 0; j < ncols_dst; ++j) {
#pragma unroll
        for (int i = 0; i < rows_per_cuda_block; ++i) {
#pragma unroll
            for (int l = 0; l < nwarps-1; ++l) {
                tmp[j][i] += tmp_shared[l][j][i][threadIdx.x];
                if constexpr (has_fusion) {
                    if (use_gate) {
                        tmp_gate[j][i] += tmp_shared_gate[l][j][i][threadIdx.x];
                    }
                }
            }
            tmp[j][i] = warp_reduce_sum<warp_size>(tmp[j][i]);
            if constexpr (has_fusion) {
                if (use_gate) {
                    tmp_gate[j][i] = warp_reduce_sum<warp_size>(tmp_gate[j][i]);
                }
            }

            if (threadIdx.x == i && (rows_per_cuda_block == 1 || uint32_t(row0 + i) < stride_col_dst)) {
                float result = tmp[j][i];
                if constexpr (has_fusion) {
                    if constexpr (type == SN_TYPE_NVFP4) {
                        result *= x_scales;
                    }
                    result += x_biases[j];
                    if (use_gate) {
                        float gate_value = tmp_gate[j][i];
                        if constexpr (type == SN_TYPE_NVFP4) {
                            gate_value *= gate_scales;
                        }
                        gate_value += gate_biases[j];
                        switch (active_glu) {
                            case SN_GLU_OP_SWIGLU:
                                result *= sn_cuda_op_silu_single(gate_value);
                                break;
                            case SN_GLU_OP_GEGLU:
                                result *= sn_cuda_op_gelu_single(gate_value);
                                break;
                            case SN_GLU_OP_SWIGLU_OAI:
                                result = sn_cuda_op_swiglu_oai_single(gate_value, result);
                                break;
                            case SN_GLU_OP_SWIGLU_CLAMP:
                                result = sn_cuda_op_swiglu_clamp_single(gate_value, result, glu_limit);
                                break;
                            default:
                                result = result * gate_value;
                                break;
                        }
                    }
                }
                dst[j*stride_col_dst + i] = result;
            }
        }
    }

    if constexpr (!has_fusion) {
        SN_UNUSED_VARS(use_gate, use_bias, use_gate_bias, use_scale, use_gate_scale, active_glu, glu_limit, gate_bias, x_bias, x_scale, gate_scale, tmp_gate);
    }
    if constexpr (type != SN_TYPE_NVFP4) {
        SN_UNUSED_VARS(use_scale, use_gate_scale, x_scale, gate_scale, x_scales, gate_scales);
    }
}

// Dedicated MoE multi-token kernel.
// Grid: (ceil(nrows_x / c_rows_per_block), nchannels_dst)
// Block: (warp_size, ncols_dst) - each warp handles one token independently.
// No shared memory reduction needed since each warp works alone.
template <sn_type type, int c_rows_per_block, bool has_fusion = false>
__launch_bounds__(get_mmvq_mmid_max_batch_for_device<type>()*sn_cuda_get_physical_warp_size(), 1)
static __global__ void mul_mat_vec_q_moe(
        const void * vx_ptr, const void * vy_ptr, const int32_t * ids_ptr, const sn_cuda_mm_fusion_args_device fusion,
        float * dst_ptr,
        const uint32_t ncols_x, const uint3 nchannels_y, const uint32_t nrows_x,
        const uint32_t stride_row_x, const uint32_t stride_col_y, uint32_t stride_col_dst,
        const uint32_t stride_channel_x, const uint32_t stride_channel_y, const uint32_t stride_channel_dst,
        const uint32_t ncols_dst, const uint32_t ids_stride) {
    const void    * SN_CUDA_RESTRICT vx  = vx_ptr;
    const void    * SN_CUDA_RESTRICT vy  = vy_ptr;
    const int32_t * SN_CUDA_RESTRICT ids = ids_ptr;
    float         * SN_CUDA_RESTRICT dst = dst_ptr;

    constexpr int qk  = sn_cuda_type_traits<type>::qk;
    constexpr int qi  = sn_cuda_type_traits<type>::qi;
    constexpr int vdr = get_vdr_mmvq(type);
    constexpr int warp_size = sn_cuda_get_physical_warp_size();

    constexpr vec_dot_q_cuda_t vec_dot_q_cuda = get_vec_dot_q_cuda(type);

    const bool shared_expert = has_fusion && fusion.shared_up && blockIdx.y == gridDim.y - 1;
    if (shared_expert) {
        vx = fusion.shared_up;
        dst = fusion.shared_dst;
        stride_col_dst = fusion.shared_stride_col_dst;
    }

    // fuse gate, bias, scales, and glu_op into the up projection
    bool use_gate = false;
    const void  * vgate      = nullptr;
    const float * x_bias     = nullptr;
    const float * gate_bias  = nullptr;
    const float * x_scale    = nullptr;
    const float * gate_scale = nullptr;
    sn_glu_op   active_glu = SN_GLU_OP_SWIGLU;
    float         glu_limit  = 0.0f;

    if constexpr (has_fusion) {
        use_gate   = fusion.gate != nullptr;
        vgate      = shared_expert ? fusion.shared_gate : fusion.gate;
        x_bias     = (const float *) fusion.x_bias;
        gate_bias  = (const float *) fusion.gate_bias;
        active_glu = fusion.glu_op;
        glu_limit  = fusion.glu_limit;
        if constexpr (type == SN_TYPE_NVFP4) {
            x_scale    = (const float *) fusion.x_scale;
            gate_scale = (const float *) fusion.gate_scale;
        }
    }

    const uint32_t token_idx   = threadIdx.y;
    const int      row0        = c_rows_per_block*blockIdx.x;
    const int      blocks_per_row_x = ncols_x / qk;
    constexpr int  blocks_per_iter  = vdr * warp_size / qi;

    const uint32_t channel_dst = shared_expert ? 0 : blockIdx.y;

    if (token_idx >= ncols_dst) {
        return;
    }

    sn_cuda_pdl_sync();
    const uint32_t channel_x = shared_expert ? 0 : ids[channel_dst + token_idx * ids_stride];
    const uint32_t channel_y = fastmodulo(channel_dst, nchannels_y);

    const block_q8_1 * y = ((const block_q8_1 *) vy) + channel_y*stride_channel_y + token_idx*stride_col_y;
    int kbx_offset  = channel_x*stride_channel_x + row0*stride_row_x;
    if (!shared_expert && fusion.expert_ptrs != nullptr) {
        // 专家指针表已经定位到 (layer, expert)：只保留专家内部的行偏移。
        vx = fusion.expert_ptrs[channel_x];
        kbx_offset = row0*stride_row_x;
    }

    // partial sum for each thread
    float tmp[c_rows_per_block] = {0.0f};
    float tmp_gate[c_rows_per_block] = {0.0f};

    for (int kbx = threadIdx.x / (qi/vdr); kbx < blocks_per_row_x; kbx += blocks_per_iter) {
        const int kby = kbx * (qk/QK8_1);
        const int kqs = vdr * (threadIdx.x % (qi/vdr));

#pragma unroll
        for (int i = 0; i < c_rows_per_block; ++i) {
            tmp[i] += vec_dot_q_cuda(vx, &y[kby], kbx_offset + i*stride_row_x + kbx, kqs);
            if constexpr (has_fusion) {
                if (use_gate) {
                    tmp_gate[i] += vec_dot_q_cuda(vgate, &y[kby], kbx_offset + i*stride_row_x + kbx, kqs);
                }
            }
        }
    }

    sn_cuda_pdl_lc();

    // Warp-level reduction only - no shared memory needed
#pragma unroll
    for (int i = 0; i < c_rows_per_block; ++i) {
        tmp[i] = warp_reduce_sum<warp_size>(tmp[i]);
        if constexpr (has_fusion) {
            if (use_gate) {
                tmp_gate[i] = warp_reduce_sum<warp_size>(tmp_gate[i]);
            }
        }
    }

    // Write results
    if (threadIdx.x < c_rows_per_block && (c_rows_per_block == 1 || uint32_t(row0 + threadIdx.x) < nrows_x)) {
        float result = tmp[threadIdx.x];
        if constexpr (has_fusion) {
            const uint32_t bias_idx = channel_x*stride_channel_dst + row0 + threadIdx.x;

            if constexpr (type == SN_TYPE_NVFP4) {
                if (x_scale) {
                    result *= x_scale[channel_x];
                }
            }
            if (x_bias) {
                result += x_bias[bias_idx];
            }
            if (use_gate) {
                float gate_value = tmp_gate[threadIdx.x];
                if constexpr (type == SN_TYPE_NVFP4) {
                    if (gate_scale) {
                        gate_value *= gate_scale[channel_x];
                    }
                }
                if (gate_bias) {
                    gate_value += gate_bias[bias_idx];
                }
                switch (active_glu) {
                    case SN_GLU_OP_SWIGLU:
                        result *= sn_cuda_op_silu_single(gate_value);
                        break;
                    case SN_GLU_OP_GEGLU:
                        result *= sn_cuda_op_gelu_single(gate_value);
                        break;
                    case SN_GLU_OP_SWIGLU_OAI:
                        result = sn_cuda_op_swiglu_oai_single(gate_value, result);
                        break;
                    case SN_GLU_OP_SWIGLU_CLAMP:
                        result = sn_cuda_op_swiglu_clamp_single(gate_value, result, glu_limit);
                        break;
                    default:
                        result = result * gate_value;
                        break;
                }
            }
        }
        dst[channel_dst*stride_channel_dst + token_idx*stride_col_dst + row0 + threadIdx.x] = result;
    }

    if constexpr (!has_fusion) {
        SN_UNUSED_VARS(use_gate, tmp_gate, vgate, x_bias, gate_bias, active_glu, glu_limit, x_scale, gate_scale);
    } else if constexpr (type != SN_TYPE_NVFP4) {
        SN_UNUSED_VARS(x_scale, gate_scale);
    }
}

template<sn_type type>
static std::pair<dim3, dim3> calc_launch_params(
        const int ncols_dst, const int nrows_x, const int nchannels_dst, const int nsamples_or_ntokens,
        const int warp_size, const mmvq_parameter_table_id table_id, const bool small_k = false, const bool halve_iters = false) {
    const int nwarps = calc_nwarps(type, ncols_dst, table_id, small_k, halve_iters);
    const int rpb = calc_rows_per_block(type, ncols_dst, table_id, small_k, nwarps);
    const int64_t nblocks = (nrows_x + rpb - 1) / rpb;
    const dim3 block_nums(nblocks, nchannels_dst, nsamples_or_ntokens);
    const dim3 block_dims(warp_size, nwarps, 1);
    return {block_nums, block_dims};
}

template<sn_type type, int c_ncols_dst, bool small_k = false, bool halve_iters = false>
static void mul_mat_vec_q_switch_fusion(
        const void * vx, const void * vy, const int32_t * ids, const sn_cuda_mm_fusion_args_device fusion, float * dst,
        const uint32_t ncols_x, const uint3 nchannels_y, const uint32_t stride_row_x, const uint32_t stride_col_y,
        const uint32_t stride_col_dst, const uint3 channel_ratio, const uint32_t stride_channel_x,
        const uint32_t stride_channel_y, const uint32_t stride_channel_dst, const uint3 sample_ratio,
        const uint32_t stride_sample_x, const uint32_t stride_sample_y, const uint32_t stride_sample_dst,
        const dim3 & block_nums, const dim3 & block_dims, const int nbytes_shared,
        const uint32_t ids_stride, cudaStream_t stream) {

    const bool has_fusion = fusion.gate != nullptr || fusion.x_bias != nullptr || fusion.gate_bias != nullptr ||
                            fusion.x_scale != nullptr || fusion.gate_scale != nullptr;
    if constexpr (c_ncols_dst == 1) {
        if (has_fusion) {
            const sn_cuda_kernel_launch_params launch_params = sn_cuda_kernel_launch_params(block_nums, block_dims, nbytes_shared, stream);
            sn_cuda_kernel_launch(mul_mat_vec_q<type, c_ncols_dst, true, small_k, halve_iters>, launch_params,
                 vx, vy, ids, fusion, dst, ncols_x, nchannels_y, stride_row_x, stride_col_y, stride_col_dst,
                 channel_ratio, stride_channel_x, stride_channel_y, stride_channel_dst,
                 sample_ratio, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride);
            return;
        }
    }

    SN_ASSERT(!has_fusion && "fusion only supported for ncols_dst=1");

    const sn_cuda_kernel_launch_params launch_params = sn_cuda_kernel_launch_params(block_nums, block_dims, nbytes_shared, stream);
    sn_cuda_kernel_launch(mul_mat_vec_q<type, c_ncols_dst, false, small_k, halve_iters>, launch_params,
        vx, vy, ids, fusion, dst, ncols_x, nchannels_y, stride_row_x, stride_col_y, stride_col_dst,
        channel_ratio, stride_channel_x, stride_channel_y, stride_channel_dst,
        sample_ratio, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride);
}

template <sn_type type>
static void mul_mat_vec_q_moe_launch(
        const void * vx, const void * vy, const int32_t * ids, const sn_cuda_mm_fusion_args_device fusion, float * dst,
        const uint32_t ncols_x, const uint3 nchannels_y, const uint32_t nrows_x,
        const uint32_t stride_row_x, const uint32_t stride_col_y, const uint32_t stride_col_dst,
        const uint32_t stride_channel_x, const uint32_t stride_channel_y, const uint32_t stride_channel_dst,
        const uint32_t ncols_dst, const uint32_t ids_stride,
        const int warp_size, const int nchannels_dst, cudaStream_t stream) {

    constexpr int rows_per_block = 2; // 2 gives best perf based on tuning
    const int64_t nblocks_rows = (nrows_x + rows_per_block - 1) / rows_per_block;
    const dim3 block_nums(nblocks_rows, nchannels_dst + (fusion.shared_up != nullptr));
    const dim3 block_dims(warp_size, ncols_dst);
    const sn_cuda_kernel_launch_params launch_params = sn_cuda_kernel_launch_params(block_nums, block_dims, 0, stream);

    const bool has_fusion = fusion.gate != nullptr || fusion.x_bias != nullptr || fusion.gate_bias != nullptr ||
                            fusion.x_scale != nullptr || fusion.gate_scale != nullptr;

    if (has_fusion) {
        sn_cuda_kernel_launch(mul_mat_vec_q_moe<type, rows_per_block, true>, launch_params,
            vx, vy, ids, fusion, dst, ncols_x, nchannels_y, nrows_x,
            stride_row_x, stride_col_y, stride_col_dst,
            stride_channel_x, stride_channel_y, stride_channel_dst,
            ncols_dst, ids_stride);
    } else {
        sn_cuda_kernel_launch(mul_mat_vec_q_moe<type, rows_per_block, false>, launch_params,
            vx, vy, ids, fusion, dst, ncols_x, nchannels_y, nrows_x,
            stride_row_x, stride_col_y, stride_col_dst,
            stride_channel_x, stride_channel_y, stride_channel_dst,
            ncols_dst, ids_stride);
    }
}

template <sn_type type>
static void mul_mat_vec_q_switch_ncols_dst(
        const void * vx, const void * vy, const int32_t * ids, const sn_cuda_mm_fusion_args_device fusion, float * dst,
        const int ncols_x, const int nrows_x, const int ncols_dst,
        const int stride_row_x, const int stride_col_y, const int stride_col_dst,
        const int nchannels_x, const int nchannels_y, const int nchannels_dst,
        const int stride_channel_x, const int stride_channel_y, const int stride_channel_dst,
        const int nsamples_x, const int nsamples_dst, const int stride_sample_x, const int stride_sample_y, const int stride_sample_dst,
        const int ids_stride, cudaStream_t stream) {

    SN_ASSERT(ncols_x % sn_blck_size(type) == 0);
    SN_ASSERT(ncols_dst <= MMVQ_MAX_BATCH_SIZE);

    const uint3 nchannels_y_fd   = ids ? init_fastdiv_values(nchannels_y) : make_uint3(0, 0, 0);
    const uint3 channel_ratio_fd = ids ? make_uint3(0, 0, 0)              : init_fastdiv_values(nchannels_dst / nchannels_x);
    const uint3 sample_ratio_fd  = init_fastdiv_values(nsamples_dst  / nsamples_x);

    const int device = sn_cuda_get_device();
    const int                     cc        = sn_cuda_info().devices[device].cc;
    const int warp_size = sn_cuda_info().devices[device].warp_size;
    const mmvq_parameter_table_id table_id  = get_device_table_id(cc);

    const bool has_ids = ids != nullptr;

    // How the K loop divides up at the baseline block width, both decisions below use these.
    constexpr int qk                    = sn_cuda_type_traits<type>::qk;
    constexpr int qi                    = sn_cuda_type_traits<type>::qi;
    constexpr int vdr                   = get_vdr_mmvq(type);
    const int     blocks_per_row_x      = ncols_x / qk;
    const int     blocks_per_iter_1warp = vdr * warp_size / qi;

    const auto should_use_small_k = [&](int c_ncols_dst) {
        // When K is small, increase rows_per_block to match nwarps so each warp has more work to do
        // Trigger when the full thread block covers all K blocks in a single loop iteration and few threads remain idle.
        const int  nwarps = calc_nwarps(type, c_ncols_dst, table_id);
        bool       use    = nwarps > 1 && blocks_per_row_x < nwarps * blocks_per_iter_1warp;

        constexpr std::array<sn_type, 2> iq_slow_turing = {
            SN_TYPE_IQ3_XXS,
            SN_TYPE_IQ3_S,
        };
        constexpr std::array<sn_type, 8> iq_slow_other = {
            SN_TYPE_IQ1_S, SN_TYPE_IQ1_M,   SN_TYPE_IQ2_XXS, SN_TYPE_IQ2_XS,
            SN_TYPE_IQ2_S, SN_TYPE_IQ3_XXS, SN_TYPE_IQ3_S,   SN_TYPE_IQ4_XS,
        };
        constexpr std::array<sn_type, 3> slow_pascal = {
            SN_TYPE_IQ3_S,
            SN_TYPE_Q2_K,
            SN_TYPE_Q3_K,
        };

        const bool is_nvidia_turing_plus  = SN_CUDA_CC_IS_NVIDIA(cc) && cc >= SN_CUDA_CC_TURING;
        const bool is_nvidia_pascal_older = SN_CUDA_CC_IS_NVIDIA(cc) && cc < SN_CUDA_CC_VOLTA;

        if (is_nvidia_turing_plus) {
            if (ncols_dst == 1 &&
                    std::find(iq_slow_turing.begin(), iq_slow_turing.end(), type) != iq_slow_turing.end()) {
                use = false;
            }
        } else if ((ncols_dst == 1 && std::find(iq_slow_other.begin(), iq_slow_other.end(), type) != iq_slow_other.end()) ||
                (is_nvidia_pascal_older && std::find(slow_pascal.begin(), slow_pascal.end(), type) != slow_pascal.end()) ||
                SN_CUDA_CC_IS_RDNA(cc)) {
            use = false;
        }

        return use;
    };

    // Whether doubling nwarps pays off on the ncols_dst == 1 path, where K sets the K loop trip count.
    const auto should_halve_iters = [&] {
        if (table_id != MMVQ_PARAMETERS_GB10) {
            return false;
        }

        // Expert rows are gathered per token, so a wider block adds reduction work without reuse.
        if (has_ids) {
            return false;
        }

        const int blocks_per_iter = calc_nwarps(type, 1, table_id) * blocks_per_iter_1warp;
        const int iters           = (blocks_per_row_x + blocks_per_iter - 1) /  blocks_per_iter;
        const int iters_wide      = (blocks_per_row_x + blocks_per_iter * 2 - 1) / (blocks_per_iter * 2);

        // An odd trip count leaves half the wider block idle for its last iteration, that tail is
        // only affordable once the loop is long enough to dilute it to an eighth of the work (observation).
        const int idle = iters_wide * 2 - iters;

        return idle * 8 <= iters_wide * 2;
    };

    if (has_ids && ncols_dst > 1) {
        // Multi-token MUL_MAT_ID path - dedicated MoE kernel
        mul_mat_vec_q_moe_launch<type>(
            vx, vy, ids, fusion, dst, ncols_x, nchannels_y_fd, nrows_x,
            stride_row_x, stride_col_y, stride_col_dst,
            stride_channel_x, stride_channel_y, stride_channel_dst,
            ncols_dst, ids_stride, warp_size, nchannels_dst, stream);
        return;
    }

    switch (ncols_dst) {
        case 1: {
            // static, else MSVC lambda capture breaks the constexpr uses below
            static constexpr int c_ncols_dst = 1;

            // Tag types keep the flags compile-time, so __launch_bounds__ matches what is launched.
            const auto launch = [&](auto small_k_tag, auto halve_iters_tag) {
                constexpr bool c_small_k = decltype(small_k_tag)::value;
                // Types the table does not promote would compile a second, identical kernel.
                constexpr bool c_promoted =
                    calc_nwarps(type, c_ncols_dst, MMVQ_PARAMETERS_GB10, false, true) !=
                    calc_nwarps(type, c_ncols_dst, MMVQ_PARAMETERS_GB10, false, false);

                constexpr bool c_halve_iters = decltype(halve_iters_tag)::value && c_promoted;

                const std::pair<dim3, dim3> dims = calc_launch_params<type>(c_ncols_dst, nrows_x, nchannels_dst + (fusion.shared_up != nullptr),
                                                                              nsamples_dst, warp_size, table_id, c_small_k, c_halve_iters);
                mul_mat_vec_q_switch_fusion<type, c_ncols_dst, c_small_k, c_halve_iters>(
                    vx, vy, ids, fusion, dst, ncols_x, nchannels_y_fd, stride_row_x, stride_col_y, stride_col_dst,
                    channel_ratio_fd, stride_channel_x, stride_channel_y, stride_channel_dst, sample_ratio_fd,
                    stride_sample_x, stride_sample_y, stride_sample_dst, dims.first, dims.second, 0, ids_stride,
                    stream);
            };

            if (should_use_small_k(c_ncols_dst)) {
                launch(std::true_type{},  std::false_type{});
            } else if (should_halve_iters()) {
                launch(std::false_type{}, std::true_type{});
            } else {
                launch(std::false_type{}, std::false_type{});
            }
        } break;
        case 2: {
            constexpr int c_ncols_dst = 2;
            std::pair<dim3, dim3> dims = calc_launch_params<type>(c_ncols_dst, nrows_x, nchannels_dst, nsamples_dst, warp_size, table_id);
            mul_mat_vec_q_switch_fusion<type, c_ncols_dst>(vx, vy, ids, fusion, dst, ncols_x, nchannels_y_fd, stride_row_x, stride_col_y, stride_col_dst,
                 channel_ratio_fd, stride_channel_x, stride_channel_y, stride_channel_dst,
                 sample_ratio_fd, stride_sample_x, stride_sample_y, stride_sample_dst,
                 dims.first, dims.second, 0, ids_stride, stream);
        } break;
        case 3: {
            constexpr int c_ncols_dst = 3;
            std::pair<dim3, dim3> dims = calc_launch_params<type>(c_ncols_dst, nrows_x, nchannels_dst, nsamples_dst, warp_size, table_id);
            mul_mat_vec_q_switch_fusion<type, c_ncols_dst>(vx, vy, ids, fusion, dst, ncols_x, nchannels_y_fd, stride_row_x, stride_col_y, stride_col_dst,
                 channel_ratio_fd, stride_channel_x, stride_channel_y, stride_channel_dst,
                 sample_ratio_fd, stride_sample_x, stride_sample_y, stride_sample_dst,
                 dims.first, dims.second, 0, ids_stride, stream);
        } break;
        case 4: {
            constexpr int c_ncols_dst = 4;
            std::pair<dim3, dim3> dims = calc_launch_params<type>(c_ncols_dst, nrows_x, nchannels_dst, nsamples_dst, warp_size, table_id);
            mul_mat_vec_q_switch_fusion<type, c_ncols_dst>(vx, vy, ids, fusion, dst, ncols_x, nchannels_y_fd, stride_row_x, stride_col_y, stride_col_dst,
                 channel_ratio_fd, stride_channel_x, stride_channel_y, stride_channel_dst,
                 sample_ratio_fd, stride_sample_x, stride_sample_y, stride_sample_dst,
                 dims.first, dims.second, 0, ids_stride, stream);
        } break;
        case 5: {
            constexpr int c_ncols_dst = 5;
            std::pair<dim3, dim3> dims = calc_launch_params<type>(c_ncols_dst, nrows_x, nchannels_dst, nsamples_dst, warp_size, table_id);
            mul_mat_vec_q_switch_fusion<type, c_ncols_dst>(vx, vy, ids, fusion, dst, ncols_x, nchannels_y_fd, stride_row_x, stride_col_y, stride_col_dst,
                 channel_ratio_fd, stride_channel_x, stride_channel_y, stride_channel_dst,
                 sample_ratio_fd, stride_sample_x, stride_sample_y, stride_sample_dst,
                 dims.first, dims.second, 0, ids_stride, stream);
        } break;
        case 6: {
            constexpr int c_ncols_dst = 6;
            std::pair<dim3, dim3> dims = calc_launch_params<type>(c_ncols_dst, nrows_x, nchannels_dst, nsamples_dst, warp_size, table_id);
            mul_mat_vec_q_switch_fusion<type, c_ncols_dst>(vx, vy, ids, fusion, dst, ncols_x, nchannels_y_fd, stride_row_x, stride_col_y, stride_col_dst,
                 channel_ratio_fd, stride_channel_x, stride_channel_y, stride_channel_dst,
                 sample_ratio_fd, stride_sample_x, stride_sample_y, stride_sample_dst,
                 dims.first, dims.second, 0, ids_stride, stream);
        } break;
        case 7: {
            constexpr int c_ncols_dst = 7;
            std::pair<dim3, dim3> dims = calc_launch_params<type>(c_ncols_dst, nrows_x, nchannels_dst, nsamples_dst, warp_size, table_id);
            mul_mat_vec_q_switch_fusion<type, c_ncols_dst>(vx, vy, ids, fusion, dst, ncols_x, nchannels_y_fd, stride_row_x, stride_col_y, stride_col_dst,
                 channel_ratio_fd, stride_channel_x, stride_channel_y, stride_channel_dst,
                 sample_ratio_fd, stride_sample_x, stride_sample_y, stride_sample_dst,
                 dims.first, dims.second, 0, ids_stride, stream);
        } break;
        case 8: {
            constexpr int c_ncols_dst = 8;
            std::pair<dim3, dim3> dims = calc_launch_params<type>(c_ncols_dst, nrows_x, nchannels_dst, nsamples_dst, warp_size, table_id);
            mul_mat_vec_q_switch_fusion<type, c_ncols_dst>(vx, vy, ids, fusion, dst, ncols_x, nchannels_y_fd, stride_row_x, stride_col_y, stride_col_dst,
                 channel_ratio_fd, stride_channel_x, stride_channel_y, stride_channel_dst,
                 sample_ratio_fd, stride_sample_x, stride_sample_y, stride_sample_dst,
                 dims.first, dims.second, 0, ids_stride, stream);
        } break;
        default:
            SN_ABORT("fatal error");
    }
}
static void mul_mat_vec_q_switch_type(
        const void * vx, const sn_type type_x, const void * vy, const int32_t * ids, const sn_cuda_mm_fusion_args_device fusion, float * dst,
        const int ncols_x, const int nrows_x, const int ncols_dst,
        const int stride_row_x, const int stride_col_y, const int stride_col_dst,
        const int nchannels_x, const int nchannels_y, const int nchannels_dst,
        const int stride_channel_x, const int stride_channel_y, const int stride_channel_dst,
        const int nsamples_x, const int nsamples_dst, const int stride_sample_x, const int stride_sample_y, const int stride_sample_dst,
        const int ids_stride, cudaStream_t stream) {
    switch (type_x) {
        case SN_TYPE_Q1_0:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_Q1_0>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_PTQ1_0:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_PTQ1_0>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_Q2_0:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_Q2_0>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_Q4_0:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_Q4_0>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_Q4_1:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_Q4_1>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_Q5_0:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_Q5_0>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_Q5_1:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_Q5_1>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_Q8_0:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_Q8_0>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_MXFP4:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_MXFP4>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_NVFP4:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_NVFP4>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_Q2_K:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_Q2_K>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_Q3_K:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_Q3_K>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_Q4_K:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_Q4_K>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_Q5_K:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_Q5_K>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_Q6_K:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_Q6_K>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_IQ2_XXS:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_IQ2_XXS>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_IQ2_XS:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_IQ2_XS>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_IQ2_S:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_IQ2_S>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_IQ3_XXS:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_IQ3_XXS>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_IQ1_S:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_IQ1_S>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_IQ1_M:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_IQ1_M>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_IQ4_NL:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_IQ4_NL>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_IQ4_XS:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_IQ4_XS>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        case SN_TYPE_IQ3_S:
            mul_mat_vec_q_switch_ncols_dst<SN_TYPE_IQ3_S>
                (vx, vy, ids, fusion, dst, ncols_x, nrows_x, ncols_dst, stride_row_x, stride_col_y, stride_col_dst,
                 nchannels_x, nchannels_y, nchannels_dst, stride_channel_x, stride_channel_y, stride_channel_dst,
                 nsamples_x, nsamples_dst, stride_sample_x, stride_sample_y, stride_sample_dst, ids_stride, stream);
            break;
        default:
            SN_ABORT("fatal error");
    }
}

void sn_cuda_mul_mat_vec_q(
        sn_backend_cuda_context & ctx, const sn_tensor * src0, const sn_tensor * src1, const sn_tensor * ids, sn_tensor * dst,
        const sn_cuda_mm_fusion_args_host * fusion) {
    SN_ASSERT(        src1->type == SN_TYPE_F32);
    SN_ASSERT(        dst->type  == SN_TYPE_F32);
    SN_ASSERT(!ids || ids->type  == SN_TYPE_I32); // Optional, used for batched SN_MUL_MAT_ID.

    SN_TENSOR_BINARY_OP_LOCALS;

    cudaStream_t stream = ctx.stream();

    const size_t ts_src0 = sn_type_size(src0->type);
    const size_t ts_src1 = sn_type_size(src1->type);
    const size_t ts_dst  = sn_type_size(dst->type);

    SN_ASSERT(        nb00       == ts_src0);
    SN_ASSERT(        nb10       == ts_src1);
    SN_ASSERT(        nb0        == ts_dst);
    SN_ASSERT(!ids || ids->nb[0] == sn_type_size(ids->type));

    SN_ASSERT(!ids || ne12 <= MMVQ_MAX_BATCH_SIZE);

    const float   * src1_d =       (const float   *) src1->data;
    const int32_t *  ids_d = ids ? (const int32_t *)  ids->data : nullptr;
    float         *  dst_d =       (float         *)  dst->data;

    sn_cuda_mm_fusion_args_device fusion_local{};

    if (fusion) {
        const int cc = sn_cuda_info().devices[sn_cuda_get_device()].cc;
        SN_ASSERT( !ids || dst->ne[2] <= get_mmvq_mmid_max_batch(src0->type, cc));
        SN_ASSERT(  ids || dst->ne[1] == 1);
        // Scale fusion is only allowed for NVFP4 currently as the cost of checking this at run-time in the prologue is
        // non-negligible for some models such as gpt-oss-20b
        SN_ASSERT((fusion->x_scale == nullptr && fusion->gate_scale == nullptr) || src0->type == SN_TYPE_NVFP4);

        if (fusion->shared_up) {
            SN_ASSERT(ids && fusion->gate && fusion->shared_gate && fusion->shared_dst);
            SN_ASSERT(!fusion->x_bias && !fusion->gate_bias && !fusion->x_scale && !fusion->gate_scale);
            SN_ASSERT(ne11 == 1 && ne03 == 1 && ne13 == 1);
            SN_ASSERT(fusion->shared_up->type == src0->type && fusion->shared_gate->type == src0->type);
            SN_ASSERT(sn_are_same_shape(fusion->shared_up, fusion->shared_gate));
            SN_ASSERT(sn_is_contiguous(fusion->shared_up) && sn_is_contiguous(fusion->shared_gate));
            SN_ASSERT(fusion->shared_up->ne[0] == ne00 && fusion->shared_up->ne[1] == ne01);
            SN_ASSERT(fusion->shared_up->nb[1] == nb01 && sn_is_matrix(fusion->shared_up));
            SN_ASSERT(fusion->shared_dst->type == SN_TYPE_F32 && sn_is_contiguous(fusion->shared_dst));
            SN_ASSERT(fusion->shared_dst->ne[0] == ne0 && fusion->shared_dst->ne[1] == ne2);
            fusion_local.shared_up   = fusion->shared_up->data;
            fusion_local.shared_gate = fusion->shared_gate->data;
            fusion_local.shared_dst  = (float *) fusion->shared_dst->data;
            fusion_local.shared_stride_col_dst = fusion->shared_dst->nb[1] / ts_dst;
        }

        if (fusion->x_bias) {
            SN_ASSERT(fusion->x_bias->type == SN_TYPE_F32);
            SN_ASSERT(fusion->x_bias->ne[0] == dst->ne[0]);
            SN_ASSERT(!ids || fusion->x_bias->ne[1] == src0->ne[2]);
            fusion_local.x_bias = fusion->x_bias->data;
        }
        if (fusion->gate) {
            SN_ASSERT(fusion->gate->type == src0->type && sn_are_same_stride(fusion->gate, src0));
            fusion_local.gate = fusion->gate->data;
        }
        if (fusion->gate_bias) {
            SN_ASSERT(fusion->gate_bias->type == SN_TYPE_F32);
            SN_ASSERT(fusion->gate_bias->ne[0] == dst->ne[0]);
            SN_ASSERT(!ids || fusion->gate_bias->ne[1] == src0->ne[2]);
            fusion_local.gate_bias = fusion->gate_bias->data;
        }
        if (fusion->x_scale) {
            SN_ASSERT(fusion->x_scale->type == SN_TYPE_F32);
            SN_ASSERT(sn_is_contiguous(fusion->x_scale));
            SN_ASSERT(sn_nelements(fusion->x_scale) == (ids ? src0->ne[2] : 1));
            fusion_local.x_scale = fusion->x_scale->data;
        }
        if (fusion->gate_scale) {
            SN_ASSERT(fusion->gate_scale->type == SN_TYPE_F32);
            SN_ASSERT(sn_is_contiguous(fusion->gate_scale));
            SN_ASSERT(sn_nelements(fusion->gate_scale) == (ids ? src0->ne[2] : 1));
            fusion_local.gate_scale = fusion->gate_scale->data;
        }
        fusion_local.glu_op = fusion->glu_op;
        fusion_local.glu_limit = fusion->glu_limit;
    }

    if (ids) {
        fusion_local.expert_ptrs = static_cast<const void * const *>(src0->expert_table);
        if (fusion_local.expert_ptrs != nullptr) {
            SN_ASSERT(src0->ne[2] > 0);
            SN_ASSERT(fusion == nullptr || fusion->gate == nullptr ||
                      fusion->gate->expert_table != nullptr);
            if (fusion != nullptr && fusion->gate != nullptr) {
                fusion_local.gate_expert_ptrs =
                    static_cast<const void * const *>(fusion->gate->expert_table);
            }
        }
    }

    // If src0 is a temporary compute buffer, clear any potential padding.
    if (sn_backend_buffer_get_usage(src0->buffer) == SN_BACKEND_BUFFER_USAGE_COMPUTE) {
        const size_t size_data  = sn_nbytes(src0);
        const size_t size_alloc = sn_backend_buffer_get_alloc_size(src0->buffer, src0);
        if (size_alloc > size_data) {
            SN_ASSERT(sn_is_contiguously_allocated(src0));
            SN_ASSERT(!src0->view_src);
            CUDA_CHECK(cudaMemsetAsync((char *) src0->data + size_data, 0, size_alloc - size_data, stream));
        }
    }

    const int64_t ne10_padded = SN_PAD(ne10, MATRIX_ROW_PADDING);
    sn_cuda_pool_alloc<char> src1_q8_1(ctx.pool(), ne13*ne12 * ne11*ne10_padded * sizeof(block_q8_1)/QK8_1);
    {
        const int64_t s11 = src1->nb[1] / ts_src1;
        const int64_t s12 = src1->nb[2] / ts_src1;
        const int64_t s13 = src1->nb[3] / ts_src1;
        quantize_row_q8_1_cuda(src1_d, src1_q8_1.get(), ne10, s11, s12, s13, ne10_padded, ne11, ne12, ne13, stream);
    }

    const int64_t s01 = src0->nb[1] / ts_src0;
    const int64_t s11 = ne10_padded / QK8_1;
    const int64_t s1  =  dst->nb[1] / ts_dst;
    const int64_t s02 = src0->nb[2] / ts_src0;
    const int64_t s2  =  dst->nb[2] / ts_dst;
    const int64_t s03 = src0->nb[3] / ts_src0;
    const int64_t s3  =  dst->nb[3] / ts_dst;

    const int64_t s12 = ne11*s11;
    const int64_t s13 = ne12*s12;

    // For MUL_MAT_ID the memory layout is different than for MUL_MAT:
    const int64_t ncols_dst          = ids ? ne2  : ne1;
    const int64_t nchannels_y        = ids ? ne11 : ne12;
    const int64_t nchannels_dst      = ids ? ne1  : ne2;
    const int64_t stride_col_dst     = ids ? s2   : s1;
    const int64_t stride_col_y       = ids ? s12  : s11;
    const int64_t stride_channel_dst = ids ? s1   : s2;
    const int64_t stride_channel_y   = ids ? s11  : s12;

    const int64_t ids_stride = ids ? ids->nb[1] / sn_type_size(ids->type) : 0;

    mul_mat_vec_q_switch_type(
        src0->data, src0->type, src1_q8_1.get(), ids_d, fusion_local, dst_d, ne00,
        ne01,              ncols_dst,     s01, stride_col_y,     stride_col_dst,
        ne02, nchannels_y, nchannels_dst, s02, stride_channel_y, stride_channel_dst,
        ne03,              ne3,           s03, s13,              s3,               ids_stride, stream);
}

void sn_cuda_op_mul_mat_vec_q(
    sn_backend_cuda_context & ctx,
    const sn_tensor * src0, const sn_tensor * src1, sn_tensor * dst, const char * src0_dd_i, const float * src1_ddf_i,
    const char * src1_ddq_i, float * dst_dd_i, const int64_t row_low, const int64_t row_high, const int64_t src1_ncols,
    const int64_t src1_padded_row_size, cudaStream_t stream) {

    const int64_t ne00 = src0->ne[0];
    const int64_t row_diff = row_high - row_low;

    const int64_t ne10 = src1->ne[0];
    SN_ASSERT(ne10 % QK8_1 == 0);

    const int64_t ne0 = dst->ne[0];

    int id = sn_cuda_get_device();

    // the main device has a larger memory buffer to hold the results from all GPUs
    // nrows_dst == nrows of the matrix that the kernel writes into
    const int64_t nrows_dst = id == ctx.device ? ne0 : row_diff;

    const int stride_row_x = ne00 / sn_blck_size(src0->type);
    const int stride_col_y = src1_padded_row_size / QK8_1;

    sn_cuda_mm_fusion_args_device fusion_local{};
    mul_mat_vec_q_switch_type(
        src0_dd_i, src0->type, src1_ddq_i, nullptr, fusion_local, dst_dd_i, ne00, row_diff, src1_ncols, stride_row_x, stride_col_y, nrows_dst,
        1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 0, stream);

    SN_UNUSED_VARS(src1, dst, src1_ddf_i, src1_ncols, src1_padded_row_size);
}

// ---- Whole-layer MoE fusion op (SN_OP_MOE_FWD) ----
// One MoE layer used to take 10+ ops (two mul_mat_id, silu, mul, down, weight mul,
// 8 view/add). Here it is two kernels:
//   K1: act[t][e][row] = w_e * silu(gate_e . x) * (up_e . x)
//   K2: out[t][row] = sum_e down_e(row) . act[t][e]
// Each weight is streamed once per forward; the activation stays in a device scratch.
// Activations are quantized to q8_1 in-block (same d = amax/127 convention as
// quantize_q8_1) and the row dot reuses the mmvq vec_dot, so the numerics match the
// per-op path and only the summation order differs.
static __device__ __forceinline__ void moe_q8_1_row(const float * SN_CUDA_RESTRICT x,
                                                    block_q8_1 * SN_CUDA_RESTRICT out, int nqb) {
    const int lane = threadIdx.x & 31;
    for (int b = 0; b < nqb; ++b) {
        const float xi = x[b*QK8_1 + lane];
        float amax = fabsf(xi);
        amax = warp_reduce_max<QK8_1>(amax);
        const float d = amax / 127.0f;
        const int8_t q = amax == 0.0f ? 0 : static_cast<int8_t>(roundf(xi / d));
        const int sum = warp_reduce_sum<QK8_1>(static_cast<int>(q));
        out[b].qs[lane] = q;
        if (lane == 0) {
            out[b].ds = make_half2(d, d * static_cast<float>(sum));
        }
    }
}

// 一整行权重按 16 B 粒度铺进共享内存：冷专家在 mapped-host 上，4 B 分散读会把
// PCIe 请求数放大 4~8 倍，合并成 128 位载入后请求数降到最小。
static __device__ __forceinline__ void moe_stage_row(char * dst, const char * src,
                                                     int row_bytes, int lane) {
    const int chunks = row_bytes >> 4;
    const int4 * s = reinterpret_cast<const int4 *>(src);
    int4       * d = reinterpret_cast<int4 *>(dst);
    for (int i = lane; i < chunks; i += 32) {
        d[i] = s[i];
    }
}

template <sn_type type, int WPB, int T, bool STAGED>
__launch_bounds__(32*WPB)
static __global__ void
moe_gu_kernel(const void * gate_tab, const void * up_tab,
              const float * x_ptr, const int32_t * ids_ptr,
              const float * w_ptr, float * act_ptr,
              const void * sh_gate, const void * sh_up, const void * sh_gate_inp,
              const int K, const int n_ff, const int n_used, const int n_ff_sh) {
    const float   * SN_CUDA_RESTRICT x   = x_ptr;
    const int32_t * SN_CUDA_RESTRICT ids = ids_ptr;
    const float   * SN_CUDA_RESTRICT w   = w_ptr;
    float         * SN_CUDA_RESTRICT act = act_ptr;

    constexpr int qk     = sn_cuda_type_traits<type>::qk;
    constexpr int qi     = sn_cuda_type_traits<type>::qi;
    constexpr int vdr    = get_vdr_mmvq(type);
    constexpr int qi_vdr = qi / vdr;
    constexpr int per_iter = 32 / qi_vdr;
    constexpr int kqb    = qk / QK8_1;
    constexpr int bs     = sn_cuda_type_traits<type>::bs;

    const int lane = threadIdx.x & 31;
    const int warp = threadIdx.x >> 5;
    const int e    = blockIdx.y;
    // grid.y == n_used 时为共享专家槽位：权重是稠密张量，行数按它自己的 n_ff_sh。
    const bool sh_slot = sh_gate != nullptr && e == n_used;
    const int  n_rows  = sh_slot ? n_ff_sh : n_ff;

    // ids / w are laid out [n_used, T]: each token has its own experts and weights.
    const void * const * gtab = reinterpret_cast<const void * const *>(gate_tab);
    const void * const * utab = reinterpret_cast<const void * const *>(up_tab);
    const void * g[T];
    const void * u[T];
    float        we[T];
#pragma unroll
    for (int t = 0; t < T; ++t) {
        if (sh_slot) {
            g[t]  = sh_gate;
            u[t]  = sh_up;
            we[t] = 1.0f;
        } else {
            const int slot = t*n_used + e;
            const int id   = ids[slot];
            g[t]  = gtab[id];
            u[t]  = utab[id];
            we[t] = w[slot];
        }
    }

    const int nblk = K / qk;
    const int nqb  = K / QK8_1;
    [[maybe_unused]] const int row_bytes = nblk * bs;
    float * shact = act + static_cast<size_t>(T)*n_used*n_ff;
    // 共享专家的激活不按路由权重缩放，但保留 [t][row] 的布局。
    float * out_act = sh_slot ? shact : act;

    extern __shared__ char smem[];
    block_q8_1 * xq = reinterpret_cast<block_q8_1 *>(smem);
    for (int t = warp; t < T; t += WPB) {
        moe_q8_1_row(x + static_cast<size_t>(t)*K, xq + static_cast<size_t>(t)*nqb, nqb);
    }
    __syncthreads();

    if (sh_slot && blockIdx.x == 0) {
        // 门控：sigmoid(gate_inp · x)，每个 token 交给一个 warp，结果挂在激活区尾部。
        float * sg = shact + static_cast<size_t>(T)*n_ff_sh;
        const vec_dot_q_cuda_t vd = get_vec_dot_q_cuda(type);
        const int kqsd = vdr * (lane % qi_vdr);
        for (int t = warp; t < T; t += WPB) {
            float s = 0.0f;
            for (int kb = lane / qi_vdr; kb < nblk; kb += per_iter) {
                s += vd(sh_gate_inp, xq + static_cast<size_t>(t)*nqb + kb*kqb, kb, kqsd);
            }
            s = warp_reduce_sum<32>(s);
            if (lane == 0) {
                sg[t] = 1.0f / (1.0f + expf(-s));
            }
        }
    }

    [[maybe_unused]] char * stage = nullptr;
    if constexpr (STAGED) {
        const size_t xq_bytes = static_cast<size_t>(T)*nqb*sizeof(block_q8_1);
        stage = smem + ((xq_bytes + 15) & ~static_cast<size_t>(15)) +
                static_cast<size_t>(warp)*T*2*row_bytes;
    }

    constexpr vec_dot_q_cuda_t vec_dot_q_cuda = get_vec_dot_q_cuda(type);
    const int kqs = vdr * (lane % qi_vdr);

    for (int row = blockIdx.x*WPB + warp; row < n_rows; row += gridDim.x*WPB) {
        float ga[T];
        float ua[T];
#pragma unroll
        for (int t = 0; t < T; ++t) {
            ga[t] = 0.0f;
            ua[t] = 0.0f;
        }
        if constexpr (STAGED) {
            char * sg_stage = stage;
            char * su_stage = stage + static_cast<size_t>(T)*row_bytes;
#pragma unroll
            for (int t = 0; t < T; ++t) {
                moe_stage_row(sg_stage + static_cast<size_t>(t)*row_bytes,
                              static_cast<const char *>(g[t]) + static_cast<size_t>(row)*row_bytes,
                              row_bytes, lane);
                moe_stage_row(su_stage + static_cast<size_t>(t)*row_bytes,
                              static_cast<const char *>(u[t]) + static_cast<size_t>(row)*row_bytes,
                              row_bytes, lane);
            }
            __syncwarp();
            for (int kb = lane / qi_vdr; kb < nblk; kb += per_iter) {
                const int kby = kb*kqb;
#pragma unroll
                for (int t = 0; t < T; ++t) {
                    const block_q8_1 * y = xq + static_cast<size_t>(t)*nqb + kby;
                    ga[t] += vec_dot_q_cuda(sg_stage + static_cast<size_t>(t)*row_bytes, y, kb, kqs);
                    ua[t] += vec_dot_q_cuda(su_stage + static_cast<size_t>(t)*row_bytes, y, kb, kqs);
                }
            }
        } else {
            for (int kb = lane / qi_vdr; kb < nblk; kb += per_iter) {
                const int kbi = row*nblk + kb;
                const int kby = kb*kqb;
#pragma unroll
                for (int t = 0; t < T; ++t) {
                    const block_q8_1 * y = xq + static_cast<size_t>(t)*nqb + kby;
                    ga[t] += vec_dot_q_cuda(g[t], y, kbi, kqs);
                    ua[t] += vec_dot_q_cuda(u[t], y, kbi, kqs);
                }
            }
        }
#pragma unroll
        for (int t = 0; t < T; ++t) {
            const float gv = warp_reduce_sum<32>(ga[t]);
            const float uv = warp_reduce_sum<32>(ua[t]);
            if (lane == 0) {
                const float v = (gv / (1.0f + expf(-gv))) * uv;
                if (sh_slot) {
                    out_act[static_cast<size_t>(t)*n_ff_sh + row] = v;
                } else {
                    out_act[(static_cast<size_t>(t)*n_used + e)*n_ff + row] = we[t] * v;
                }
            }
        }
    }
}

template <sn_type type, int WPB, int T, bool STAGED>
__launch_bounds__(32*WPB)
static __global__ void
moe_dn_kernel(const void * down_tab,
              const float * act_ptr, const int32_t * ids_ptr,
              float * out_ptr,
              const void * sh_down,
              const int n_ff, const int n_embd, const int n_used, const int n_ff_sh) {
    const float   * SN_CUDA_RESTRICT act = act_ptr;
    const int32_t * SN_CUDA_RESTRICT ids = ids_ptr;
    float         * SN_CUDA_RESTRICT out = out_ptr;

    constexpr int qk     = sn_cuda_type_traits<type>::qk;
    constexpr int qi     = sn_cuda_type_traits<type>::qi;
    constexpr int vdr    = get_vdr_mmvq(type);
    constexpr int qi_vdr = qi / vdr;
    constexpr int per_iter = 32 / qi_vdr;
    constexpr int kqb    = qk / QK8_1;
    constexpr int bs     = sn_cuda_type_traits<type>::bs;

    const int lane = threadIdx.x & 31;
    const int warp = threadIdx.x >> 5;

    const bool has_sh  = sh_down != nullptr;
    const int  nblk    = n_ff / qk;
    const int  nqb     = n_ff / QK8_1;
    [[maybe_unused]] const int  row_dn  = nblk * bs;
    const int  nblk_sh = has_sh ? n_ff_sh / qk : 0;
    const int  nqb_sh  = has_sh ? n_ff_sh / QK8_1 : 0;
    [[maybe_unused]] const int  row_sh  = nblk_sh * bs;

    const float * shact = act + static_cast<size_t>(T)*n_used*n_ff;
    const float * sg    = shact + static_cast<size_t>(T)*n_ff_sh;

    extern __shared__ char smem[];
    const size_t aq_bytes    = static_cast<size_t>(T)*n_used*nqb*sizeof(block_q8_1);
    [[maybe_unused]] const size_t aq_sh_bytes = static_cast<size_t>(T)*nqb_sh*sizeof(block_q8_1);
    block_q8_1 * aq    = reinterpret_cast<block_q8_1 *>(smem);
    block_q8_1 * aq_sh = reinterpret_cast<block_q8_1 *>(smem + aq_bytes);
    for (int v = warp; v < T*n_used; v += WPB) {
        moe_q8_1_row(act + static_cast<size_t>(v)*n_ff, aq + static_cast<size_t>(v)*nqb, nqb);
    }
    if (has_sh) {
        for (int t = warp; t < T; t += WPB) {
            moe_q8_1_row(shact + static_cast<size_t>(t)*n_ff_sh,
                         aq_sh + static_cast<size_t>(t)*nqb_sh, nqb_sh);
        }
    }
    __syncthreads();

    [[maybe_unused]] char * stage    = nullptr;
    [[maybe_unused]] char * stage_sh = nullptr;
    if constexpr (STAGED) {
        char * base = smem + ((aq_bytes + aq_sh_bytes + 15) & ~static_cast<size_t>(15));
        stage = base + static_cast<size_t>(warp)*T*n_used*row_dn;
        if (has_sh) {
            stage_sh = base + static_cast<size_t>(WPB)*T*n_used*row_dn +
                       static_cast<size_t>(warp)*T*row_sh;
        }
    }

    constexpr vec_dot_q_cuda_t vec_dot_q_cuda = get_vec_dot_q_cuda(type);
    const int kqs = vdr * (lane % qi_vdr);
    const void * const * dtab = reinterpret_cast<const void * const *>(down_tab);

    // 各专家用同一套 lane→block 划分，所以按 token 线性累加后只需一次 warp 归约。
    for (int row = blockIdx.x*WPB + warp; row < n_embd; row += gridDim.x*WPB) {
        float part[T];
        float part_sh[T];
#pragma unroll
        for (int t = 0; t < T; ++t) {
            part[t] = 0.0f;
            part_sh[t] = 0.0f;
        }
        if constexpr (STAGED) {
            // 本行需要的 n_used*T 条专家行一次铺满：8 条独立流一起发，PCIe 延迟被摊掉。
            for (int e = 0; e < n_used; ++e) {
#pragma unroll
                for (int t = 0; t < T; ++t) {
                    const int slot = t*n_used + e;
                    moe_stage_row(stage + static_cast<size_t>(slot)*row_dn,
                                  static_cast<const char *>(dtab[ids[slot]]) +
                                      static_cast<size_t>(row)*row_dn,
                                  row_dn, lane);
                }
            }
            if (has_sh) {
#pragma unroll
                for (int t = 0; t < T; ++t) {
                    moe_stage_row(stage_sh + static_cast<size_t>(t)*row_sh,
                                  static_cast<const char *>(sh_down) +
                                      static_cast<size_t>(row)*row_sh,
                                  row_sh, lane);
                }
            }
            __syncwarp();
            for (int e = 0; e < n_used; ++e) {
#pragma unroll
                for (int t = 0; t < T; ++t) {
                    const int slot = t*n_used + e;
                    const block_q8_1 * y = aq + static_cast<size_t>(slot)*nqb;
                    const char * d = stage + static_cast<size_t>(slot)*row_dn;
                    for (int kb = lane / qi_vdr; kb < nblk; kb += per_iter) {
                        part[t] += vec_dot_q_cuda(d, y + kb*kqb, kb, kqs);
                    }
                }
            }
            if (has_sh) {
#pragma unroll
                for (int t = 0; t < T; ++t) {
                    const block_q8_1 * y = aq_sh + static_cast<size_t>(t)*nqb_sh;
                    const char * d = stage_sh + static_cast<size_t>(t)*row_sh;
                    for (int kb = lane / qi_vdr; kb < nblk_sh; kb += per_iter) {
                        part_sh[t] += vec_dot_q_cuda(d, y + kb*kqb, kb, kqs);
                    }
                }
            }
        } else {
            for (int e = 0; e < n_used; ++e) {
#pragma unroll
                for (int t = 0; t < T; ++t) {
                    const int slot = t*n_used + e;
                    const void * d = dtab[ids[slot]];
                    const block_q8_1 * y = aq + static_cast<size_t>(slot)*nqb;
                    for (int kb = lane / qi_vdr; kb < nblk; kb += per_iter) {
                        part[t] += vec_dot_q_cuda(d, y + kb*kqb, row*nblk + kb, kqs);
                    }
                }
            }
            if (has_sh) {
#pragma unroll
                for (int t = 0; t < T; ++t) {
                    const block_q8_1 * y = aq_sh + static_cast<size_t>(t)*nqb_sh;
                    for (int kb = lane / qi_vdr; kb < nblk_sh; kb += per_iter) {
                        part_sh[t] += vec_dot_q_cuda(sh_down, y + kb*kqb, row*nblk_sh + kb, kqs);
                    }
                }
            }
        }
#pragma unroll
        for (int t = 0; t < T; ++t) {
            float v = warp_reduce_sum<32>(part[t]);
            if (has_sh) {
                v += warp_reduce_sum<32>(part_sh[t]) * sg[t];
            }
            if (lane == 0) {
                out[static_cast<size_t>(t)*n_embd + row] = v;
            }
        }
    }
}

template <sn_type type, int T, bool STAGED>
static bool moe_fwd_run(const sn_tensor * dst, cudaStream_t stream,
                        int K, int n_ff, int n_embd, int n_used) {
    const sn_tensor * gate = dst->src[0];
    const sn_tensor * up   = dst->src[1];
    const sn_tensor * down = dst->src[2];
    const sn_tensor * x    = dst->src[3];
    const sn_tensor * ids  = dst->src[4];
    const sn_tensor * w    = dst->src[5];
    const sn_tensor * actt = dst->src[6];

    constexpr int kGuWpb = 4;
    constexpr int kDnWpb = 4;
    const sn_tensor * sh_gate     = dst->src[7];
    const sn_tensor * sh_up       = dst->src[8];
    const sn_tensor * sh_down     = dst->src[9];
    const sn_tensor * sh_gate_inp = dst->src[10];
    const bool has_sh = sh_gate != nullptr;
    const int n_ff_sh = has_sh ? static_cast<int>(sh_gate->ne[1]) : 0;

    const int qk = sn_blck_size(type);
    const int bs = sn_type_size(type);
    const size_t row_gu = static_cast<size_t>(K / qk) * static_cast<size_t>(bs);
    const size_t row_dn = static_cast<size_t>(n_ff / qk) * static_cast<size_t>(bs);
    const size_t row_sh = static_cast<size_t>(n_ff_sh / qk) * static_cast<size_t>(bs);
    const size_t xq_bytes = static_cast<size_t>(T) * (K / QK8_1) * sizeof(block_q8_1);
    const size_t aq_bytes = static_cast<size_t>(T) * n_used * (n_ff / QK8_1) * sizeof(block_q8_1);
    const size_t aq_sh_bytes = static_cast<size_t>(T) * (n_ff_sh / QK8_1) * sizeof(block_q8_1);
    const auto align16 = [](size_t v) { return (v + 15) & ~static_cast<size_t>(15); };

    const size_t smem_gu = STAGED
        ? align16(xq_bytes) + static_cast<size_t>(kGuWpb) * T * 2 * row_gu
        : xq_bytes;
    const size_t smem_dn = STAGED
        ? align16(aq_bytes + aq_sh_bytes) + static_cast<size_t>(kDnWpb) * T * n_used * row_dn +
              static_cast<size_t>(kDnWpb) * T * row_sh
        : aq_bytes + aq_sh_bytes;

    // 超过 48 KB 的动态共享内存需要逐内核显式申请；按层只做一次。
    static size_t gu_smem_set = 0;
    static size_t dn_smem_set = 0;
    if (smem_gu > 48*1024 && smem_gu > gu_smem_set) {
        CUDA_CHECK(cudaFuncSetAttribute(moe_gu_kernel<type, kGuWpb, T, STAGED>,
                                        cudaFuncAttributeMaxDynamicSharedMemorySize,
                                        static_cast<int>(smem_gu)));
        gu_smem_set = smem_gu;
    }
    if (smem_dn > 48*1024 && smem_dn > dn_smem_set) {
        CUDA_CHECK(cudaFuncSetAttribute(moe_dn_kernel<type, kDnWpb, T, STAGED>,
                                        cudaFuncAttributeMaxDynamicSharedMemorySize,
                                        static_cast<int>(smem_dn)));
        dn_smem_set = smem_dn;
    }

    const int n_rows_max = n_ff > n_ff_sh ? n_ff : n_ff_sh;
    const int gu_grid_x = (n_rows_max + kGuWpb - 1) / kGuWpb;
    moe_gu_kernel<type, kGuWpb, T, STAGED>
        <<<dim3(gu_grid_x, n_used + (has_sh ? 1 : 0)), 32*kGuWpb, smem_gu, stream>>>(
        static_cast<const void *>(gate->expert_table),
        static_cast<const void *>(up->expert_table),
        static_cast<const float *>(x->data), static_cast<const int32_t *>(ids->data),
        static_cast<const float *>(w->data), static_cast<float *>(actt->data),
        has_sh ? sh_gate->data : nullptr,
        has_sh ? sh_up->data : nullptr,
        has_sh ? sh_gate_inp->data : nullptr,
        K, n_ff, n_used, n_ff_sh);

    const int dn_blocks = (n_embd + kDnWpb - 1) / kDnWpb;
    moe_dn_kernel<type, kDnWpb, T, STAGED><<<dn_blocks, 32*kDnWpb, smem_dn, stream>>>(
        static_cast<const void *>(down->expert_table),
        static_cast<const float *>(actt->data), static_cast<const int32_t *>(ids->data),
        static_cast<float *>(dst->data),
        has_sh ? sh_down->data : nullptr,
        n_ff, n_embd, n_used, n_ff_sh);
    return true;
}

template <sn_type type, int T>
static bool moe_fwd_launch_t(const sn_tensor * dst, cudaStream_t stream) {
    const int K      = static_cast<int>(dst->src[3]->ne[0]);
    const int n_ff   = static_cast<int>(dst->src[0]->ne[1]);
    const int n_embd = static_cast<int>(dst->src[2]->ne[1]);
    const int n_used = static_cast<int>(dst->src[4]->ne[0]);
    const int n_ff_sh = dst->src[7] != nullptr ? static_cast<int>(dst->src[7]->ne[1]) : 0;
    if (n_used <= 0) {
        return false;
    }

    const int qk = sn_blck_size(type);
    const int bs = sn_type_size(type);
    const size_t row_gu = static_cast<size_t>(K / qk) * static_cast<size_t>(bs);
    const size_t row_dn = static_cast<size_t>(n_ff / qk) * static_cast<size_t>(bs);
    const size_t row_sh = static_cast<size_t>(n_ff_sh / qk) * static_cast<size_t>(bs);
    const size_t xq_bytes = static_cast<size_t>(T) * (K / QK8_1) * sizeof(block_q8_1);
    const size_t aq_bytes = static_cast<size_t>(T) * n_used * (n_ff / QK8_1) * sizeof(block_q8_1);
    const size_t aq_sh_bytes = static_cast<size_t>(T) * (n_ff_sh / QK8_1) * sizeof(block_q8_1);
    const size_t need = xq_bytes + aq_bytes + aq_sh_bytes +
        static_cast<size_t>(4) * T * 2 * row_gu +
        static_cast<size_t>(4) * T * n_used * row_dn +
        static_cast<size_t>(4) * T * row_sh;

    // 只有整行都是 16 B 整数倍时才能做合并载入；共享内存装不下就退回逐块读。
    // SN_MOE_STAGE=0 可关掉合并载入，用于和逐块读做同进程 A/B。
    static const bool stage_enabled = [] {
        const char * v = std::getenv("SN_MOE_STAGE");
        return v == nullptr || std::atoi(v) != 0;
    }();
    const bool staged = stage_enabled && row_gu % 16 == 0 && row_dn % 16 == 0 &&
                        row_sh % 16 == 0 && need <= (96u << 10);
    if (staged) {
        return moe_fwd_run<type, T, true>(dst, stream, K, n_ff, n_embd, n_used);
    }
    return moe_fwd_run<type, T, false>(dst, stream, K, n_ff, n_embd, n_used);
}

template <sn_type type>
static bool moe_fwd_launch(const sn_tensor * dst, cudaStream_t stream) {
    switch (static_cast<int>(dst->src[3]->ne[1])) {
        case 1: return moe_fwd_launch_t<type, 1>(dst, stream);
        case 2: return moe_fwd_launch_t<type, 2>(dst, stream);
        case 3: return moe_fwd_launch_t<type, 3>(dst, stream);
        case 4: return moe_fwd_launch_t<type, 4>(dst, stream);
        default: break;
    }
    return false;
}

bool sn_cuda_moe_fwd_supported(const sn_tensor * dst) {
    const sn_tensor * gate = dst->src[0];
    const sn_tensor * up   = dst->src[1];
    const sn_tensor * down = dst->src[2];
    const sn_tensor * x    = dst->src[3];
    const sn_tensor * ids  = dst->src[4];
    const sn_tensor * w    = dst->src[5];
    if (gate == nullptr || up == nullptr || down == nullptr || x == nullptr || ids == nullptr ||
        w == nullptr || dst->src[6] == nullptr) {
        return false;
    }
    if (x->type != SN_TYPE_F32 || dst->type != SN_TYPE_F32 || ids->type != SN_TYPE_I32 ||
        w->type != SN_TYPE_F32) {
        return false;
    }
    if (gate->expert_table == nullptr || up->expert_table == nullptr ||
        down->expert_table == nullptr) {
        return false;
    }
    if (gate->type != up->type || gate->type != down->type) {
        return false;
    }
    const int64_t T = x->ne[1];
    if (T <= 0 || T > 4) {
        return false;
    }
    const int64_t blck = sn_blck_size(gate->type);
    if (x->ne[0] % QK8_1 != 0 || gate->ne[1] % QK8_1 != 0 ||
        x->ne[0] % blck != 0 || gate->ne[1] % blck != 0) {
        return false;
    }
    // 共享专家与专家权重同类型同分块，才可能走同一套 vec_dot。
    const sn_tensor * sh_gate = dst->src[7];
    if (sh_gate != nullptr) {
        const sn_tensor * sh_up   = dst->src[8];
        const sn_tensor * sh_down = dst->src[9];
        const sn_tensor * sh_gate_inp = dst->src[10];
        if (sh_up == nullptr || sh_down == nullptr || sh_gate_inp == nullptr) {
            return false;
        }
        if (sh_gate->type != gate->type || sh_up->type != gate->type ||
            sh_down->type != gate->type || sh_gate_inp->type != gate->type) {
            return false;
        }
        if (sh_gate->expert_table != nullptr || sh_down->expert_table != nullptr) {
            return false;
        }
        if (sh_gate->ne[0] != x->ne[0] || sh_up->ne[0] != x->ne[0] ||
            sh_up->ne[1] != sh_gate->ne[1] || sh_down->ne[0] != sh_gate->ne[1] ||
            sh_down->ne[1] != x->ne[0] || sh_gate_inp->ne[0] != x->ne[0]) {
            return false;
        }
        if (sh_gate->ne[1] % QK8_1 != 0 || sh_gate->ne[1] % blck != 0) {
            return false;
        }
    }
    switch (gate->type) {
        case SN_TYPE_Q8_0:
        case SN_TYPE_Q4_K:
        case SN_TYPE_Q5_K:
        case SN_TYPE_Q6_K:
            return true;
        default:
            return false;
    }
}

void sn_cuda_moe_fwd(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    cudaStream_t stream = ctx.stream();
    bool launched = false;
    switch (dst->src[0]->type) {
        case SN_TYPE_Q8_0: launched = moe_fwd_launch<SN_TYPE_Q8_0>(dst, stream); break;
        case SN_TYPE_Q4_K: launched = moe_fwd_launch<SN_TYPE_Q4_K>(dst, stream); break;
        case SN_TYPE_Q5_K: launched = moe_fwd_launch<SN_TYPE_Q5_K>(dst, stream); break;
        case SN_TYPE_Q6_K: launched = moe_fwd_launch<SN_TYPE_Q6_K>(dst, stream); break;
        default: break;
    }
    SN_ASSERT(launched);
}
