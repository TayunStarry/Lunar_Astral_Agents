#include "amx.h"
#include "common.h"
#include "mmq.h"
#include "backend_impl.h"
#include "selenode_backend.h"
#include "impl.h"
#include "selenode_cpu.h"
#include "traits.h"

#if defined(__linux__)
#include <sys/syscall.h>
#include <unistd.h>
#endif

#include <cstdlib>
#include <cstring>
#include <memory>

#if defined(__AMX_INT8__) && defined(__AVX512VNNI__)

// AMX type_trais
namespace sn::cpu::amx {
class tensor_traits : public sn::cpu::tensor_traits {
    bool work_size(int /* n_threads */, const struct sn_tensor * op, size_t & size) override {
        size = sn_backend_amx_desired_wsize(op);
        return true;
    }

    bool compute_forward(struct sn_compute_params * params, struct sn_tensor * op) override {
        if (op->op == SN_OP_MUL_MAT) {
            sn_backend_amx_mul_mat(params, op);
            return true;
        }
        return false;
    }
};

static sn::cpu::tensor_traits * get_tensor_traits(sn_backend_buffer_t, struct sn_tensor *) {
    static tensor_traits traits;
    return &traits;
}
}  // namespace sn::cpu::amx

// AMX buffer interface
static void sn_backend_amx_buffer_free_buffer(sn_backend_buffer_t buffer) {
    free(buffer->context);
}

static void * sn_backend_amx_buffer_get_base(sn_backend_buffer_t buffer) {
    return (void *) (buffer->context);
}

static enum sn_status sn_backend_amx_buffer_init_tensor(sn_backend_buffer_t buffer, struct sn_tensor * tensor) {
    tensor->extra = (void *) sn::cpu::amx::get_tensor_traits(buffer, tensor);

    SN_UNUSED(buffer);
    return SN_STATUS_SUCCESS;
}

static void sn_backend_amx_buffer_memset_tensor(sn_backend_buffer_t buffer, struct sn_tensor * tensor,
                                                  uint8_t value, size_t offset, size_t size) {
    memset((char *) tensor->data + offset, value, size);

    SN_UNUSED(buffer);
}

static void sn_backend_amx_buffer_set_tensor(sn_backend_buffer_t buffer, struct sn_tensor * tensor,
                                               const void * data, size_t offset, size_t size) {
    if (qtype_has_amx_kernels(tensor->type)) {
        SN_LOG_DEBUG("%s: amx repack tensor %s of type %s\n", __func__, tensor->name, sn_type_name(tensor->type));
        sn_backend_amx_convert_weight(tensor, data, offset, size);
    } else {
        memcpy((char *) tensor->data + offset, data, size);
    }

    SN_UNUSED(buffer);
}

/*
// need to figure what we need to do with buffer->extra.
static void sn_backend_amx_buffer_get_tensor(sn_backend_buffer_t buffer, const struct sn_tensor * tensor, void * data, size_t offset, size_t size) {
    SN_ASSERT(!qtype_has_amx_kernels(tensor->type));
    memcpy(data, (const char *)tensor->data + offset, size);

    SN_UNUSED(buffer);
}

static bool sn_backend_amx_buffer_cpy_tensor(sn_backend_buffer_t buffer, const struct sn_tensor * src, struct sn_tensor * dst) {
    if (sn_backend_buffer_is_host(src->buffer)) {
        if (qtype_has_amx_kernels(src->type)) {
            sn_backend_amx_convert_weight(dst, src->data, 0, sn_nbytes(dst));
        } else {
            memcpy(dst->data, src->data, sn_nbytes(src));
        }
        return true;
    }
    return false;

    SN_UNUSED(buffer);
}
*/

static void sn_backend_amx_buffer_clear(sn_backend_buffer_t buffer, uint8_t value) {
    memset(buffer->context, value, buffer->size);
}

static sn_backend_buffer_i sn_backend_amx_buffer_interface = {
    /* .free_buffer     = */ sn_backend_amx_buffer_free_buffer,
    /* .get_base        = */ sn_backend_amx_buffer_get_base,
    /* .init_tensor     = */ sn_backend_amx_buffer_init_tensor,
    /* .memset_tensor   = */ sn_backend_amx_buffer_memset_tensor,
    /* .set_tensor      = */ sn_backend_amx_buffer_set_tensor,
    /* .get_tensor      = */ nullptr,
    /* .set_tensor_2d   = */ nullptr,
    /* .get_tensor_2d   = */ nullptr,
    /* .cpy_tensor      = */ nullptr,
    /* .clear           = */ sn_backend_amx_buffer_clear,
    /* .reset           = */ nullptr,
    /* .set_tensor_n    = */ NULL,
    /* .get_tensor_n    = */ NULL,
    /* .cpy_tensor_n    = */ NULL,
};

static const char * sn_backend_amx_buffer_type_get_name(sn_backend_buffer_type_t buft) {
    return "AMX";

    SN_UNUSED(buft);
}

static sn_backend_buffer_t sn_backend_amx_buffer_type_alloc_buffer(sn_backend_buffer_type_t buft, size_t size) {
    void * data = sn_aligned_malloc(size);
    if (data == NULL) {
        fprintf(stderr, "%s: failed to allocate buffer of size %zu\n", __func__, size);
        return NULL;
    }

    return sn_backend_buffer_init(buft, sn_backend_amx_buffer_interface, data, size);
}

static size_t sn_backend_amx_buffer_type_get_alignment(sn_backend_buffer_type_t buft) {
    return TENSOR_ALIGNMENT;

    SN_UNUSED(buft);
}

namespace sn::cpu::amx {
class extra_buffer_type : sn::cpu::extra_buffer_type {
    bool supports_op(sn_backend_dev_t, const struct sn_tensor * op) override {
        if (op->op != SN_OP_MUL_MAT) {
            return false;
        }
        auto * src0 = op->src[0];
        auto * src1 = op->src[1];

        if (!sn_is_contiguous(src0) || !sn_is_contiguous(src1)) {
            return false;
        }
        if (!src0->buffer || src0->buffer->buft != sn_backend_amx_buffer_type()) {
            return false;
        }
        if (src1->buffer && !sn_backend_buft_is_host(src1->buffer->buft)) {
            return false;
        }
        if (op->ne[0] % (TILE_N * 2)) {
            return false;
        }
        int alignment;
        switch (src0->type) {
            case SN_TYPE_Q4_0:
            case SN_TYPE_Q4_1:
            case SN_TYPE_Q8_0:
                alignment = TILE_K;
                break;
            case SN_TYPE_Q4_K:
            case SN_TYPE_Q5_K:
            case SN_TYPE_Q6_K:
            case SN_TYPE_IQ4_XS:
                alignment = 256; // QK_K
                break;
            case SN_TYPE_F16:
                alignment = 16;
                break;
            default:
                return false;
        }
        if (src0->ne[0] % alignment) {
            return false;
        }
        if (src1->type != SN_TYPE_F32) {
            return false;
        }
        return true;
    }

    sn::cpu::tensor_traits * get_tensor_traits(const struct sn_tensor * op) override {
        if (op->op == SN_OP_MUL_MAT && op->src[0]->buffer &&
            op->src[0]->buffer->buft == sn_backend_amx_buffer_type()) {
            return (sn::cpu::tensor_traits *) op->src[0]->extra;
        }

        return nullptr;
    }
};
}  // namespace sn::cpu::amx

static size_t sn_backend_amx_buffer_type_get_alloc_size(sn_backend_buffer_type_t buft, const sn_tensor * tensor) {
    return sn_backend_amx_get_alloc_size(tensor);

    SN_UNUSED(buft);
}

#define ARCH_GET_XCOMP_PERM     0x1022
#define ARCH_REQ_XCOMP_PERM     0x1023
#define XFEATURE_XTILECFG       17
#define XFEATURE_XTILEDATA      18

static bool sn_amx_init() {
#if defined(__linux__)
    if (syscall(SYS_arch_prctl, ARCH_REQ_XCOMP_PERM, XFEATURE_XTILEDATA)) {
        fprintf(stderr, "AMX is not ready to be used!\n");
        return false;
    }
    return true;
#elif defined(_WIN32)
    return true;
#else
    return false;
#endif
}

sn_backend_buffer_type_t sn_backend_amx_buffer_type() {
    static struct sn_backend_buffer_type sn_backend_buffer_type_amx = {
        /* .iface = */ {
                        /* .get_name            = */ sn_backend_amx_buffer_type_get_name,
                        /* .alloc_buffer        = */ sn_backend_amx_buffer_type_alloc_buffer,
                        /* .alloc_buffer_n      = */ nullptr,
                        /* .get_alignment       = */ sn_backend_amx_buffer_type_get_alignment,
                        /* .get_max_size        = */ nullptr,  // defaults to SIZE_MAX
                        /* .get_alloc_size      = */ sn_backend_amx_buffer_type_get_alloc_size,
                        /* .get_alloc_size_n    = */ NULL,
                        /* .is_host             = */ nullptr,
                        },
        /* .device  = */ sn_backend_reg_dev_get(sn_backend_cpu_reg(), 0),
        /* .context = */ new sn::cpu::amx::extra_buffer_type(),
    };

    if (!sn_amx_init()) {
        return nullptr;
    }

    return &sn_backend_buffer_type_amx;
}

#endif  // defined(__AMX_INT8__) && defined(__AVX512VNNI__)
