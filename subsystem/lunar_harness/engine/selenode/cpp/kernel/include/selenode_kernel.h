#pragma once

#ifdef SN_SHARED
#    if defined(_WIN32) && !defined(__MINGW32__)
#        ifdef SN_BUILD
#            define SN_API __declspec(dllexport) extern
#        else
#            define SN_API __declspec(dllimport) extern
#        endif
#    else
#        define SN_API __attribute__ ((visibility ("default"))) extern
#    endif
#else
#    define SN_API extern
#endif

// TODO: support for clang
#ifdef __GNUC__
#    define SN_DEPRECATED(func, hint) func __attribute__((deprecated(hint)))
#elif defined(_MSC_VER)
#    define SN_DEPRECATED(func, hint) __declspec(deprecated(hint)) func
#else
#    define SN_DEPRECATED(func, hint) func
#endif

#ifndef __GNUC__
#    define SN_ATTRIBUTE_FORMAT(...)
#elif defined(__MINGW32__) && !defined(__clang__)
#    define SN_ATTRIBUTE_FORMAT(...) __attribute__((format(gnu_printf, __VA_ARGS__)))
#else
#    define SN_ATTRIBUTE_FORMAT(...) __attribute__((format(printf, __VA_ARGS__)))
#endif

#if defined(_WIN32) && !defined(_WIN32_WINNT)
#    define _WIN32_WINNT 0x0A00
#endif

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>

#define SN_FILE_MAGIC         0x67676d6c // "sn"
#define SN_FILE_VERSION       2

#define SN_QNT_VERSION        2    // bump this on quantization format changes
#define SN_QNT_VERSION_FACTOR 1000 // do not change this

#define SN_MAX_DIMS           4
#define SN_MAX_PARAMS         2048
#define SN_MAX_SRC            10
#define SN_MAX_N_THREADS      512
#define SN_MAX_OP_PARAMS      64

#ifndef SN_MAX_NAME
#   define SN_MAX_NAME        64
#endif

#define SN_DEFAULT_N_THREADS  4
#define SN_DEFAULT_GRAPH_SIZE 2048

#if UINTPTR_MAX == 0xFFFFFFFF
    #define SN_MEM_ALIGN 4
#elif defined(__EMSCRIPTEN__)
// emscripten uses max_align_t == 8, so we need SN_MEM_ALIGN == 8 for 64-bit wasm.
// (for 32-bit wasm, the first conditional is true and SN_MEM_ALIGN stays 4.)
    #define SN_MEM_ALIGN 8
#else
    #define SN_MEM_ALIGN 16
#endif

#define SN_EXIT_SUCCESS 0
#define SN_EXIT_ABORTED 1

// 旋转位置编码的类型位掩码，尚未收敛成 enum。
#define SN_ROPE_TYPE_NORMAL 0
#define SN_ROPE_TYPE_NEOX   2
#define SN_ROPE_TYPE_MROPE  8
#define SN_ROPE_TYPE_VISION 24
#define SN_ROPE_TYPE_IMROPE 40 // binary: 101000

#define SN_MROPE_SECTIONS   4

#define SN_UNUSED(x) (void)(x)
#ifdef __CUDACC__
template<typename... Args>
__host__ __device__ constexpr inline void sn_unused_vars_impl(Args&&...) noexcept {}
#define SN_UNUSED_VARS(...) sn_unused_vars_impl(__VA_ARGS__)
#else
#define SN_UNUSED_VARS(...) do { (void)sizeof((__VA_ARGS__, 0)); } while(0)
#endif // __CUDACC__

#define SN_PAD(x, n) (((x) + (n) - 1) & ~((n) - 1))

#ifndef NDEBUG
#   define SN_UNREACHABLE() do { fprintf(stderr, "statement should be unreachable\n"); abort(); } while(0)
#elif defined(__GNUC__)
#   define SN_UNREACHABLE() __builtin_unreachable()
#elif defined(_MSC_VER)
#   define SN_UNREACHABLE() __assume(0)
#else
#   define SN_UNREACHABLE() ((void) 0)
#endif

#ifdef __cplusplus
#   define SN_NORETURN [[noreturn]]
#elif defined(_MSC_VER)
#   define SN_NORETURN __declspec(noreturn)
#else
#   define SN_NORETURN _Noreturn
#endif

#define SN_ABORT(...) sn_abort(__FILE__, __LINE__, __VA_ARGS__)
#define SN_ASSERT(x) if (!(x)) SN_ABORT("SN_ASSERT(%s) failed", #x)

// used to copy the number of elements and stride in bytes of tensors into local variables.
// main purpose is to reduce code duplication and improve readability.
//
// example:
//
//    SN_TENSOR_LOCALS(int64_t, ne1, src1, ne);
//    SN_TENSOR_LOCALS(size_t,  nb1, src1, nb);
//
#define SN_TENSOR_LOCALS_1(type, prefix, pointer, array) \
    const type prefix##0 = (pointer) ? (pointer)->array[0] : 0; \
    SN_UNUSED(prefix##0);
#define SN_TENSOR_LOCALS_2(type, prefix, pointer, array) \
    SN_TENSOR_LOCALS_1    (type, prefix, pointer, array) \
    const type prefix##1 = (pointer) ? (pointer)->array[1] : 0; \
    SN_UNUSED(prefix##1);
#define SN_TENSOR_LOCALS_3(type, prefix, pointer, array) \
    SN_TENSOR_LOCALS_2    (type, prefix, pointer, array) \
    const type prefix##2 = (pointer) ? (pointer)->array[2] : 0; \
    SN_UNUSED(prefix##2);
#define SN_TENSOR_LOCALS(type, prefix, pointer, array) \
    SN_TENSOR_LOCALS_3  (type, prefix, pointer, array) \
    const type prefix##3 = (pointer) ? (pointer)->array[3] : 0; \
    SN_UNUSED(prefix##3);

#define SN_TENSOR_UNARY_OP_LOCALS \
    SN_TENSOR_LOCALS(int64_t, ne0, src0, ne) \
    SN_TENSOR_LOCALS(size_t,  nb0, src0, nb) \
    SN_TENSOR_LOCALS(int64_t, ne,  dst,  ne) \
    SN_TENSOR_LOCALS(size_t,  nb,  dst,  nb)

#define SN_TENSOR_BINARY_OP_LOCALS \
    SN_TENSOR_LOCALS(int64_t, ne0, src0, ne) \
    SN_TENSOR_LOCALS(size_t,  nb0, src0, nb) \
    SN_TENSOR_LOCALS(int64_t, ne1, src1, ne) \
    SN_TENSOR_LOCALS(size_t,  nb1, src1, nb) \
    SN_TENSOR_LOCALS(int64_t, ne,  dst,  ne) \
    SN_TENSOR_LOCALS(size_t,  nb,  dst,  nb)

#define SN_TENSOR_TERNARY_OP_LOCALS \
    SN_TENSOR_LOCALS(int64_t, ne0, src0, ne) \
    SN_TENSOR_LOCALS(size_t,  nb0, src0, nb) \
    SN_TENSOR_LOCALS(int64_t, ne1, src1, ne) \
    SN_TENSOR_LOCALS(size_t,  nb1, src1, nb) \
    SN_TENSOR_LOCALS(int64_t, ne2, src2, ne) \
    SN_TENSOR_LOCALS(size_t,  nb2, src2, nb) \
    SN_TENSOR_LOCALS(int64_t, ne,  dst,  ne) \
    SN_TENSOR_LOCALS(size_t,  nb,  dst,  nb)

#define SN_TENSOR_BINARY_OP_LOCALS01 \
    SN_TENSOR_LOCALS(int64_t, ne0, src0, ne) \
    SN_TENSOR_LOCALS(size_t,  nb0, src0, nb) \
    SN_TENSOR_LOCALS(int64_t, ne1, src1, ne) \
    SN_TENSOR_LOCALS(size_t,  nb1, src1, nb)

#ifdef  __cplusplus
extern "C" {
#endif

    // Function type used in fatal error callbacks
    typedef void (*sn_abort_callback_t)(const char * error_message);

    // Set the abort callback (passing null will restore original abort functionality: printing a message to stdout)
    // Returns the old callback for chaining
    SN_API sn_abort_callback_t sn_set_abort_callback(sn_abort_callback_t callback);

    SN_NORETURN SN_ATTRIBUTE_FORMAT(3, 4)
    SN_API void sn_abort(const char * file, int line, const char * fmt, ...);

    enum sn_status {
        SN_STATUS_ALLOC_FAILED = -2,
        SN_STATUS_FAILED = -1,
        SN_STATUS_SUCCESS = 0,
        SN_STATUS_ABORTED = 1,
    };

    // get sn_status name string
    SN_API const char * sn_status_to_string(enum sn_status status);

    // ieee 754-2008 half-precision float16
    // todo: make this not an integral type
    typedef uint16_t sn_fp16_t;
    SN_API float       sn_fp16_to_fp32(sn_fp16_t);
    SN_API sn_fp16_t sn_fp32_to_fp16(float);
    SN_API void        sn_fp16_to_fp32_row(const sn_fp16_t *, float *, int64_t);
    SN_API void        sn_fp32_to_fp16_row(const float *, sn_fp16_t *, int64_t);

    // google brain half-precision bfloat16
    typedef struct { uint16_t bits; } sn_bf16_t;
    SN_API sn_bf16_t sn_fp32_to_bf16(float);
    SN_API float       sn_bf16_to_fp32(sn_bf16_t);  // consider just doing << 16
    SN_API void        sn_bf16_to_fp32_row(const sn_bf16_t *, float *, int64_t);
    SN_API void        sn_fp32_to_bf16_row_ref(const float *, sn_bf16_t *, int64_t);
    SN_API void        sn_fp32_to_bf16_row(const float *, sn_bf16_t *, int64_t);

    typedef struct { uint8_t bits; } sn_fp8_e4m3_t;

    struct sn_object;
    struct sn_context;
    struct sn_cgraph;

    // note: always add types at the end of the enum to keep backward compatibility
    enum sn_type {
        SN_TYPE_F32     = 0,
        SN_TYPE_F16     = 1,
        SN_TYPE_Q4_0    = 2,
        SN_TYPE_Q4_1    = 3,
        // SN_TYPE_Q4_2 = 4, support has been removed
        // SN_TYPE_Q4_3 = 5, support has been removed
        SN_TYPE_Q5_0    = 6,
        SN_TYPE_Q5_1    = 7,
        SN_TYPE_Q8_0    = 8,
        SN_TYPE_Q8_1    = 9,
        SN_TYPE_Q2_K    = 10,
        SN_TYPE_Q3_K    = 11,
        SN_TYPE_Q4_K    = 12,
        SN_TYPE_Q5_K    = 13,
        SN_TYPE_Q6_K    = 14,
        SN_TYPE_Q8_K    = 15,
        SN_TYPE_IQ2_XXS = 16,
        SN_TYPE_IQ2_XS  = 17,
        SN_TYPE_IQ3_XXS = 18,
        SN_TYPE_IQ1_S   = 19,
        SN_TYPE_IQ4_NL  = 20,
        SN_TYPE_IQ3_S   = 21,
        SN_TYPE_IQ2_S   = 22,
        SN_TYPE_IQ4_XS  = 23,
        SN_TYPE_I8      = 24,
        SN_TYPE_I16     = 25,
        SN_TYPE_I32     = 26,
        SN_TYPE_I64     = 27,
        SN_TYPE_F64     = 28,
        SN_TYPE_IQ1_M   = 29,
        SN_TYPE_BF16    = 30,
        // SN_TYPE_Q4_0_4_4 = 31, support has been removed from gguf files
        // SN_TYPE_Q4_0_4_8 = 32,
        // SN_TYPE_Q4_0_8_8 = 33,
        SN_TYPE_TQ1_0   = 34,
        SN_TYPE_TQ2_0   = 35,
        // SN_TYPE_IQ4_NL_4_4 = 36,
        // SN_TYPE_IQ4_NL_4_8 = 37,
        // SN_TYPE_IQ4_NL_8_8 = 38,
        SN_TYPE_MXFP4   = 39, // MXFP4 (1 block)
        SN_TYPE_NVFP4   = 40, // NVFP4 (4 blocks, E4M3 scale)
        SN_TYPE_Q1_0    = 41,
        SN_TYPE_Q2_0    = 42,
        SN_TYPE_F8_E4M3 = 43,
        SN_TYPE_PTQ1_0  = 143, // ternary, group 128
        SN_TYPE_COUNT   = 144,
    };

    // [TAG_SN_PREC]
    // this enum is used to declare the allowed numerical precision/data-types types that can be used during the compute of an op
    // the declared types can be:
    //  - result accumulation type
    //  - source tensor data representation type
    //  - etc.
    // the precision parameters are stored as sn_tensor.op_params to the respective ops
    enum sn_prec {
        SN_PREC_UNDEFINED = 0,
        SN_PREC_F32       = 10,
        SN_PREC_BF16      = 15,
        SN_PREC_F16       = 20,
        SN_PREC_Q8        = 30,
        SN_PREC_Q4        = 40,
    };

    // op hint
    enum sn_op_hint {
        SN_HINT_NONE             = 0,
        SN_HINT_SRC0_IS_HADAMARD = 1,
    };

    // model file types
    // [DEPRECATED] will be removed in v2 [TAG_SN_VERSION_MAJOR_UPDATE]
    enum sn_ftype {
        SN_FTYPE_UNKNOWN        = -1,
        SN_FTYPE_ALL_F32        = 0,
        SN_FTYPE_MOSTLY_F16     = 1,  // except 1d tensors
        SN_FTYPE_MOSTLY_Q4_0    = 2,  // except 1d tensors
        SN_FTYPE_MOSTLY_Q4_1    = 3,  // except 1d tensors
        SN_FTYPE_MOSTLY_Q4_1_SOME_F16 = 4, // tok_embeddings.weight and output.weight are F16
        SN_FTYPE_MOSTLY_Q8_0    = 7,  // except 1d tensors
        SN_FTYPE_MOSTLY_Q5_0    = 8,  // except 1d tensors
        SN_FTYPE_MOSTLY_Q5_1    = 9,  // except 1d tensors
        SN_FTYPE_MOSTLY_Q2_K    = 10, // except 1d tensors
        SN_FTYPE_MOSTLY_Q3_K    = 11, // except 1d tensors
        SN_FTYPE_MOSTLY_Q4_K    = 12, // except 1d tensors
        SN_FTYPE_MOSTLY_Q5_K    = 13, // except 1d tensors
        SN_FTYPE_MOSTLY_Q6_K    = 14, // except 1d tensors
        SN_FTYPE_MOSTLY_IQ2_XXS = 15, // except 1d tensors
        SN_FTYPE_MOSTLY_IQ2_XS  = 16, // except 1d tensors
        SN_FTYPE_MOSTLY_IQ3_XXS = 17, // except 1d tensors
        SN_FTYPE_MOSTLY_IQ1_S   = 18, // except 1d tensors
        SN_FTYPE_MOSTLY_IQ4_NL  = 19, // except 1d tensors
        SN_FTYPE_MOSTLY_IQ3_S   = 20, // except 1d tensors
        SN_FTYPE_MOSTLY_IQ2_S   = 21, // except 1d tensors
        SN_FTYPE_MOSTLY_IQ4_XS  = 22, // except 1d tensors
        SN_FTYPE_MOSTLY_IQ1_M   = 23, // except 1d tensors
        SN_FTYPE_MOSTLY_BF16    = 24, // except 1d tensors
        SN_FTYPE_MOSTLY_MXFP4   = 25, // except 1d tensors
        SN_FTYPE_MOSTLY_NVFP4   = 26, // except 1d tensors
        SN_FTYPE_MOSTLY_Q1_0    = 27, // except 1d tensors
        SN_FTYPE_MOSTLY_Q2_0    = 28, // except 1d tensors
        SN_FTYPE_MOSTLY_F8_E4M3 = 29, // except 1d tensors
        SN_FTYPE_MOSTLY_PTQ1_0  = 129, // except 1d tensors
    };

    // available tensor operations:
    // note: add new entries at the end of the enum. reorder (if needed) upon major version bumps [TAG_SN_VERSION_MAJOR_UPDATE]
    enum sn_op {
        SN_OP_NONE = 0,

        SN_OP_DUP,
        SN_OP_ADD,
        SN_OP_ADD_ID,
        SN_OP_ACC,
        SN_OP_SUB,
        SN_OP_MUL,
        SN_OP_DIV,
        SN_OP_SQR,
        SN_OP_SQRT,
        SN_OP_LOG,
        SN_OP_SIN,
        SN_OP_COS,
        SN_OP_SUM,
        SN_OP_SUM_ROWS,
        SN_OP_CUMSUM,
        SN_OP_MEAN,
        SN_OP_ARGMAX,
        SN_OP_COUNT_EQUAL,
        SN_OP_REPEAT,
        SN_OP_REPEAT_BACK,
        SN_OP_CONCAT,
        SN_OP_SILU_BACK,
        SN_OP_NORM, // normalize
        SN_OP_RMS_NORM,
        SN_OP_RMS_NORM_BACK,
        SN_OP_GROUP_NORM,
        SN_OP_L2_NORM,

        SN_OP_MUL_MAT,
        SN_OP_MUL_MAT_ID,
        SN_OP_OUT_PROD,

        SN_OP_SCALE,
        SN_OP_SET,
        SN_OP_CPY,
        SN_OP_CONT,
        SN_OP_RESHAPE,
        SN_OP_VIEW,
        SN_OP_PERMUTE,
        SN_OP_TRANSPOSE,
        SN_OP_GET_ROWS,
        SN_OP_GET_ROWS_BACK,
        SN_OP_SET_ROWS,
        SN_OP_DIAG,
        SN_OP_SOFT_MAX,
        SN_OP_SOFT_MAX_BACK,
        SN_OP_ROPE,
        SN_OP_ROPE_BACK,
        SN_OP_CLAMP,
        SN_OP_CONV_TRANSPOSE_1D,
        SN_OP_IM2COL,
        SN_OP_IM2COL_BACK,
        SN_OP_IM2COL_3D,
        SN_OP_COL2IM_1D,
        SN_OP_CONV_2D,
        SN_OP_CONV_3D,
        SN_OP_CONV_2D_DW,
        SN_OP_CONV_TRANSPOSE_2D,
        SN_OP_POOL_1D,
        SN_OP_POOL_2D,
        SN_OP_POOL_2D_BACK,
        SN_OP_UPSCALE,
        SN_OP_PAD,
        SN_OP_PAD_REFLECT_1D,
        SN_OP_ROLL,
        SN_OP_ARANGE,
        SN_OP_TIMESTEP_EMBEDDING,
        SN_OP_ARGSORT,
        SN_OP_TOP_K,
        SN_OP_LEAKY_RELU,
        SN_OP_TRI,
        SN_OP_FILL,

        SN_OP_FLASH_ATTN_EXT,
        SN_OP_FLASH_ATTN_BACK,
        SN_OP_SSM_CONV,
        SN_OP_SSM_SCAN,
        SN_OP_WIN_PART,
        SN_OP_WIN_UNPART,
        SN_OP_GET_REL_POS,
        SN_OP_ADD_REL_POS,
        SN_OP_RWKV_WKV6,
        SN_OP_GATED_LINEAR_ATTN,
        SN_OP_RWKV_WKV7,
        SN_OP_SOLVE_TRI,
        SN_OP_GATED_DELTA_NET,
        SN_OP_LIGHTNING_INDEXER,
        SN_OP_DSV4_HC_COMB,
        SN_OP_DSV4_HC_PRE,
        SN_OP_DSV4_HC_POST,
        SN_OP_TOP_K_MASK,

        SN_OP_UNARY,

        SN_OP_MAP_CUSTOM1,
        SN_OP_MAP_CUSTOM2,
        SN_OP_MAP_CUSTOM3,

        SN_OP_CUSTOM,

        SN_OP_CROSS_ENTROPY_LOSS,
        SN_OP_CROSS_ENTROPY_LOSS_BACK,
        SN_OP_OPT_STEP_ADAMW,
        SN_OP_OPT_STEP_SGD,

        SN_OP_GLU,

        SN_OP_SLEEP,

        SN_OP_SIGMOID_BACK,

        SN_OP_COUNT,
    };

    enum sn_unary_op {
        SN_UNARY_OP_ABS,
        SN_UNARY_OP_SGN,
        SN_UNARY_OP_NEG,
        SN_UNARY_OP_STEP,
        SN_UNARY_OP_TANH,
        SN_UNARY_OP_ELU,
        SN_UNARY_OP_RELU,
        SN_UNARY_OP_SIGMOID,
        SN_UNARY_OP_GELU,
        SN_UNARY_OP_GELU_QUICK,
        SN_UNARY_OP_SILU,
        SN_UNARY_OP_HARDSWISH,
        SN_UNARY_OP_HARDSIGMOID,
        SN_UNARY_OP_EXP,
        SN_UNARY_OP_EXPM1,
        SN_UNARY_OP_SOFTPLUS,
        SN_UNARY_OP_GELU_ERF,
        SN_UNARY_OP_XIELU,
        SN_UNARY_OP_FLOOR,
        SN_UNARY_OP_CEIL,
        SN_UNARY_OP_ROUND,
        SN_UNARY_OP_TRUNC,

        SN_UNARY_OP_COUNT,
    };

    enum sn_glu_op {
        SN_GLU_OP_REGLU,
        SN_GLU_OP_GEGLU,
        SN_GLU_OP_SWIGLU,
        SN_GLU_OP_SWIGLU_OAI,
        SN_GLU_OP_GEGLU_ERF,
        SN_GLU_OP_GEGLU_QUICK,
        SN_GLU_OP_SWIGLU_CLAMP,

        SN_GLU_OP_COUNT,
    };

    enum sn_object_type {
        SN_OBJECT_TYPE_TENSOR,
        SN_OBJECT_TYPE_GRAPH,
        SN_OBJECT_TYPE_WORK_BUFFER
    };

    enum sn_log_level {
        SN_LOG_LEVEL_NONE  = 0,
        SN_LOG_LEVEL_DEBUG = 1,
        SN_LOG_LEVEL_INFO  = 2,
        SN_LOG_LEVEL_WARN  = 3,
        SN_LOG_LEVEL_ERROR = 4,
        SN_LOG_LEVEL_CONT  = 5, // continue previous log
    };

    // this tensor...
    enum sn_tensor_flag {
        SN_TENSOR_FLAG_INPUT   =  1, // ...is an input for the SN compute graph
        SN_TENSOR_FLAG_OUTPUT  =  2, // ...is an output for the SN compute graph
        SN_TENSOR_FLAG_PARAM   =  4, // ...contains trainable parameters
        SN_TENSOR_FLAG_LOSS    =  8, // ...defines loss for numerical optimization (multiple loss tensors add up)
        SN_TENSOR_FLAG_COMPUTE = 16, // ...must be computed
    };

    enum sn_tri_type {
        SN_TRI_TYPE_UPPER_DIAG = 0,
        SN_TRI_TYPE_UPPER      = 1,
        SN_TRI_TYPE_LOWER_DIAG = 2,
        SN_TRI_TYPE_LOWER      = 3,
    };

    struct sn_init_params {
        // memory pool
        size_t mem_size;   // bytes
        void * mem_buffer; // if NULL, memory will be allocated internally
        bool   no_alloc;   // don't allocate memory for the tensor data
    };

    // n-dimensional tensor
    struct sn_tensor {
        enum sn_type type;

        struct sn_backend_buffer * buffer;

        int64_t ne[SN_MAX_DIMS]; // number of elements
        size_t  nb[SN_MAX_DIMS]; // stride in bytes:
                                   // nb[0] = sn_type_size(type)
                                   // nb[1] = nb[0]   * (ne[0] / sn_blck_size(type)) + padding
                                   // nb[i] = nb[i-1] * ne[i-1]

        // compute data
        enum sn_op op;

        // op params - allocated as int32_t for alignment
        int32_t op_params[SN_MAX_OP_PARAMS / sizeof(int32_t)];

        int32_t flags;

        struct sn_tensor * src[SN_MAX_SRC];

        // source tensor and offset for views
        struct sn_tensor * view_src;
        size_t               view_offs;

        void * data;

        char name[SN_MAX_NAME];

        void * extra; // extra things e.g. for sn-cuda.cu

        char padding[8];
    };

    static const size_t SN_TENSOR_SIZE = sizeof(struct sn_tensor);

    typedef struct sn_tensor * sn_tensor_t;

    // Abort callback
    // If not NULL, called before sn computation
    // If it returns true, the computation is aborted
    typedef bool (*sn_abort_callback)(void * data);


    //
    // GUID
    //

    // GUID types
    typedef uint8_t sn_guid[16];
    typedef sn_guid * sn_guid_t;

    SN_API bool sn_guid_matches(sn_guid_t guid_a, sn_guid_t guid_b);

    // misc

    SN_API const char * sn_version(void);
    SN_API const char * sn_commit(void);

    SN_API void    sn_time_init(void); // call this once at the beginning of the program
    SN_API int64_t sn_time_ms(void);
    SN_API int64_t sn_time_us(void);
    SN_API int64_t sn_cycles(void);
    SN_API int64_t sn_cycles_per_ms(void);

    // accepts a UTF-8 path, even on Windows
    SN_API FILE *  sn_fopen(const char * fname, const char * mode);

    SN_API void    sn_print_object (const struct sn_object * obj);
    SN_API void    sn_print_objects(const struct sn_context * ctx);

    SN_API int64_t sn_nelements (const struct sn_tensor * tensor);
    SN_API int64_t sn_nrows     (const struct sn_tensor * tensor);
    SN_API size_t  sn_nbytes    (const struct sn_tensor * tensor);
    SN_API size_t  sn_nbytes_pad(const struct sn_tensor * tensor); // same as sn_nbytes() but padded to SN_MEM_ALIGN

    SN_API int64_t sn_blck_size(enum sn_type type);
    SN_API size_t  sn_type_size(enum sn_type type);             // size in bytes for all elements in a block
    SN_API size_t  sn_row_size (enum sn_type type, int64_t ne); // size in bytes for all elements in a row

    SN_API const char * sn_type_name(enum sn_type type);
    SN_API const char * sn_op_name  (enum sn_op   op);
    SN_API const char * sn_op_symbol(enum sn_op   op);

    SN_API const char * sn_unary_op_name(enum sn_unary_op op);
    SN_API const char * sn_glu_op_name(enum sn_glu_op op);
    SN_API const char * sn_op_desc(const struct sn_tensor * t); // unary or op name

    SN_API size_t  sn_element_size(const struct sn_tensor * tensor);

    SN_API bool    sn_is_quantized(enum sn_type type);

    // TODO: temporary until model loading of sn examples is refactored
    SN_API enum sn_type sn_ftype_to_sn_type(enum sn_ftype ftype);

    SN_API bool sn_is_transposed(const struct sn_tensor * tensor);
    SN_API bool sn_is_permuted  (const struct sn_tensor * tensor);
    SN_API bool sn_is_empty     (const struct sn_tensor * tensor);
    SN_API bool sn_is_view      (const struct sn_tensor * tensor);
    SN_API bool sn_is_scalar    (const struct sn_tensor * tensor);
    SN_API bool sn_is_vector    (const struct sn_tensor * tensor);
    SN_API bool sn_is_matrix    (const struct sn_tensor * tensor);
    SN_API bool sn_is_3d        (const struct sn_tensor * tensor);
    SN_API int  sn_n_dims       (const struct sn_tensor * tensor); // returns 1 for scalars

    // returns whether the tensor elements can be iterated over with a flattened index (no gaps, no permutation)
    SN_API bool sn_is_contiguous  (const struct sn_tensor * tensor);
    SN_API bool sn_is_contiguous_0(const struct sn_tensor * tensor); // same as sn_is_contiguous()
    SN_API bool sn_is_contiguous_1(const struct sn_tensor * tensor); // contiguous for dims >= 1
    SN_API bool sn_is_contiguous_2(const struct sn_tensor * tensor); // contiguous for dims >= 2

    SN_API bool sn_is_contiguous_to_1(const struct sn_tensor * tensor); // contiguous for dims < 1
    SN_API bool sn_is_contiguous_to_2(const struct sn_tensor * tensor); // contiguous for dims < 2
    SN_API bool sn_is_contiguous_to_3(const struct sn_tensor * tensor); // contiguous for dims < 3

    // returns whether the tensor elements are allocated as one contiguous block of memory (no gaps, but permutation ok)
    SN_API bool sn_is_contiguously_allocated(const struct sn_tensor * tensor);

    // true for tensor that is stored in memory as CxWxHxN and has been permuted to WxHxCxN
    SN_API bool sn_is_contiguous_channels(const struct sn_tensor * tensor);

    // true if the elements in dimension 0 are contiguous, or there is just 1 block of elements
    SN_API bool sn_is_contiguous_rows(const struct sn_tensor * tensor);

    SN_API bool sn_are_same_shape (const struct sn_tensor * t0, const struct sn_tensor * t1);
    SN_API bool sn_are_same_stride(const struct sn_tensor * t0, const struct sn_tensor * t1);

    SN_API bool sn_can_repeat(const struct sn_tensor * t0, const struct sn_tensor * t1);

    // use this to compute the memory overhead of a tensor
    SN_API size_t sn_tensor_overhead(void);

    SN_API bool sn_validate_row_data(enum sn_type type, const void * data, size_t nbytes);

    // main

    SN_API struct sn_context * sn_init (struct sn_init_params params);
    SN_API void                  sn_reset(struct sn_context * ctx);
    SN_API void                  sn_free (struct sn_context * ctx);

    SN_API size_t  sn_used_mem(const struct sn_context * ctx);

    SN_API bool    sn_get_no_alloc(struct sn_context * ctx);
    SN_API void    sn_set_no_alloc(struct sn_context * ctx, bool no_alloc);

    SN_API void *  sn_get_mem_buffer     (const struct sn_context * ctx);
    SN_API size_t  sn_get_mem_size       (const struct sn_context * ctx);
    SN_API size_t  sn_get_max_tensor_size(const struct sn_context * ctx);

    SN_API struct sn_tensor * sn_new_tensor(
            struct sn_context * ctx,
            enum   sn_type type,
            int    n_dims,
            const int64_t *ne);

    SN_API struct sn_tensor * sn_new_tensor_1d(
            struct sn_context * ctx,
            enum   sn_type type,
            int64_t ne0);

    SN_API struct sn_tensor * sn_new_tensor_2d(
            struct sn_context * ctx,
            enum   sn_type type,
            int64_t ne0,
            int64_t ne1);

    SN_API struct sn_tensor * sn_new_tensor_3d(
            struct sn_context * ctx,
            enum   sn_type type,
            int64_t ne0,
            int64_t ne1,
            int64_t ne2);

    SN_API struct sn_tensor * sn_new_tensor_4d(
            struct sn_context * ctx,
            enum   sn_type type,
            int64_t ne0,
            int64_t ne1,
            int64_t ne2,
            int64_t ne3);

    SN_API void * sn_new_buffer(struct sn_context * ctx, size_t nbytes);

    SN_API struct sn_tensor * sn_dup_tensor (struct sn_context * ctx, const struct sn_tensor * src);
    SN_API struct sn_tensor * sn_view_tensor(struct sn_context * ctx, struct sn_tensor * src);

    // Context tensor enumeration and lookup
    SN_API struct sn_tensor * sn_get_first_tensor(const struct sn_context * ctx);
    SN_API struct sn_tensor * sn_get_next_tensor (const struct sn_context * ctx, struct sn_tensor * tensor);
    SN_API struct sn_tensor * sn_get_tensor(struct sn_context * ctx, const char * name);

    // Converts a flat index into coordinates
    SN_API void sn_unravel_index(const struct sn_tensor * tensor, int64_t i, int64_t * i0, int64_t * i1, int64_t * i2, int64_t * i3);

    SN_API enum sn_unary_op sn_get_unary_op(const struct sn_tensor * tensor);
    SN_API enum sn_glu_op sn_get_glu_op(const struct sn_tensor * tensor);

    SN_API void *  sn_get_data    (const struct sn_tensor * tensor);
    SN_API float * sn_get_data_f32(const struct sn_tensor * tensor);

    SN_API const char *         sn_get_name   (const struct sn_tensor * tensor);
    SN_API struct sn_tensor * sn_set_name   (      struct sn_tensor * tensor, const char * name);
    SN_ATTRIBUTE_FORMAT(2, 3)
    SN_API struct sn_tensor * sn_format_name(      struct sn_tensor * tensor, const char * fmt, ...);

    // Tensor flags
    SN_API void sn_set_input(struct sn_tensor * tensor);
    SN_API void sn_set_output(struct sn_tensor * tensor);
    SN_API void sn_set_param(struct sn_tensor * tensor);
    SN_API void sn_set_loss(struct sn_tensor * tensor);

    //
    // operations on tensors with backpropagation
    //

    SN_API struct sn_tensor * sn_dup(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    // in-place, returns view(a)
    SN_API struct sn_tensor * sn_dup_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_add(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    SN_API struct sn_tensor * sn_add_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    SN_API struct sn_tensor * sn_add_cast(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            enum   sn_type      type);

    // dst[i0, i1, i2] = a[i0, i1, i2] + b[i0, ids[i1, i2]]
    // an id of -1 adds nothing: dst[i0, i1, i2] = a[i0, i1, i2]
    SN_API struct sn_tensor * sn_add_id(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            struct sn_tensor  * ids);

    // dst = a
    // view(dst, nb1, nb2, nb3, offset) += b
    // return dst
    SN_API struct sn_tensor * sn_acc(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            size_t                nb1,
            size_t                nb2,
            size_t                nb3,
            size_t                offset);

    SN_API struct sn_tensor * sn_acc_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            size_t                nb1,
            size_t                nb2,
            size_t                nb3,
            size_t                offset);

    SN_API struct sn_tensor * sn_sub(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    SN_API struct sn_tensor * sn_sub_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    SN_API struct sn_tensor * sn_mul(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    SN_API struct sn_tensor * sn_mul_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    SN_API struct sn_tensor * sn_div(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    SN_API struct sn_tensor * sn_div_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    SN_API struct sn_tensor * sn_sqr(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_sqr_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_sqrt(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_sqrt_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_log(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_log_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_expm1(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_expm1_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_softplus(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_softplus_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_sin(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_sin_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_cos(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_cos_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    // return scalar
    SN_API struct sn_tensor * sn_sum(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    // sums along rows, with input shape [a,b,c,d] return shape [1,b,c,d]
    SN_API struct sn_tensor * sn_sum_rows(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_cumsum(
        struct sn_context * ctx,
        struct sn_tensor  * a);

    // mean along rows
    SN_API struct sn_tensor * sn_mean(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    // argmax along rows
    SN_API struct sn_tensor * sn_argmax(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    // count number of equal elements in a and b
    SN_API struct sn_tensor * sn_count_equal(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    // if a is the same shape as b, and a is not parameter, return a
    // otherwise, return a new tensor: repeat(a) to fit in b
    SN_API struct sn_tensor * sn_repeat(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    // repeat a to the specified shape
    SN_API struct sn_tensor * sn_repeat_4d(
            struct sn_context * ctx,
            struct sn_tensor  * a,
                       int64_t    ne0,
                       int64_t    ne1,
                       int64_t    ne2,
                       int64_t    ne3);

    // sums repetitions in a into shape of b
    SN_API struct sn_tensor * sn_repeat_back(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b); // sum up values that are adjacent in dims > 0 instead of repeated with same stride

    // concat a and b along dim（图像侧 conditioner 拼接用）
    SN_API struct sn_tensor * sn_concat(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            int                   dim);

    SN_API struct sn_tensor * sn_abs(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_abs_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_sgn(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_sgn_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_neg(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_neg_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_step(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_step_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_tanh(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_tanh_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_elu(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_elu_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_relu(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_leaky_relu(
            struct sn_context * ctx,
            struct sn_tensor  * a, float negative_slope, bool inplace);

    SN_API struct sn_tensor * sn_relu_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_sigmoid(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_sigmoid_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_gelu(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_gelu_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    // GELU using erf (error function) when possible
    // some backends may fallback to approximation based on Abramowitz and Stegun formula
    SN_API struct sn_tensor * sn_gelu_erf(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_gelu_erf_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_gelu_quick(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_gelu_quick_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_silu(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_silu_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    // a - dy
    // b - x
    SN_API struct sn_tensor * sn_silu_back(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    // a - dy
    // b - x
    SN_API struct sn_tensor * sn_sigmoid_back(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    // hardswish(x) = x * relu6(x + 3) / 6
    SN_API struct sn_tensor * sn_hardswish(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    // hardsigmoid(x) = relu6(x + 3) / 6
    SN_API struct sn_tensor * sn_hardsigmoid(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_exp(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_exp_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_floor(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_floor_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_ceil(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_ceil_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_round(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_round_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

     /**
     * Truncates the fractional part of each element in the tensor (towards zero).
     * For example: trunc(3.7) = 3.0, trunc(-2.9) = -2.0
     * Similar to std::trunc in C/C++.
     */

    SN_API struct sn_tensor * sn_trunc(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_trunc_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);



    // xIELU activation function
    // x = x * (c_a(alpha_n) + c_b(alpha_p, beta) * sigmoid(beta * x)) + eps * (x > 0)
    // where c_a = softplus and c_b(a, b) = softplus(a) + b are constraining functions
    // that constrain the positive and negative source alpha values respectively
    SN_API struct sn_tensor * sn_xielu(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            float alpha_n,
            float alpha_p,
            float beta,
            float eps);

    // gated linear unit ops
    // A: n columns, r rows,
    // result is n / 2 columns, r rows,
    // expects gate in second half of row, unless swapped is true
    SN_API struct sn_tensor * sn_glu(
            struct sn_context * ctx,
             struct sn_tensor * a,
             enum sn_glu_op     op,
             bool                 swapped);

    SN_API struct sn_tensor * sn_reglu(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_reglu_swapped(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_geglu(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_geglu_swapped(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_swiglu(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_swiglu_swapped(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_geglu_erf(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_geglu_erf_swapped(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_geglu_quick(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    SN_API struct sn_tensor * sn_geglu_quick_swapped(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    // A: n columns, r rows,
    // B: n columns, r rows,
    SN_API struct sn_tensor * sn_glu_split(
            struct sn_context * ctx,
             struct sn_tensor * a,
             struct sn_tensor * b,
             enum sn_glu_op     op);

    SN_API struct sn_tensor * sn_reglu_split(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    SN_API struct sn_tensor * sn_geglu_split(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    SN_API struct sn_tensor * sn_swiglu_split(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    SN_API struct sn_tensor * sn_geglu_erf_split(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    SN_API struct sn_tensor * sn_geglu_quick_split(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    SN_API struct sn_tensor * sn_swiglu_oai(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            float                 alpha,
            float                 limit);

    SN_API struct sn_tensor * sn_swiglu_clamp(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            float                 limit);

    // normalize along rows
    SN_API struct sn_tensor * sn_norm(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            float                 eps);

    SN_API struct sn_tensor * sn_norm_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            float                 eps);

    SN_API struct sn_tensor * sn_rms_norm(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            float                 eps);

    SN_API struct sn_tensor * sn_rms_norm_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            float                 eps);

    // group normalize along ne0*ne1*n_groups（UNet/DiT 主干用）
    SN_API struct sn_tensor * sn_group_norm(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int                   n_groups,
            float                 eps);

    SN_API struct sn_tensor * sn_group_norm_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int                   n_groups,
            float                 eps);

    // l2 normalize along rows
    // used in rwkv v7
    SN_API struct sn_tensor * sn_l2_norm(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            float                 eps);

    SN_API struct sn_tensor * sn_l2_norm_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            float                 eps);

    // a - x
    // b - dy
    SN_API struct sn_tensor * sn_rms_norm_back(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            float                 eps);

    // [TAG_SN_PREC]
    // set the minimum required accumulator type for the implementation to use during the compute
    // for example:
    //  - SN_PREC_F32  - requires accumulation of the results in F32
    //  - SN_PREC_BF16 - can accumulate the results in BF16, F32
    //  - SN_PREC_F16  - can accumulate the results in F16, F32
    //  - SN_PREC_Q8   - not allowed
    //  - SN_PREC_Q4   - not allowed
    //
    // return false on faliure
    SN_API bool sn_prec_set_acc(
            struct sn_tensor * a,
            enum sn_prec       prec);

    // [TAG_SN_PREC]
    // set the smallest rank that the implementation can use to internally convert the src[idx] data to
    // ranks in decreasing order:
    //  - SN_PREC_F32  - SN_TYPE_F32
    //  - SN_PREC_BF16 - SN_TYPE_BF16
    //  - SN_PREC_F16  - SN_TYPE_F16,
    //  - SN_PREC_Q8   - SN_TYPE_Q8_0, SN_TYPE_Q8_1, SN_TYPE_Q8_K, etc.
    //  - SN_PREC_Q4   - SN_TYPE_Q4_0, SN_TYPE_Q4_1, SN_TYPE_Q4_K, SN_TYPE_NVFP4, SN_TYPE_MXFP4, etc.
    //
    // for example:
    //   - sn_prec_set_src(a, SN_PREC_Q8, 1):
    //     - allows the implementation to quantize F32, BF16, F16 data of src[1] down to SN_TYPE_Q8_0
    //     - cannot quantize it down to SN_TYPE_Q4_0 or SN_TYPE_NVFP4
    //   - sn_prec_set_src(a, SN_PREC_Q4, 1):
    //     - allows the implementation to quantize F32, BF16, F16 data of src[1] down to 4-bit datatypes such as SN_TYPE_Q4_K, SN_TYPE_NVFP4 etc.
    //
    // return false on faliure
    SN_API bool sn_prec_set_src(
            struct sn_tensor * a,
            enum sn_prec       prec,
            int                  idx);

    // [TAG_SN_PREC]
    // get the accumulator / src[idx] precision set by the functions above
    // return SN_PREC_UNDEFINED when the op does not carry the requested precision
    SN_API enum sn_prec sn_prec_get_acc(
            const struct sn_tensor * a);

    SN_API enum sn_prec sn_prec_get_src(
            const struct sn_tensor * a,
            int                        idx);

    // A: k columns, n rows => [ne03, ne02, n, k]
    // B: k columns, m rows  (i.e. we transpose it internally) => [ne03 * x, ne02 * y, m, k]
    // result is n columns, m rows => [ne03 * x, ne02 * y, m, n]
    SN_API struct sn_tensor * sn_mul_mat(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    // change the hint of a matrix multiplication
    SN_API void sn_mul_mat_set_hint(
            struct sn_tensor * a,
            enum sn_op_hint    hint);

    // indirect matrix multiplication
    // an id of -1 skips the slot and zeroes the matching row of the result
    SN_API struct sn_tensor * sn_mul_mat_id(
            struct sn_context * ctx,
            struct sn_tensor  * as,
            struct sn_tensor  * b,
            struct sn_tensor  * ids);

    // A: m columns, n rows,
    // B: p columns, n rows,
    // result is m columns, p rows
    SN_API struct sn_tensor * sn_out_prod(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    //
    // operations on tensors without backpropagation
    //

    SN_API struct sn_tensor * sn_scale(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            float                 s);

    // in-place, returns view(a)
    SN_API struct sn_tensor * sn_scale_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            float                 s);

    // x = s * a + b
    SN_API struct sn_tensor * sn_scale_bias(
        struct sn_context * ctx,
        struct sn_tensor  * a,
        float                 s,
        float                 b);

    SN_API struct sn_tensor * sn_scale_bias_inplace(
        struct sn_context * ctx,
        struct sn_tensor  * a,
        float                 s,
        float                 b);

    // b -> view(a,offset,nb1,nb2,3), return modified a
    SN_API struct sn_tensor * sn_set(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            size_t                nb1,
            size_t                nb2,
            size_t                nb3,
            size_t                offset); // in bytes

    // b -> view(a,offset,nb1,nb2,3), return view(a)
    SN_API struct sn_tensor * sn_set_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            size_t                nb1,
            size_t                nb2,
            size_t                nb3,
            size_t                offset); // in bytes

    SN_API struct sn_tensor * sn_set_1d(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            size_t                offset); // in bytes

    SN_API struct sn_tensor * sn_set_1d_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            size_t                offset); // in bytes

    // b -> view(a,offset,nb1,nb2,3), return modified a
    SN_API struct sn_tensor * sn_set_2d(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            size_t                nb1,
            size_t                offset); // in bytes

    // b -> view(a,offset,nb1,nb2,3), return view(a)
    SN_API struct sn_tensor * sn_set_2d_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            size_t                nb1,
            size_t                offset); // in bytes

    // a -> b, return view(b)
    SN_API struct sn_tensor * sn_cpy(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    // note: casting from f32 to i32 will discard the fractional part
    SN_API struct sn_tensor * sn_cast(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            enum   sn_type      type);

    // make contiguous
    SN_API struct sn_tensor * sn_cont(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    // make contiguous, with new shape
    SN_API struct sn_tensor * sn_cont_1d(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int64_t               ne0);

    SN_API struct sn_tensor * sn_cont_2d(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int64_t               ne0,
            int64_t               ne1);

    SN_API struct sn_tensor * sn_cont_3d(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int64_t               ne0,
            int64_t               ne1,
            int64_t               ne2);

    SN_API struct sn_tensor * sn_cont_4d(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int64_t               ne0,
            int64_t               ne1,
            int64_t               ne2,
            int64_t               ne3);

    // return view(a), b specifies the new shape
    // TODO: when we start computing gradient, make a copy instead of view
    SN_API struct sn_tensor * sn_reshape(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    // return view(a)
    // TODO: when we start computing gradient, make a copy instead of view
    SN_API struct sn_tensor * sn_reshape_1d(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int64_t               ne0);

    SN_API struct sn_tensor * sn_reshape_2d(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int64_t               ne0,
            int64_t               ne1);

    // return view(a)
    // TODO: when we start computing gradient, make a copy instead of view
    SN_API struct sn_tensor * sn_reshape_3d(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int64_t               ne0,
            int64_t               ne1,
            int64_t               ne2);

    SN_API struct sn_tensor * sn_reshape_4d(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int64_t               ne0,
            int64_t               ne1,
            int64_t               ne2,
            int64_t               ne3);

    // offset in bytes
    SN_API struct sn_tensor * sn_view_1d(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int64_t               ne0,
            size_t                offset);

    SN_API struct sn_tensor * sn_view_2d(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int64_t               ne0,
            int64_t               ne1,
            size_t                nb1, // row stride in bytes
            size_t                offset);

    SN_API struct sn_tensor * sn_view_3d(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int64_t               ne0,
            int64_t               ne1,
            int64_t               ne2,
            size_t                nb1, // row   stride in bytes
            size_t                nb2, // slice stride in bytes
            size_t                offset);

    SN_API struct sn_tensor * sn_view_4d(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int64_t               ne0,
            int64_t               ne1,
            int64_t               ne2,
            int64_t               ne3,
            size_t                nb1, // row   stride in bytes
            size_t                nb2, // slice stride in bytes
            size_t                nb3,
            size_t                offset);

    SN_API struct sn_tensor * sn_permute(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int                   axis0,
            int                   axis1,
            int                   axis2,
            int                   axis3);

    // alias for sn_permute(ctx, a, 1, 0, 2, 3)
    SN_API struct sn_tensor * sn_transpose(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    // supports 4D a:
    // a     [n_embd, ne1, ne2, ne3]
    // b I32 [n_rows, ne2, ne3, 1]
    //
    // return [n_embd, n_rows, ne2, ne3]
    SN_API struct sn_tensor * sn_get_rows(
            struct sn_context * ctx,
            struct sn_tensor  * a,  // data
            struct sn_tensor  * b); // row indices

    SN_API struct sn_tensor * sn_get_rows_back(
            struct sn_context * ctx,
            struct sn_tensor  * a,  // gradients of sn_get_rows result
            struct sn_tensor  * b,  // row indices
            struct sn_tensor  * c); // data for sn_get_rows, only used for its shape

    // a TD  [n_embd, ne1,    ne2,    ne3]
    // b TS  [n_embd, n_rows, ne02,   ne03] | ne02 == ne2, ne03 == ne3
    // c I64 [n_rows, ne11,   ne12,   1]    | c[i] in [0, ne1)
    //
    // undefined behavior if destination rows overlap
    //
    // broadcast:
    //   ne2 % ne11 == 0
    //   ne3 % ne12 == 0
    //
    // return view(a)
    SN_API struct sn_tensor * sn_set_rows(
            struct sn_context * ctx,
            struct sn_tensor  * a,  // destination
            struct sn_tensor  * b,  // source
            struct sn_tensor  * c); // row indices

    SN_API struct sn_tensor * sn_diag(
        struct sn_context     * ctx,
        struct sn_tensor      * a);

    SN_API struct sn_tensor * sn_clamp(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            float                 min,
            float                 max);

    // in-place, returns view(a)
    SN_API struct sn_tensor * sn_clamp_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            float                 min,
            float                 max);

    SN_API struct sn_tensor * sn_soft_max(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    // in-place, returns view(a)
    SN_API struct sn_tensor * sn_soft_max_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a);

    // a    [ne0, ne01, ne02, ne03]
    // mask [ne0, ne11, ne12, ne13] | ne11 >= ne01, F16 or F32, optional
    //
    // broadcast:
    //   ne02 % ne12 == 0
    //   ne03 % ne13 == 0
    //
    // fused soft_max(a*scale + mask*(ALiBi slope))
    // max_bias = 0.0f for no ALiBi
    SN_API struct sn_tensor * sn_soft_max_ext(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * mask,
            float                 scale,
            float                 max_bias);

    SN_API struct sn_tensor * sn_soft_max_ext_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * mask,
            float                 scale,
            float                 max_bias);

    SN_API void sn_soft_max_add_sinks(
            struct sn_tensor * a,
            struct sn_tensor * sinks);

    SN_API struct sn_tensor * sn_soft_max_ext_back(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            float                 scale,
            float                 max_bias);

    // in-place, returns view(a)
    SN_API struct sn_tensor * sn_soft_max_ext_back_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            float                 scale,
            float                 max_bias);

    // rotary position embedding
    // if (mode & 1) - skip n_past elements (NOT SUPPORTED)
    // if (mode & SN_ROPE_TYPE_NEOX) - GPT-NeoX style
    //
    // b is an int32 vector with size a->ne[2], it contains the positions
    SN_API struct sn_tensor * sn_rope(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            int                   n_dims,
            int                   mode);

    // in-place, returns view(a)
    SN_API struct sn_tensor * sn_rope_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            int                   n_dims,
            int                   mode);

    // RoPE operations with extended options
    // a is the input tensor to apply RoPE to, shape [n_embd, n_head, n_token]
    // b is an int32 vector with size n_token
    // c is freq factors (e.g. phi3-128k), (optional)
    // mode can be SN_ROPE_TYPE_NORMAL or NEOX; for MROPE and VISION mode, use sn_rope_multi
    //
    // pseudo-code for computing theta:
    //   for i in [0, n_dims/2):
    //     theta[i] = b[i] * powf(freq_base, -2.0 * i / n_dims);
    //     theta[i] = theta[i] / c[i];  # if c is provided, divide theta by c
    //     theta[i] = rope_yarn(theta[i], ...);  # note: theta = theta * freq_scale is applied here
    //
    // other params are used by YaRN RoPE scaling, these default values will disable YaRN:
    //   freq_scale  = 1.0f
    //   ext_factor  = 0.0f
    //   attn_factor = 1.0f
    //   beta_fast   = 0.0f
    //   beta_slow   = 0.0f
    //
    // example:
    //   (marking: c = cos, s = sin, 0 = unrotated)
    //   given a single head with size = 8 --> [00000000]
    //   SN_ROPE_TYPE_NORMAL  n_dims = 4 --> [cscs0000]
    //   SN_ROPE_TYPE_NORMAL  n_dims = 8 --> [cscscscs]
    //   SN_ROPE_TYPE_NEOX    n_dims = 4 --> [ccss0000]
    //   SN_ROPE_TYPE_NEOX    n_dims = 8 --> [ccccssss]
    SN_API struct sn_tensor * sn_rope_ext(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            struct sn_tensor  * c,
            int                   n_dims,
            int                   mode,
            int                   n_ctx_orig,
            float                 freq_base,
            float                 freq_scale,
            float                 ext_factor,
            float                 attn_factor,
            float                 beta_fast,
            float                 beta_slow);

    // multi-dimensional RoPE, for Qwen-VL and similar vision models
    // mode can be either VISION, MROPE, IMROPE, cannot be combined with NORMAL or NEOX
    // sections specify how many dimensions to rotate in each section:
    //   section length is equivalent to number of cos/sin pairs, NOT the number of dims
    //   (i.e. sum of 4 sections are expected to be n_dims/2)
    //   last sections can be 0, means ignored
    // all other options are identical to sn_rope_ext
    //
    // important note:
    //   - NEOX ordering is automatically applied and cannot be disabled for MROPE and VISION
    //     if you need normal ordering, there are 2 methods:
    //     (1) split the tensor manually using sn_view
    //     (2) permute the weight upon conversion
    //   - for VISION, n_dims must be head_size/2
    //
    // example M-RoPE:
    //  given sections = [t=4, y=2, x=2, 0]
    //  given a single head with size = 18 --> [000000000000000000]
    //  SN_ROPE_TYPE_MROPE   n_dims = 16 --> [ttttyyxxttttyyxx00] (cos/sin are applied in NEOX ordering)
    //  SN_ROPE_TYPE_IMROPE  n_dims = 16 --> [ttyxttyxttyxttyx00] (interleaved M-RoPE, still NEOX ordering)
    //  note: the theta for each dim is computed the same way as sn_rope_ext, no matter the section
    //        in other words, idx used for theta: [0123456789... until n_dims/2], not reset for each section
    //
    // example vision RoPE:
    //  given sections = [y=4, x=4, 0, 0] (last 2 sections are ignored)
    //  given a single head with size = 8 --> [00000000]
    //  SN_ROPE_TYPE_VISION  n_dims = 4 --> [yyyyxxxx]
    //  other values of n_dims are untested and is undefined behavior
    //  note: unlike MROPE, the theta for each dim is computed differently for each section
    //        in other words, idx used for theta: [0123] for y section, then [0123] for x section
    SN_API struct sn_tensor * sn_rope_multi(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            struct sn_tensor  * c,
            int                   n_dims,
            int                   sections[SN_MROPE_SECTIONS],
            int                   mode,
            int                   n_ctx_orig,
            float                 freq_base,
            float                 freq_scale,
            float                 ext_factor,
            float                 attn_factor,
            float                 beta_fast,
            float                 beta_slow);

    // in-place, returns view(a)
    SN_API struct sn_tensor * sn_rope_ext_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            struct sn_tensor  * c,
            int                   n_dims,
            int                   mode,
            int                   n_ctx_orig,
            float                 freq_base,
            float                 freq_scale,
            float                 ext_factor,
            float                 attn_factor,
            float                 beta_fast,
            float                 beta_slow);

    SN_API struct sn_tensor * sn_rope_multi_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            struct sn_tensor  * c,
            int                   n_dims,
            int                   sections[SN_MROPE_SECTIONS],
            int                   mode,
            int                   n_ctx_orig,
            float                 freq_base,
            float                 freq_scale,
            float                 ext_factor,
            float                 attn_factor,
            float                 beta_fast,
            float                 beta_slow);

    // rotary position embedding backward, i.e compute dx from dy
    // a - dy
    SN_API struct sn_tensor * sn_rope_ext_back(
            struct sn_context * ctx,
            struct sn_tensor  * a, // gradients of sn_rope result
            struct sn_tensor  * b, // positions
            struct sn_tensor  * c, // freq factors
            int                   n_dims,
            int                   mode,
            int                   n_ctx_orig,
            float                 freq_base,
            float                 freq_scale,
            float                 ext_factor,
            float                 attn_factor,
            float                 beta_fast,
            float                 beta_slow);

    SN_API struct sn_tensor * sn_rope_multi_back(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            struct sn_tensor  * c,
            int                   n_dims,
            int                   sections[4],
            int                   mode,
            int                   n_ctx_orig,
            float                 freq_base,
            float                 freq_scale,
            float                 ext_factor,
            float                 attn_factor,
            float                 beta_fast,
            float                 beta_slow);

    // set the offset dims for RoPE
    // a must be SN_OP_ROPE or SN_OP_ROPE_BACK
    // vision RoPE is not supported
    // example: (marking: x = rotated, 0 = unrotated)
    //     n_embd = 10, n_dims = 4, offset = 2 --> [00xxxx0000]
    SN_API struct sn_tensor * sn_rope_set_offset(
            struct sn_tensor  * a,
            int                   n_offs);

    // control rounding of YaRN correction bounds (default: true)
    SN_API struct sn_tensor * sn_rope_set_truncate(
            struct sn_tensor * a,
            bool                 truncate);

    // im2col
    // converts data into a format that effectively results in a convolution when combined with matrix multiplication
    SN_API struct sn_tensor * sn_im2col(
            struct sn_context * ctx,
            struct sn_tensor  * a,  // convolution kernel
            struct sn_tensor  * b,  // data
            int                   s0, // stride dimension 0
            int                   s1, // stride dimension 1
            int                   p0, // padding dimension 0
            int                   p1, // padding dimension 1
            int                   d0, // dilation dimension 0
            int                   d1, // dilation dimension 1
            bool                  is_2D,
            enum sn_type        dst_type);

    SN_API struct sn_tensor * sn_im2col_back(
        struct sn_context * ctx,
        struct sn_tensor  * a,  // convolution kernel
        struct sn_tensor  * b,  // gradient of im2col output
        int64_t             * ne, // shape of im2col input
        int                   s0, // stride dimension 0
        int                   s1, // stride dimension 1
        int                   p0, // padding dimension 0
        int                   p1, // padding dimension 1
        int                   d0, // dilation dimension 0
        int                   d1, // dilation dimension 1
        bool                  is_2D);

    // col2im_1d: scatter-add GEMM columns back to 1D signal
    // a: [K*OC, T_in]  (columns from matmul, K = a->ne[0]/OC)
    // result: [T_out, OC]  where T_out = (T_in - 1)*s0 + K - 2*p0
    SN_API struct sn_tensor * sn_col2im_1d(
        struct sn_context * ctx,
        struct sn_tensor  * a,   // columns [K*OC, T_in]
        int                   s0,  // stride
        int                   oc,  // output channels
        int                   p0); // padding to crop from both sides

    SN_API struct sn_tensor * sn_conv_1d(
            struct sn_context * ctx,
            struct sn_tensor  * a,   // convolution kernel
            struct sn_tensor  * b,   // data
            int                   s0,  // stride
            int                   p0,  // padding
            int                   d0); // dilation

    // conv_1d with padding = half
    // alias for sn_conv_1d(a, b, s, a->ne[0]/2, d)
    SN_API struct sn_tensor* sn_conv_1d_ph(
            struct sn_context * ctx,
            struct sn_tensor  * a,  // convolution kernel
            struct sn_tensor  * b,  // data
            int                   s,  // stride
            int                   d); // dilation

    // depthwise
    // TODO: this is very likely wrong for some cases! - needs more testing
    SN_API struct sn_tensor * sn_conv_1d_dw(
            struct sn_context * ctx,
            struct sn_tensor  * a,   // convolution kernel
            struct sn_tensor  * b,   // data
            int                   s0,  // stride
            int                   p0,  // padding
            int                   d0); // dilation

    SN_API struct sn_tensor * sn_conv_1d_dw_ph(
            struct sn_context * ctx,
            struct sn_tensor  * a,   // convolution kernel
            struct sn_tensor  * b,   // data
            int                   s0,  // stride
            int                   d0); // dilation

    SN_API struct sn_tensor * sn_conv_transpose_1d(
            struct sn_context * ctx,
            struct sn_tensor  * a,   // convolution kernel
            struct sn_tensor  * b,   // data
            int                   s0,  // stride
            int                   p0,  // padding
            int                   d0); // dilation

    SN_API struct sn_tensor * sn_conv_2d(
            struct sn_context * ctx,
            struct sn_tensor  * a,   // convolution kernel
            struct sn_tensor  * b,   // data
            int                   s0,  // stride dimension 0
            int                   s1,  // stride dimension 1
            int                   p0,  // padding dimension 0
            int                   p1,  // padding dimension 1
            int                   d0,  // dilation dimension 0
            int                   d1); // dilation dimension 1

    SN_API struct sn_tensor * sn_im2col_3d(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            int64_t               IC,
            int                   s0, // stride width
            int                   s1, // stride height
            int                   s2, // stride depth
            int                   p0, // padding width
            int                   p1, // padding height
            int                   p2, // padding depth
            int                   d0, // dilation width
            int                   d1, // dilation height
            int                   d2, // dilation depth
            enum sn_type        dst_type);

    // a: [OC*IC, KD, KH, KW]
    // b: [N*IC, ID, IH, IW]
    // result: [N*OC, OD, OH, OW]
    SN_API struct sn_tensor * sn_conv_3d(
                struct sn_context * ctx,
                struct sn_tensor  * a,
                struct sn_tensor  * b,
                int64_t               IC,
                int                   s0, // stride width
                int                   s1, // stride height
                int                   s2, // stride depth
                int                   p0, // padding width
                int                   p1, // padding height
                int                   p2, // padding depth
                int                   d0, // dilation width
                int                   d1, // dilation height
                int                   d2  // dilation depth
        );

    // kernel size is a->ne[0] x a->ne[1]
    // stride is equal to kernel size
    // padding is zero
    // example:
    // a:     16   16    3  768
    // b:   1024 1024    3    1
    // res:   64   64  768    1
    // used in sam
    SN_API struct sn_tensor * sn_conv_2d_sk_p0(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    // kernel size is a->ne[0] x a->ne[1]
    // stride is 1
    // padding is half
    // example:
    // a:      3    3    256  256
    // b:     64   64    256    1
    // res:   64   64    256    1
    // used in sam
    SN_API struct sn_tensor * sn_conv_2d_s1_ph(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b);

    // depthwise (via im2col and mul_mat)
    SN_API struct sn_tensor * sn_conv_2d_dw(
            struct sn_context * ctx,
            struct sn_tensor  * a,  // convolution kernel
            struct sn_tensor  * b,  // data
            int                  s0,  // stride dimension 0
            int                  s1,  // stride dimension 1
            int                  p0,  // padding dimension 0
            int                  p1,  // padding dimension 1
            int                  d0,  // dilation dimension 0
            int                  d1); // dilation dimension 1

    // Depthwise 2D convolution
    // may be faster than sn_conv_2d_dw, but not available in all backends
    // a:   KW    KH    1    C    convolution kernel
    // b:   W     H     C    N    input data
    // res: W_out H_out C    N
    SN_API struct sn_tensor * sn_conv_2d_dw_direct(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            int                   stride0,
            int                   stride1,
            int                   pad0,
            int                   pad1,
            int                   dilation0,
            int                   dilation1);

    SN_API struct sn_tensor * sn_conv_transpose_2d_p0(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            int                   stride);

    SN_API struct sn_tensor * sn_conv_2d_direct(
            struct sn_context * ctx,
            struct sn_tensor  * a,   // convolution kernel [KW, KH, IC, OC]
            struct sn_tensor  * b,   // input data [W, H, C, N]
            int                   s0,  // stride dimension 0
            int                   s1,  // stride dimension 1
            int                   p0,  // padding dimension 0
            int                   p1,  // padding dimension 1
            int                   d0,  // dilation dimension 0
            int                   d1); // dilation dimension 1

    SN_API struct sn_tensor * sn_conv_3d_direct(
            struct sn_context * ctx,
            struct sn_tensor  * a,   // kernel [KW, KH, KD, IC * OC]
            struct sn_tensor  * b,   // input  [W, H, D, C * N]
            int                   s0,  // stride
            int                   s1,
            int                   s2,
            int                   p0,  // padding
            int                   p1,
            int                   p2,
            int                   d0,  // dilation
            int                   d1,
            int                   d2,
            int                   n_channels,
            int                   n_batch,
            int                   n_channels_out);

    enum sn_op_pool {
        SN_OP_POOL_MAX,
        SN_OP_POOL_AVG,
        SN_OP_POOL_COUNT,
    };

    SN_API struct sn_tensor * sn_pool_1d(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            enum sn_op_pool     op,
            int                   k0, // kernel size
            int                   s0, // stride
            int                   p0); // padding

    // the result will have 2*p0 padding for the first dimension
    // and 2*p1 padding for the second dimension
    SN_API struct sn_tensor * sn_pool_2d(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            enum sn_op_pool     op,
            int                   k0,
            int                   k1,
            int                   s0,
            int                   s1,
            float                 p0,
            float                 p1);

    SN_API struct sn_tensor * sn_pool_2d_back(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * af, // "a"/input used in forward pass
            enum sn_op_pool     op,
            int                   k0,
            int                   k1,
            int                   s0,
            int                   s1,
            float                 p0,
            float                 p1);

    enum sn_scale_mode {
        SN_SCALE_MODE_NEAREST  = 0,
        SN_SCALE_MODE_BILINEAR = 1,
        SN_SCALE_MODE_BICUBIC  = 2,

        SN_SCALE_MODE_COUNT = 3
    };

    enum sn_scale_flag {
        SN_SCALE_FLAG_ALIGN_CORNERS = (1 << 8),
        SN_SCALE_FLAG_ANTIALIAS     = (1 << 9),
    };

    // interpolate
    // multiplies ne0 and ne1 by scale factor
    SN_API struct sn_tensor * sn_upscale(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int                   scale_factor,
            enum sn_scale_mode  mode);

    // Up- or downsamples the input to the specified size.
    // 2D scale modes (eg. bilinear) are applied to the first two dimensions.
    SN_API struct sn_tensor * sn_interpolate(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int64_t               ne0,
            int64_t               ne1,
            int64_t               ne2,
            int64_t               ne3,
            uint32_t              mode); // sn_scale_mode [ | sn_scale_flag...]

    // pad each dimension with zeros: [x, ..., x] -> [x, ..., x, 0, ..., 0]
    SN_API struct sn_tensor * sn_pad(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int                  p0,
            int                  p1,
            int                  p2,
            int                  p3);

    // pad each dimension with values on the other side of the torus (looping around)
    SN_API struct sn_tensor * sn_pad_circular(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int                   p0,
            int                   p1,
            int                   p2,
            int                   p3);

    SN_API struct sn_tensor * sn_pad_ext(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int                  lp0,
            int                  rp0,
            int                  lp1,
            int                  rp1,
            int                  lp2,
            int                  rp2,
            int                  lp3,
            int                  rp3
            );

    // pad each dimension with values on the other side of the torus (looping around)
    SN_API struct sn_tensor * sn_pad_ext_circular(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int                   lp0,
            int                   rp0,
            int                   lp1,
            int                   rp1,
            int                   lp2,
            int                   rp2,
            int                   lp3,
            int                   rp3);

    // pad each dimension with reflection: [a, b, c, d] -> [b, a, b, c, d, c]
    SN_API struct sn_tensor * sn_pad_reflect_1d(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int                   p0,
            int                   p1);

    // Move tensor elements by an offset given for each dimension. Elements that
    // are shifted beyond the last position are wrapped around to the beginning.
    SN_API struct sn_tensor * sn_roll(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int                   shift0,
            int                   shift1,
            int                   shift2,
            int                   shift3);

    // Convert matrix into a triangular one (upper, strict upper, lower or strict lower) by writing
    // zeroes everywhere outside the masked area
    SN_API struct sn_tensor * sn_tri(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            enum sn_tri_type    type);

    // Fill tensor a with constant c
    SN_API struct sn_tensor * sn_fill(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            float                 c);

    SN_API struct sn_tensor * sn_fill_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            float                 c);

    // 正弦时间步嵌入（diffusion 主干的标准写法）
    // timesteps: [N,]
    // return: [N, dim]
    SN_API struct sn_tensor * sn_timestep_embedding(
            struct sn_context * ctx,
            struct sn_tensor  * timesteps,
            int                   dim,
            int                   max_period);

    // sort rows
    enum sn_sort_order {
        SN_SORT_ORDER_ASC,
        SN_SORT_ORDER_DESC,
    };

    SN_API struct sn_tensor * sn_argsort(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            enum sn_sort_order  order);

    // similar to sn_top_k but implemented as `argsort` + `view`
    SN_API struct sn_tensor * sn_argsort_top_k(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int                   k);

    // top k elements per row
    // note: the resulting top k indices are in no particular order
    SN_API struct sn_tensor * sn_top_k(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int                   k);

    SN_API struct sn_tensor * sn_arange(
            struct sn_context * ctx,
            float                 start,
            float                 stop,
            float                 step);

    // q:    [n_embd_k, n_batch, n_head,    ne3 ]
    // k:    [n_embd_k, n_kv,    n_head_kv, ne3 ]
    // v:    [n_embd_v, n_kv,    n_head_kv, ne3 ] !! not transposed !!
    // mask: [n_kv,     n_batch, ne32,      ne33]
    // res:  [n_embd_v, n_head,  n_batch,   ne3 ] !! permuted !!
    //
    // broadcast:
    //   n_head % n_head_kv == 0
    //   n_head % ne32      == 0
    //   ne3    % ne33      == 0
    //
    SN_API struct sn_tensor * sn_flash_attn_ext(
            struct sn_context * ctx,
            struct sn_tensor  * q,
            struct sn_tensor  * k,
            struct sn_tensor  * v,
            struct sn_tensor  * mask,
            float                 scale,
            float                 max_bias,
            float                 logit_softcap);

    // same as sn_flash_attn_ext, but each q slice attends to its own list of K/V rows
    // q:       [n_embd_k, n_batch, n_head,    ne3]
    // k:       [n_embd_k, n_rows,  n_head_kv, 1  ] shared by all q slices
    // v:       [n_embd_v, n_rows,  n_head_kv, 1  ]
    // mask:    [n_kv,     n_batch, ne32,      ne3]
    // kv_rows: [n_kv,     ne3] I32, mask column i of slice i3 uses row kv_rows[i, i3] of k and v
    // negative rows are padding, their mask entries must be -inf
    SN_API struct sn_tensor * sn_flash_attn_ext_rows(
            struct sn_context * ctx,
            struct sn_tensor  * q,
            struct sn_tensor  * k,
            struct sn_tensor  * v,
            struct sn_tensor  * mask,
            struct sn_tensor  * kv_rows,
            float                 scale,
            float                 max_bias,
            float                 logit_softcap);

    SN_API enum sn_prec sn_flash_attn_ext_get_prec(
            const struct sn_tensor * a);

    // Use finite mask entries as a sparse K/V set. Set 0 to disable.
    // n_kv_max must bound the number of finite entries in every mask row.
    SN_API void sn_flash_attn_ext_set_n_kv_max(
            struct sn_tensor * a,
            int32_t              n_kv_max);

    SN_API void sn_flash_attn_ext_add_sinks(
            struct sn_tensor * a,
            struct sn_tensor * sinks);

    // TODO: needs to be adapted to sn_flash_attn_ext
    SN_API struct sn_tensor * sn_flash_attn_back(
            struct sn_context * ctx,
            struct sn_tensor  * q,
            struct sn_tensor  * k,
            struct sn_tensor  * v,
            struct sn_tensor  * d,
            bool                  masked);

    SN_API struct sn_tensor * sn_ssm_conv(
            struct sn_context * ctx,
            struct sn_tensor  * sx,
            struct sn_tensor  * c);

    SN_API struct sn_tensor * sn_ssm_scan(
            struct sn_context * ctx,
            struct sn_tensor  * s,
            struct sn_tensor  * x,
            struct sn_tensor  * dt,
            struct sn_tensor  * A,
            struct sn_tensor  * B,
            struct sn_tensor  * C,
            struct sn_tensor  * ids,
            int64_t               K);

    // partition into non-overlapping windows with padding if needed
    // example:
    // a:   768   64   64    1
    // w:    14
    // res: 768   14   14    25
    // used in sam
    SN_API struct sn_tensor * sn_win_part(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int                   w);

    // reverse of sn_win_part
    // used in sam
    SN_API struct sn_tensor * sn_win_unpart(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int                   w0,
            int                   h0,
            int                   w);

    SN_API struct sn_tensor * sn_unary(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            enum sn_unary_op    op);

    SN_API struct sn_tensor * sn_unary_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            enum sn_unary_op    op);

    // used in sam
    SN_API struct sn_tensor * sn_get_rel_pos(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            int                   qh,
            int                   kh);

    // used in sam
    SN_API struct sn_tensor * sn_add_rel_pos(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * pw,
            struct sn_tensor  * ph);

    SN_API struct sn_tensor * sn_add_rel_pos_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * pw,
            struct sn_tensor  * ph);

    SN_API struct sn_tensor * sn_rwkv_wkv6(
            struct sn_context * ctx,
            struct sn_tensor  * k,
            struct sn_tensor  * v,
            struct sn_tensor  * r,
            struct sn_tensor  * tf,
            struct sn_tensor  * td,
            struct sn_tensor  * state);

    SN_API struct sn_tensor * sn_gated_linear_attn(
            struct sn_context * ctx,
            struct sn_tensor  * k,
            struct sn_tensor  * v,
            struct sn_tensor  * q,
            struct sn_tensor  * g,
            struct sn_tensor  * state,
            float scale);

    SN_API struct sn_tensor * sn_rwkv_wkv7(
            struct sn_context * ctx,
            struct sn_tensor  * r,
            struct sn_tensor  * w,
            struct sn_tensor  * k,
            struct sn_tensor  * v,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            struct sn_tensor  * state);

    /* Solves a specific equation of the form Ax=B, where A is a triangular matrix
    *  without zeroes on the diagonal (i.e. invertible).
    *  B can have any number of columns, but must have the same number of rows as A
    *  If A is [n, n] and B is [n, m], then the result will be [n, m] as well
    *  Has O(n^3) complexity (unlike most matrix ops out there), so use on cases
    *  where n > 100 sparingly, pre-chunk if necessary.
    *
    *  If left = false, solves xA=B instead
    *  If lower = false, assumes upper triangular instead
    *  If uni = true, assumes diagonal of A to be all ones (will override actual values)
    *
    *  TODO: currently only lower, right, non-unitriangular variant is implemented
    */
    SN_API struct sn_tensor * sn_solve_tri(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            bool                  left,
            bool                  lower,
            bool                  uni);

    // TODO: 增加 sn_gated_delta_net_set_bcast()，让 Q、K 的广播方式（tiled / interleaved）可配 [TAG_SN_GDN_BCAST]
    //
    // tensor shapes (S_k == S_v, H_v % H_k == 0):
    //   q, k  : [S_k, H_k, n_tokens, n_seqs]
    //   v     : [S_v, H_v, n_tokens, n_seqs]
    //   g     : [1, H_v, n_tokens, n_seqs] (scalar gate) or [S_v, H_v, n_tokens, n_seqs] (KDA)
    //   beta  : [1, H_v, n_tokens, n_seqs]
    //   state : [S_v, S_v, H_v, n_seqs] -- initial recurrent state s0
    //
    // the output packs the attention scores [S_v, H_v, n_tokens, n_seqs] followed by K state
    // snapshots, most-recent first (slot 0 = final state, slot s = state s tokens back). K == 1
    // keeps only the final state; when n_tokens < K only slots 0..n_tokens-1 are written.
    // when n_tokens > K only slot 0 is guaranteed; backends may leave slots 1..K-1 unwritten.
    SN_API struct sn_tensor * sn_gated_delta_net(
            struct sn_context * ctx,
            struct sn_tensor  * q,
            struct sn_tensor  * k,
            struct sn_tensor  * v,
            struct sn_tensor  * g,
            struct sn_tensor  * beta,
            struct sn_tensor  * state,
            int64_t               K);

    // DSA lightning indexer
    //
    // q:       [n_embd_idx, n_head_idx, n_batch, ne3 ]
    // k:       [n_embd_idx, 1,          n_kv,    ne3 ]
    // weights: [n_head_idx, n_batch,    1,       ne3 ] !! prescaled !!
    // mask:    [n_kv,       n_batch,    1,       ne33] !! f16 !!
    // res:     [n_kv,       n_batch,    1,       ne3 ]
    //
    // broadcast:
    //   ne3 % ne33 == 0
    //
    SN_API struct sn_tensor * sn_lightning_indexer(
            struct sn_context * ctx,
            struct sn_tensor  * q,
            struct sn_tensor  * k,
            struct sn_tensor  * weights,
            struct sn_tensor  * mask);

    // DeepSeek V4 hyper-connections (ref. https://arxiv.org/pdf/2512.24880)
    // In short these operations are replacements for the original residual connection (x = transformer(x) + x)
    // using a richer representation through streams.
    //
    // hc_comb: mixes [(2 + hc)*hc, n_tokens], scale [3], base [(2 + hc)*hc]
    //          -> [dst_hc, src_hc, n_tokens]
    // logits[dst, src, t] = mixes[2*hc + dst + hc*src, t]*scale[2]
    //                         + base[2*hc + dst + hc*src]
    // Softmax over dst, add eps, normalize over src, then repeat normalization
    // over dst followed by src for iterations 1 through n_iter - 1.
    SN_API struct sn_tensor * sn_dsv4_hc_comb(
            struct sn_context * ctx,
            struct sn_tensor  * mixes,
            struct sn_tensor  * scale,
            struct sn_tensor  * base,
            float                 eps,
            int32_t               n_iter);

    // hc_pre: x [n_embd, hc, n_tokens], weights [hc, n_tokens] -> [n_embd, n_tokens]
    //   result[i, t] = sum_h x[i, h, t]*weights[h, t]
    //
    SN_API struct sn_tensor * sn_dsv4_hc_pre(
            struct sn_context * ctx,
            struct sn_tensor  * x,
            struct sn_tensor  * weights);

    // hc_pre with a per-element gate (Qwen3.8-Flash-Next): gate [n_embd, hc, n_tokens]
    //   result[i, t] = scale*sum_h x[i, h, t]*sigmoid(gate[i, h, t])
    //
    SN_API struct sn_tensor * sn_dsv4_hc_pre_gated(
            struct sn_context * ctx,
            struct sn_tensor  * x,
            struct sn_tensor  * gate,
            float                 scale);

    // hc_post: x [n_embd, n_tokens], residual [n_embd, hc, n_tokens],
    //          post [hc, n_tokens], comb [dst_hc, src_hc, n_tokens]
    //          -> [n_embd, hc, n_tokens]
    //   result[i, dst, t] = x[i, t]*post[dst, t]
    //                       + sum_src residual[i, src, t]*comb[dst, src, t]
    //   comb == NULL uses the identity: result[i, dst, t] = x[i, t]*post[dst, t] + residual[i, dst, t]
    //
    SN_API struct sn_tensor * sn_dsv4_hc_post(
            struct sn_context * ctx,
            struct sn_tensor  * x,
            struct sn_tensor  * residual,
            struct sn_tensor  * post,
            struct sn_tensor  * comb);

    // top-k sparse attention mask: keep the mask cells of the live picks and the extra cells, set the rest to -inf
    //
    // mask:   [n_kv,    m1,  m2,  m3]  f16 or f32, broadcast to the rows of top_k
    // top_k:  [n_top,   ne1, ne2, ne3] i32, picks of each row
    // score:  [n_pick,  ne1, ne2, ne3] f32, can be NULL: a pick is live when its score is above -inf, else every pick is live
    // blocks: [n_blk,   n_pick]        i32, can be NULL: the member cells of each pick, else a pick is a cell
    // extra:  [n_extra, ne1, ne2, ne3] i32, can be NULL: cells of each row kept without a pick
    // res:    [n_kv,    ne1, ne2, ne3] same type as mask
    //
    // res[c, i] = mask[c, i % m] when c is a cell of a live pick of row i or an extra cell of row i, else -inf
    // picks and cells out of range are skipped
    //
    SN_API struct sn_tensor * sn_top_k_mask(
            struct sn_context * ctx,
            struct sn_tensor  * mask,
            struct sn_tensor  * top_k,
            struct sn_tensor  * score,
            struct sn_tensor  * blocks,
            struct sn_tensor  * extra);

    // custom operators

    typedef void (*sn_custom1_op_t)(struct sn_tensor * dst , const struct sn_tensor * a, int ith, int nth, void * userdata);
    typedef void (*sn_custom2_op_t)(struct sn_tensor * dst , const struct sn_tensor * a, const struct sn_tensor * b, int ith, int nth, void * userdata);
    typedef void (*sn_custom3_op_t)(struct sn_tensor * dst , const struct sn_tensor * a, const struct sn_tensor * b, const struct sn_tensor * c, int ith, int nth, void * userdata);

#define SN_N_TASKS_MAX (-1)
    // n_tasks == SN_N_TASKS_MAX means to use max number of tasks

    SN_API struct sn_tensor * sn_map_custom1(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            sn_custom1_op_t     fun,
            int                   n_tasks,
            void                * userdata);

    SN_API struct sn_tensor * sn_map_custom1_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            sn_custom1_op_t     fun,
            int                   n_tasks,
            void                * userdata);

    SN_API struct sn_tensor * sn_map_custom2(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            sn_custom2_op_t     fun,
            int                   n_tasks,
            void                * userdata);

    SN_API struct sn_tensor * sn_map_custom2_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            sn_custom2_op_t     fun,
            int                   n_tasks,
            void                * userdata);

    SN_API struct sn_tensor * sn_map_custom3(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            struct sn_tensor  * c,
            sn_custom3_op_t     fun,
            int                   n_tasks,
            void                * userdata);

    SN_API struct sn_tensor * sn_map_custom3_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * b,
            struct sn_tensor  * c,
            sn_custom3_op_t     fun,
            int                   n_tasks,
            void                * userdata);

    typedef void (*sn_custom_op_t)(struct sn_tensor * dst, int ith, int nth, void * userdata);

    SN_API struct sn_tensor * sn_custom_4d(
            struct sn_context * ctx,
            enum sn_type        type,
            int64_t               ne0,
            int64_t               ne1,
            int64_t               ne2,
            int64_t               ne3,
            struct sn_tensor ** args,
            int                   n_args,
            sn_custom_op_t      fun,
            int                   n_tasks,
            void                * userdata);

    SN_API struct sn_tensor * sn_custom_inplace(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor ** args,
            int                   n_args,
            sn_custom_op_t      fun,
            int                   n_tasks,
            void                * userdata);

    // Busy-wait operator for scheduling and backend testing.
    SN_API struct sn_tensor * sn_sleep(
            struct sn_context * ctx,
            struct sn_tensor  * a,   // wait after this tensor has executed, return value is simply a full view of this tensor
            int32_t               us); // amount of time to wait in microseconds

    // loss function

    SN_API struct sn_tensor * sn_cross_entropy_loss(
            struct sn_context * ctx,
            struct sn_tensor  * a,  // logits
            struct sn_tensor  * b); // labels

    SN_API struct sn_tensor * sn_cross_entropy_loss_back(
            struct sn_context * ctx,
            struct sn_tensor  * a,  // logits
            struct sn_tensor  * b,  // labels
            struct sn_tensor  * c); // gradients of cross_entropy_loss result

    // AdamW optimizer step
    // Paper: https://arxiv.org/pdf/1711.05101v3.pdf
    // PyTorch: https://pytorch.org/docs/stable/generated/torch.optim.AdamW.html
    SN_API struct sn_tensor * sn_opt_step_adamw(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * grad,
            struct sn_tensor  * m,
            struct sn_tensor  * v,
            struct sn_tensor  * adamw_params); // parameters such as the learning rate

    // stochastic gradient descent step (with weight decay)
    SN_API struct sn_tensor * sn_opt_step_sgd(
            struct sn_context * ctx,
            struct sn_tensor  * a,
            struct sn_tensor  * grad,
            struct sn_tensor  * sgd_params); // alpha, weight decay

    // build forward multiple tensors and select one of them for computing
    // this is useful for creating graphs that have constant topology but compute different things based on the input
    //
    // nodes:
    //   | - build forward into the graph but do not compute
    //   c - build forward into the graph and compute
    //
    //    |  |  ...  c  ...  |
    //    |  |  ...  c  ...  |
    //    |  |  ...  c  ...  |
    //   [0  1  ... idx ...  n-1]        <-- sn_build_forward_select(..., n, idx)
    //               c
    //               c
    //
    // example:
    //   struct sn_tensor * curs[3];
    //
    //   curs[0]  = compute0(...);
    //   curs[1]  = compute1(...);
    //   curs[2]  = compute2(...);
    //
    //   int idx = select_branch(some_input);
    //
    //   struct sn_tensor * out = sn_build_forward_select(cgraph, curs, 3, idx);
    //
    SN_API struct sn_tensor * sn_build_forward_select(
            struct sn_cgraph  * cgraph,
            struct sn_tensor ** tensors,
            int                   n_tensors,
            int                   idx);

    SN_API void sn_build_forward_expand(
            struct sn_cgraph  * cgraph,
            struct sn_tensor  * tensor);

    // add the tensor and its parents to the graph without marking them for compute
    // the flag is set later, when the tensor is reached from a node that computes
    SN_API void sn_build_forward_order(
            struct sn_cgraph  * cgraph,
            struct sn_tensor  * tensor);

    SN_API void sn_build_backward_expand(
            struct sn_context *  ctx,        // context for gradient computation
            struct sn_cgraph  *  cgraph,
            struct sn_tensor  ** grad_accs);

    // graph allocation in a context
    SN_API struct sn_cgraph * sn_new_graph       (struct sn_context * ctx); // size = SN_DEFAULT_GRAPH_SIZE, grads = false
    SN_API struct sn_cgraph * sn_new_graph_custom(struct sn_context * ctx, size_t size, bool grads);
    SN_API struct sn_cgraph * sn_graph_dup       (struct sn_context * ctx, struct sn_cgraph * cgraph, bool force_grads);
    SN_API void                 sn_graph_cpy       (struct sn_cgraph * src, struct sn_cgraph * dst);
    SN_API void                 sn_graph_reset     (struct sn_cgraph * cgraph); // set regular grads + optimizer momenta to 0, set loss grad to 1
    SN_API void                 sn_graph_clear     (struct sn_cgraph * cgraph);

    SN_API int                   sn_graph_size   (struct sn_cgraph * cgraph);
    SN_API struct sn_tensor *  sn_graph_node   (struct sn_cgraph * cgraph, int i); // if i < 0, returns nodes[n_nodes + i]
    SN_API struct sn_tensor ** sn_graph_nodes  (struct sn_cgraph * cgraph);
    SN_API int                   sn_graph_n_nodes(struct sn_cgraph * cgraph);

    SN_API void   sn_graph_add_node(struct sn_cgraph * cgraph, struct sn_tensor * tensor);

    SN_API size_t sn_graph_overhead(void);
    SN_API size_t sn_graph_overhead_custom(size_t size, bool grads);

    SN_API struct sn_tensor * sn_graph_get_tensor  (const struct sn_cgraph * cgraph, const char * name);
    SN_API struct sn_tensor * sn_graph_get_grad    (const struct sn_cgraph * cgraph, const struct sn_tensor * node);
    SN_API struct sn_tensor * sn_graph_get_grad_acc(const struct sn_cgraph * cgraph, const struct sn_tensor * node);

    // print info and performance information for the graph
    SN_API void sn_graph_print(const struct sn_cgraph * cgraph);

    // dump the graph into a file using the dot format
    SN_API void sn_graph_dump_dot(const struct sn_cgraph * gb, const struct sn_cgraph * cgraph, const char * filename);

    // TODO these functions were sandwiched in the old optimization interface, is there a better place for them?
    typedef void (*sn_log_callback)(enum sn_log_level level, const char * text, void * user_data);

    // Set callback for all future logging events.
    // If this is not called, or NULL is supplied, everything is output on stderr.
    SN_API void sn_log_get(sn_log_callback * log_callback, void ** user_data);
    SN_API void sn_log_set(sn_log_callback   log_callback, void *  user_data);

    SN_API struct sn_tensor * sn_set_zero(struct sn_tensor * tensor);

    //
    // quantization
    //

    // - sn_quantize_init can be called multiple times with the same type
    //   it will only initialize the quantization tables for the first call or after sn_quantize_free
    //   automatically called by sn_quantize_chunk for convenience
    //
    // - sn_quantize_free will free any memory allocated by sn_quantize_init
    //   call this at the end of the program to avoid memory leaks
    //
    // note: these are thread-safe
    //
    SN_API void sn_quantize_init(enum sn_type type);
    SN_API void sn_quantize_free(void);

    // some quantization type cannot be used without an importance matrix
    SN_API bool sn_quantize_requires_imatrix(enum sn_type type);

    // calls sn_quantize_init internally (i.e. can allocate memory)
    SN_API size_t sn_quantize_chunk(
            enum sn_type   type,
               const float * src,
                      void * dst,
                   int64_t   start,
                   int64_t   nrows,
                   int64_t   n_per_row,
               const float * imatrix);

#ifdef __cplusplus
    // restrict not standard in C++
#    if defined(__GNUC__)
#        define SN_RESTRICT __restrict__
#    elif defined(__clang__)
#        define SN_RESTRICT __restrict
#    elif defined(_MSC_VER)
#        define SN_RESTRICT __restrict
#    else
#        define SN_RESTRICT
#    endif
#else
#    if defined (_MSC_VER) && (__STDC_VERSION__ < 201112L)
#        define SN_RESTRICT __restrict
#    else
#        define SN_RESTRICT restrict
#    endif
#endif
    typedef void (*sn_to_float_t)  (const void  * SN_RESTRICT x, float * SN_RESTRICT y, int64_t k);
    typedef void (*sn_from_float_t)(const float * SN_RESTRICT x, void  * SN_RESTRICT y, int64_t k);

    struct sn_type_traits {
        const char             * type_name;
        int64_t                  blck_size;
        int64_t                  blck_size_interleave; // interleave elements in blocks
        size_t                   type_size;
        bool                     is_quantized;
        sn_to_float_t          to_float;
        sn_from_float_t        from_float_ref;
    };

    SN_API const struct sn_type_traits * sn_get_type_traits(enum sn_type type);

    // sn threadpool
    // TODO: currently, only a few functions are in the base sn API, while the rest are in the CPU backend
    // the goal should be to create an API that other backends can use move everything to the sn base

    // scheduling priorities
    enum sn_sched_priority {
        SN_SCHED_PRIO_LOW = -1,
        SN_SCHED_PRIO_NORMAL,
        SN_SCHED_PRIO_MEDIUM,
        SN_SCHED_PRIO_HIGH,
        SN_SCHED_PRIO_REALTIME
    };

    // threadpool params
    // Use sn_threadpool_params_default() or sn_threadpool_params_init() to populate the defaults
    struct sn_threadpool_params {
        bool                cpumask[SN_MAX_N_THREADS]; // mask of cpu cores (all-zeros means use default affinity settings)
        int                 n_threads;                   // number of threads
        enum sn_sched_priority prio;                   // thread priority
        uint32_t            poll;                        // polling level (0 - no polling, 100 - aggressive polling)
        bool                strict_cpu;                  // strict cpu placement
        bool                paused;                      // start in paused state
    };

    struct sn_threadpool;     // forward declaration, see sn.c

    typedef struct sn_threadpool * sn_threadpool_t;

    SN_API struct sn_threadpool_params sn_threadpool_params_default(int n_threads);
    SN_API void                          sn_threadpool_params_init   (struct sn_threadpool_params * p, int n_threads);
    SN_API bool                          sn_threadpool_params_match  (const struct sn_threadpool_params * p0, const struct sn_threadpool_params * p1);

#ifdef  __cplusplus
}
#endif
