// Note: porting this file to C++ is a work in progress

#ifdef _WIN32
#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#ifndef NOMINMAX
#   define NOMINMAX
#endif
#include <windows.h>
#endif

#include "selenode_backend.h"
#include "backend_impl.h"
#include "selenode_alloc.h"
#include "impl.h"

#include <assert.h>
#include <limits.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <algorithm>
#include <unordered_map>
#include <vector>

#ifdef __APPLE__
#include <sys/types.h>
#include <sys/sysctl.h>
#endif


// backend buffer type

const char * sn_backend_buft_name(sn_backend_buffer_type_t buft) {
    SN_ASSERT(buft);
    return buft->iface.get_name(buft);
}

sn_backend_buffer_t sn_backend_buft_alloc_buffer(sn_backend_buffer_type_t buft, size_t size) {
    SN_ASSERT(buft);
    if (size == 0) {
        // return a dummy buffer for zero-sized allocations
        return sn_backend_buffer_init(buft, {}, NULL, 0);
    }
    return buft->iface.alloc_buffer(buft, size);
}

// shared planning logic for allocating a list of tensors into one or more buffers of the given type
struct sn_backend_buft_alloc_buffer_n_plan_item {
    size_t size;  // total bytes for this buffer
    int    first; // first tensor index (inclusive)
    int    last;  // last tensor index (exclusive)
};

using sn_backend_buft_alloc_buffer_n_plan_t = std::vector<sn_backend_buft_alloc_buffer_n_plan_item>;

static sn_backend_buft_alloc_buffer_n_plan_t sn_backend_buft_alloc_buffer_n_plan(
        sn_backend_buffer_type_t buft, struct sn_tensor ** tensors, int n_tensors) {
    sn_backend_buft_alloc_buffer_n_plan_t plan;

    const size_t alignment = sn_backend_buft_get_alignment(buft);
    const size_t max_size  = sn_backend_buft_get_max_size(buft);

    size_t cur_buf_size = 0;
    int    first        = 0;

    for (int i = 0; i < n_tensors; i++) {
        size_t this_size = 0;
        struct sn_tensor * t = tensors[i];
        if (t->data == NULL && t->view_src == NULL) {
            this_size = SN_PAD(sn_backend_buft_get_alloc_size(buft, t), alignment);
        }

        // flush the current buffer if adding this tensor would exceed max_size
        if (cur_buf_size > 0 && (cur_buf_size + this_size) > max_size) {
            plan.push_back({ cur_buf_size, first, i });
            cur_buf_size = this_size;
            first        = i;
        } else {
            cur_buf_size += this_size;
        }
    }

    if (cur_buf_size > 0) {
        plan.push_back({ cur_buf_size, first, n_tensors });
    }

    return plan;
}

// default implementation of alloc_buffer_n
// allocates tensors from a list into one or more buffers of the given type
static sn_backend_buffer_t sn_backend_buft_alloc_buffer_n_default(sn_backend_buffer_type_t buft, struct sn_tensor ** tensors, int n_tensors) {
    const sn_backend_buft_alloc_buffer_n_plan_t plan = sn_backend_buft_alloc_buffer_n_plan(buft, tensors, n_tensors);

    std::vector<sn_backend_buffer_t> buffers;
    buffers.reserve(plan.size());

    for (const sn_backend_buft_alloc_buffer_n_plan_item & item : plan) {
        sn_backend_buffer_t buffer = sn_backend_buft_alloc_buffer(buft, item.size);
        if (buffer == NULL) {
            SN_LOG_ERROR("%s: failed to allocate %s buffer of size %zu\n", __func__, sn_backend_buft_name(buft), item.size);
            for (sn_backend_buffer_t b : buffers) {
                sn_backend_buffer_free(b);
            }
            return NULL;
        }

        struct sn_tallocr tallocr = sn_tallocr_new(buffer);

        // allocate tensors in the current buffer
        struct sn_tensor * t_failed = NULL;
        for (int j = item.first; j < item.last; j++) {
            struct sn_tensor * t = tensors[j];
            if (t->data == NULL) {
                if (t->view_src == NULL) {
                    if (sn_tallocr_alloc(&tallocr, t) != SN_STATUS_SUCCESS) {
                        t_failed = t;
                        break;
                    }
                } else if (t->buffer == NULL) {
                    if (sn_backend_view_init(t) != SN_STATUS_SUCCESS) {
                        t_failed = t;
                        break;
                    }
                }
            } else {
                if (t->view_src != NULL && t->buffer == NULL) {
                    // view of a pre-allocated tensor
                    if (sn_backend_view_init(t) != SN_STATUS_SUCCESS) {
                        t_failed = t;
                        break;
                    }
                }
            }
        }
        if (t_failed != NULL) {
            SN_LOG_ERROR("%s: failed to initialize tensor %s\n", __func__, t_failed->name);
            for (sn_backend_buffer_t b : buffers) {
                sn_backend_buffer_free(b);
            }
            sn_backend_buffer_free(buffer);
            return NULL;
        }

        buffers.push_back(buffer);
    }

    if (buffers.empty()) {
        return NULL;
    }

    if (buffers.size() == 1) {
        return buffers[0];
    }

    return sn_backend_multi_buffer_alloc_buffer(buffers.data(), buffers.size());
}

// default implementation of get_alloc_size_n
// returns the total size that alloc_buffer_n_default would allocate for the given tensors
static size_t sn_backend_buft_get_alloc_size_n_default(sn_backend_buffer_type_t buft, struct sn_tensor ** tensors, int n_tensors) {
    const sn_backend_buft_alloc_buffer_n_plan_t plan = sn_backend_buft_alloc_buffer_n_plan(buft, tensors, n_tensors);

    size_t total = 0;
    for (const sn_backend_buft_alloc_buffer_n_plan_item & item : plan) {
        total += item.size;
    }
    return total;
}

sn_backend_buffer_t sn_backend_buft_alloc_buffer_n(sn_backend_buffer_type_t buft, struct sn_tensor ** tensors, int n_tensors) {
    SN_ASSERT(buft);
    if (buft->iface.alloc_buffer_n) {
        return buft->iface.alloc_buffer_n(buft, tensors, n_tensors);
    }
    return sn_backend_buft_alloc_buffer_n_default(buft, tensors, n_tensors);
}

size_t sn_backend_buft_get_alignment(sn_backend_buffer_type_t buft) {
    SN_ASSERT(buft);
    return buft->iface.get_alignment(buft);
}

size_t sn_backend_buft_get_max_size(sn_backend_buffer_type_t buft) {
    SN_ASSERT(buft);
    // get_max_size is optional, defaults to SIZE_MAX
    if (buft->iface.get_max_size) {
        return buft->iface.get_max_size(buft);
    }
    return SIZE_MAX;
}

size_t sn_backend_buft_get_alloc_size(sn_backend_buffer_type_t buft, const struct sn_tensor * tensor) {
    SN_ASSERT(buft);
    // get_alloc_size is optional, defaults to sn_nbytes
    if (buft->iface.get_alloc_size) {
        size_t size = buft->iface.get_alloc_size(buft, tensor);
        assert(size >= sn_nbytes(tensor));

        // [TAG_ALLOC_SIZE_EXPAND]
        // if you hit this assert, update sn_backend_op_alloc_size_may_expand() accordingly
        SN_ASSERT(size <= sn_nbytes(tensor) ||
                    sn_op_is_empty(tensor->op) ||
                    sn_is_quantized(tensor->type) || // [TAG_ALLOC_SIZE_EXPAND]
                    sn_op_alloc_size_may_expand(tensor->op));

        return size;
    }
    return sn_nbytes(tensor);
}

size_t sn_backend_buft_get_alloc_size_n(sn_backend_buffer_type_t buft, struct sn_tensor ** tensors, int n_tensors) {
    SN_ASSERT(buft);
    if (buft->iface.get_alloc_size_n) {
        return buft->iface.get_alloc_size_n(buft, tensors, n_tensors);
    }
    return sn_backend_buft_get_alloc_size_n_default(buft, tensors, n_tensors);
}

bool sn_backend_buft_is_host(sn_backend_buffer_type_t buft) {
    SN_ASSERT(buft);
    if (buft->iface.is_host) {
        return buft->iface.is_host(buft);
    }
    return false;
}

sn_backend_dev_t sn_backend_buft_get_device(sn_backend_buffer_type_t buft) {
    SN_ASSERT(buft);
    return buft->device;
}

// backend buffer

sn_backend_buffer_t sn_backend_buffer_init(
               sn_backend_buffer_type_t buft,
        struct sn_backend_buffer_i      iface,
               void *                     context,
               size_t                     size) {
    sn_backend_buffer_t buffer = new sn_backend_buffer {
        /* .interface = */ iface,
        /* .buft      = */ buft,
        /* .context   = */ context,
        /* .size      = */ size,
        /* .usage     = */ SN_BACKEND_BUFFER_USAGE_ANY
    };

    return buffer;
}

const char * sn_backend_buffer_name(sn_backend_buffer_t buffer) {
    return sn_backend_buft_name(sn_backend_buffer_get_type(buffer));
}

void sn_backend_buffer_free(sn_backend_buffer_t buffer) {
    if (buffer == NULL) {
        return;
    }

    if (buffer->iface.free_buffer != NULL) {
        buffer->iface.free_buffer(buffer);
    }
    delete buffer;
}

size_t sn_backend_buffer_get_size(sn_backend_buffer_t buffer) {
    SN_ASSERT(buffer);
    return buffer->size;
}

void * sn_backend_buffer_get_base(sn_backend_buffer_t buffer) {
    SN_ASSERT(buffer);
    // get_base is optional if the buffer is zero-sized
    if (!sn_backend_buffer_is_meta(buffer) && buffer->size == 0) {
        return NULL;
    }

    // FIXME JG: a multi_buffer has a non-zero size, according to the above comment get_base is not optional,
    //     I don't know whether the above comment is correct
    if (!buffer->iface.get_base) {
        return NULL;
    }

    void * base = buffer->iface.get_base(buffer);

    SN_ASSERT(base != NULL && "backend buffer base cannot be NULL");

    return base;
}

enum sn_status sn_backend_buffer_init_tensor(sn_backend_buffer_t buffer, struct sn_tensor * tensor) {
    SN_ASSERT(buffer);
    // init_tensor is optional
    if (buffer->iface.init_tensor) {
        return buffer->iface.init_tensor(buffer, tensor);
    }
    return SN_STATUS_SUCCESS;
}

void sn_backend_buffer_clear(sn_backend_buffer_t buffer, uint8_t value) {
    SN_ASSERT(buffer);
    // clear is optional if the buffer is zero-sized
    if (buffer->size == 0) {
        return;
    }

    buffer->iface.clear(buffer, value);
}

size_t sn_backend_buffer_get_alignment(sn_backend_buffer_t buffer) {
    return sn_backend_buft_get_alignment(sn_backend_buffer_get_type(buffer));
}

size_t sn_backend_buffer_get_max_size(sn_backend_buffer_t buffer) {
    return sn_backend_buft_get_max_size(sn_backend_buffer_get_type(buffer));
}

size_t sn_backend_buffer_get_alloc_size(sn_backend_buffer_t buffer, const struct sn_tensor * tensor) {
    return sn_backend_buft_get_alloc_size(sn_backend_buffer_get_type(buffer), tensor);
}

bool sn_backend_buffer_is_host(sn_backend_buffer_t buffer) {
    return sn_backend_buft_is_host(sn_backend_buffer_get_type(buffer));
}

void sn_backend_buffer_set_usage(sn_backend_buffer_t buffer, enum sn_backend_buffer_usage usage) {
    SN_ASSERT(buffer);
    buffer->usage = usage;

    // FIXME: add a generic callback to the buffer interface
    if (sn_backend_buffer_is_multi_buffer(buffer)) {
        sn_backend_multi_buffer_set_usage(buffer, usage);
    } else if (sn_backend_buffer_is_meta(buffer)) {
        sn_backend_meta_buffer_set_usage(buffer, usage);
    }
}

enum sn_backend_buffer_usage sn_backend_buffer_get_usage(sn_backend_buffer_t buffer) {
    SN_ASSERT(buffer);
    return buffer->usage;
}

sn_backend_buffer_type_t sn_backend_buffer_get_type(sn_backend_buffer_t buffer) {
    SN_ASSERT(buffer);
    return buffer->buft;
}

void sn_backend_buffer_reset(sn_backend_buffer_t buffer) {
    SN_ASSERT(buffer);
    if (buffer->iface.reset) {
        buffer->iface.reset(buffer);
    }
}

bool sn_backend_buffer_copy_tensor(const struct sn_tensor * src, struct sn_tensor * dst) {
    sn_backend_buffer_t dst_buf = dst->view_src ? dst->view_src->buffer : dst->buffer;
    if (dst_buf->iface.cpy_tensor) {
        return dst_buf->iface.cpy_tensor(dst_buf, src, dst);
    }
    return false;
}

// backend

sn_guid_t sn_backend_guid(sn_backend_t backend) {
    if (backend == NULL) {
        return NULL;
    }
    return backend->guid;
}

const char * sn_backend_name(sn_backend_t backend) {
    if (backend == NULL) {
        return "NULL";
    }
    return backend->iface.get_name(backend);
}

void sn_backend_free(sn_backend_t backend) {
    if (backend == NULL) {
        return;
    }

    backend->iface.free(backend);
}

sn_backend_buffer_type_t sn_backend_get_default_buffer_type(sn_backend_t backend) {
    SN_ASSERT(backend);
    return sn_backend_dev_buffer_type(backend->device);
}

sn_backend_buffer_t sn_backend_alloc_buffer(sn_backend_t backend, size_t size) {
    return sn_backend_buft_alloc_buffer(sn_backend_get_default_buffer_type(backend), size);
}

size_t sn_backend_get_alignment(sn_backend_t backend) {
    return sn_backend_buft_get_alignment(sn_backend_get_default_buffer_type(backend));
}

size_t sn_backend_get_max_size(sn_backend_t backend) {
    return sn_backend_buft_get_max_size(sn_backend_get_default_buffer_type(backend));
}

template <typename cb_get_buffer>
static void sn_backend_tensor_buft_groups(size_t n_tensors, cb_get_buffer && get_buffer, std::vector<std::vector<size_t>> & groups) {
    std::unordered_map<sn_backend_buffer_type_t, size_t> buft_idx;
    groups.clear();
    for (size_t i = 0; i < n_tensors; i++) {
        sn_backend_buffer_t buf = get_buffer(i);
        auto it = buft_idx.find(buf->buft);
        if (it == buft_idx.end()) {
            buft_idx[buf->buft] = groups.size();
            groups.emplace_back();
        }
        groups[buft_idx[buf->buft]].push_back(i);
    }
}

static bool sn_backend_tensor_batch_is_2d(
        const struct sn_tensor * const * tensors,
        const size_t * offsets,
        const size_t * sizes,
        const size_t * data_offsets,
        size_t n_tensors,
        size_t * base_offset,
        size_t * size,
        size_t * stride_tensor,
        size_t * stride_data) {
    if (n_tensors <= 1) {
        return false;
    }

    const struct sn_tensor * tensor = tensors[0];
    const size_t size0 = sizes[0];

    if (size0 == 0 || offsets[1] < offsets[0] || data_offsets[1] < data_offsets[0]) {
        return false;
    }

    const size_t stride_tensor0 = offsets[1] - offsets[0];
    const size_t stride_data0   = data_offsets[1] - data_offsets[0];

    for (size_t i = 1; i < n_tensors; i++) {
        if (tensors[i] != tensor || sizes[i] != size0) {
            return false;
        }
        if (offsets[i] != offsets[0] + i*stride_tensor0 || data_offsets[i] != data_offsets[0] + i*stride_data0) {
            return false;
        }
    }

    *base_offset   = offsets[0];
    *size          = size0;
    *stride_tensor = stride_tensor0;
    *stride_data   = stride_data0;

    return true;
}

void sn_backend_tensor_set_async(sn_backend_t backend, struct sn_tensor * tensor, const void * data, size_t offset, size_t size) {
    SN_ASSERT(backend);
    SN_ASSERT(tensor);
    SN_ASSERT(tensor->data != NULL && "tensor not allocated");
    SN_ASSERT(offset + size <= sn_nbytes(tensor) && "tensor write out of bounds");

    if (backend->iface.set_tensor_async == NULL) {
        sn_backend_synchronize(backend);
        sn_backend_tensor_set(tensor, data, offset, size);
    } else {
        backend->iface.set_tensor_async(backend, tensor, data, offset, size);
    }
}

void sn_backend_tensor_get_async(sn_backend_t backend, const struct sn_tensor * tensor, void * data, size_t offset, size_t size) {
    SN_ASSERT(backend);
    SN_ASSERT(tensor);
    SN_ASSERT(tensor->data != NULL && "tensor not allocated");
    SN_ASSERT(offset + size <= sn_nbytes(tensor) && "tensor read out of bounds");

    if (backend->iface.get_tensor_async == NULL) {
        sn_backend_synchronize(backend);
        sn_backend_tensor_get(tensor, data, offset, size);
    } else {
        backend->iface.get_tensor_async(backend, tensor, data, offset, size);
    }
}

void sn_backend_tensor_set_2d_async(sn_backend_t backend, struct sn_tensor * tensor, const void * data, size_t offset, size_t size,
            size_t n_copies, size_t stride_tensor, size_t stride_data) {
    SN_ASSERT(backend);
    SN_ASSERT(tensor);
    SN_ASSERT(tensor->data != NULL && "tensor not allocated");

    if (n_copies <= 1 || backend->iface.set_tensor_2d_async == NULL) {
        for (size_t i = 0; i < n_copies; i++) {
            sn_backend_tensor_set_async(backend, tensor, (const char *) data + i*stride_data, offset + i*stride_tensor, size);
        }
        return;
    }
    if (size == 0) {
        return;
    }

    SN_ASSERT(tensor->data != NULL && "tensor not allocated");
    SN_ASSERT(offset + (n_copies-1)*stride_tensor + size <= sn_nbytes(tensor) && "tensor write out of bounds");
    backend->iface.set_tensor_2d_async(backend, tensor, data, offset, size, n_copies, stride_tensor, stride_data);
}

void sn_backend_tensor_get_2d_async(sn_backend_t backend, const struct sn_tensor * tensor, void * data, size_t offset, size_t size,
            size_t n_copies, size_t stride_tensor, size_t stride_data) {
    SN_ASSERT(backend);
    SN_ASSERT(tensor);
    SN_ASSERT(tensor->data != NULL && "tensor not allocated");

    if (n_copies <= 1 || backend->iface.get_tensor_2d_async == NULL) {
        for (size_t i = 0; i < n_copies; i++) {
            sn_backend_tensor_get_async(backend, tensor, (char *) data + i*stride_data, offset + i*stride_tensor, size);
        }
        return;
    }
    if (size == 0) {
        return;
    }

    SN_ASSERT(tensor->data != NULL && "tensor not allocated");
    SN_ASSERT(offset + (n_copies-1)*stride_tensor + size <= sn_nbytes(tensor) && "tensor read out of bounds");
    backend->iface.get_tensor_2d_async(backend, tensor, data, offset, size, n_copies, stride_tensor, stride_data);
}

void sn_backend_tensor_set(struct sn_tensor * tensor, const void * data, size_t offset, size_t size) {
    SN_ASSERT(tensor);
    sn_backend_buffer_t buf = tensor->view_src ? tensor->view_src->buffer : tensor->buffer;
    SN_ASSERT(buf != NULL && "tensor buffer not set");

    if (size == 0) {
        return;
    }

    SN_ASSERT(tensor->data != NULL && "tensor not allocated");
    SN_ASSERT(offset + size <= sn_nbytes(tensor) && "tensor write out of bounds");

    buf->iface.set_tensor(buf, tensor, data, offset, size);
}

void sn_backend_tensor_get(const struct sn_tensor * tensor, void * data, size_t offset, size_t size) {
    SN_ASSERT(tensor);
    sn_backend_buffer_t buf = tensor->view_src ? tensor->view_src->buffer : tensor->buffer;
    SN_ASSERT(buf != NULL && "tensor buffer not set");

    if (size == 0) {
        return;
    }

    SN_ASSERT(tensor->data != NULL && "tensor not allocated");
    SN_ASSERT(offset + size <= sn_nbytes(tensor) && "tensor read out of bounds");

    buf->iface.get_tensor(buf, tensor, data, offset, size);
}

void sn_backend_tensor_set_2d(struct sn_tensor * tensor, const void * data, size_t offset, size_t size,
            size_t n_copies, size_t stride_tensor, size_t stride_data) {
    SN_ASSERT(tensor);
    sn_backend_buffer_t buf = tensor->view_src ? tensor->view_src->buffer : tensor->buffer;
    SN_ASSERT(buf != NULL && "tensor buffer not set");

    if (n_copies <= 1 || buf->iface.set_tensor_2d == NULL) {
        for (size_t i = 0; i < n_copies; i++) {
            sn_backend_tensor_set(tensor, (const char *) data + i*stride_data, offset + i*stride_tensor, size);
        }
        return;
    }
    if (size == 0) {
        return;
    }

    SN_ASSERT(tensor->data != NULL && "tensor not allocated");
    SN_ASSERT(offset + (n_copies-1)*stride_tensor + size <= sn_nbytes(tensor) && "tensor write out of bounds");

    buf->iface.set_tensor_2d(buf, tensor, data, offset, size, n_copies, stride_tensor, stride_data);
}

void sn_backend_tensor_get_2d(const struct sn_tensor * tensor, void * data, size_t offset, size_t size,
            size_t n_copies, size_t stride_tensor, size_t stride_data) {
    SN_ASSERT(tensor);
    sn_backend_buffer_t buf = tensor->view_src ? tensor->view_src->buffer : tensor->buffer;
    SN_ASSERT(buf != NULL && "tensor buffer not set");

    if (n_copies <= 1 || buf->iface.get_tensor_2d == NULL) {
        for (size_t i = 0; i < n_copies; i++) {
            sn_backend_tensor_get(tensor, (char *) data + i*stride_data, offset + i*stride_tensor, size);
        }
        return;
    }
    if (size == 0) {
        return;
    }

    SN_ASSERT(tensor->data != NULL && "tensor not allocated");
    SN_ASSERT(offset + (n_copies-1)*stride_tensor + size <= sn_nbytes(tensor) && "tensor read out of bounds");

    buf->iface.get_tensor_2d(buf, tensor, data, offset, size, n_copies, stride_tensor, stride_data);
}

void sn_backend_tensor_set_n(struct sn_tensor * const * tensors, const void * data,
        const size_t * offsets, const size_t * sizes, const size_t * data_offsets, size_t n_tensors) {
    if (n_tensors == 0) {
        return;
    }

    std::vector<const void *> data_ptrs(n_tensors);
    for (size_t i = 0; i < n_tensors; i++) {
        data_ptrs[i] = (const char *) data + data_offsets[i];
    }

    sn_backend_buffer_t buf = NULL;
    bool same_buft = true;

    for (size_t i = 0; i < n_tensors; i++) {
        SN_ASSERT(tensors[i] != NULL);
        sn_backend_buffer_t tensor_buf = tensors[i]->view_src ? tensors[i]->view_src->buffer : tensors[i]->buffer;
        SN_ASSERT(tensor_buf != NULL && "tensor buffer not set");
        SN_ASSERT(tensors[i]->data != NULL && "tensor not allocated");
        SN_ASSERT(offsets[i] + sizes[i] <= sn_nbytes(tensors[i]) && "tensor write out of bounds");

        if (buf == NULL) {
            buf = tensor_buf;
        } else if (buf->buft != tensor_buf->buft) {
            same_buft = false;
        }
    }

    if (same_buft && buf->iface.set_tensor_n != NULL) {
        buf->iface.set_tensor_n(buf, tensors, data_ptrs.data(), offsets, sizes, n_tensors);
        return;
    }

    if (!same_buft) {
        std::vector<std::vector<size_t>> groups;
        sn_backend_tensor_buft_groups(n_tensors, [&](size_t i) {
            return tensors[i]->view_src ? tensors[i]->view_src->buffer : tensors[i]->buffer;
        }, groups);

        for (size_t g = 0; g < groups.size(); g++) {
            std::vector<sn_tensor *> g_tensors;
            std::vector<size_t> g_offsets;
            std::vector<size_t> g_sizes;
            std::vector<size_t> g_data_offsets;
            g_tensors.reserve(groups[g].size());
            g_offsets.reserve(groups[g].size());
            g_sizes.reserve(groups[g].size());
            g_data_offsets.reserve(groups[g].size());

            for (size_t i : groups[g]) {
                g_tensors.push_back(tensors[i]);
                g_offsets.push_back(offsets[i]);
                g_sizes.push_back(sizes[i]);
                g_data_offsets.push_back(data_offsets[i]);
            }

            sn_backend_tensor_set_n(g_tensors.data(), data, g_offsets.data(), g_sizes.data(), g_data_offsets.data(), g_tensors.size());
        }
        return;
    }

    size_t base_offset = 0, size = 0, stride_tensor = 0, stride_data = 0;
    if (sn_backend_tensor_batch_is_2d(tensors, offsets, sizes, data_offsets, n_tensors,
                &base_offset, &size, &stride_tensor, &stride_data)) {
        sn_backend_tensor_set_2d(tensors[0], data_ptrs[0], base_offset, size,
                n_tensors, stride_tensor, stride_data);
        return;
    }

    for (size_t i = 0; i < n_tensors; i++) {
        sn_backend_tensor_set(tensors[i], data_ptrs[i], offsets[i], sizes[i]);
    }
}

void sn_backend_tensor_get_n(const struct sn_tensor * const * tensors, void * data,
        const size_t * offsets, const size_t * sizes, const size_t * data_offsets, size_t n_tensors) {
    if (n_tensors == 0) {
        return;
    }

    std::vector<void *> data_ptrs(n_tensors);
    for (size_t i = 0; i < n_tensors; i++) {
        data_ptrs[i] = (char *) data + data_offsets[i];
    }

    sn_backend_buffer_t buf = NULL;
    bool same_buft = true;

    for (size_t i = 0; i < n_tensors; i++) {
        SN_ASSERT(tensors[i] != NULL);
        sn_backend_buffer_t tensor_buf = tensors[i]->view_src ? tensors[i]->view_src->buffer : tensors[i]->buffer;
        SN_ASSERT(tensor_buf != NULL && "tensor buffer not set");
        SN_ASSERT(tensors[i]->data != NULL && "tensor not allocated");
        SN_ASSERT(offsets[i] + sizes[i] <= sn_nbytes(tensors[i]) && "tensor read out of bounds");

        if (buf == NULL) {
            buf = tensor_buf;
        } else if (buf->buft != tensor_buf->buft) {
            same_buft = false;
        }
    }

    if (same_buft && buf->iface.get_tensor_n != NULL) {
        buf->iface.get_tensor_n(buf, tensors, data_ptrs.data(), offsets, sizes, n_tensors);
        return;
    }

    if (!same_buft) {
        std::vector<std::vector<size_t>> groups;
        sn_backend_tensor_buft_groups(n_tensors, [&](size_t i) {
            return tensors[i]->view_src ? tensors[i]->view_src->buffer : tensors[i]->buffer;
        }, groups);

        for (size_t g = 0; g < groups.size(); g++) {
            std::vector<const sn_tensor *> g_tensors;
            std::vector<size_t> g_offsets;
            std::vector<size_t> g_sizes;
            std::vector<size_t> g_data_offsets;
            g_tensors.reserve(groups[g].size());
            g_offsets.reserve(groups[g].size());
            g_sizes.reserve(groups[g].size());
            g_data_offsets.reserve(groups[g].size());

            for (size_t i : groups[g]) {
                g_tensors.push_back(tensors[i]);
                g_offsets.push_back(offsets[i]);
                g_sizes.push_back(sizes[i]);
                g_data_offsets.push_back(data_offsets[i]);
            }

            sn_backend_tensor_get_n(g_tensors.data(), data, g_offsets.data(), g_sizes.data(), g_data_offsets.data(), g_tensors.size());
        }
        return;
    }

    size_t base_offset = 0, size = 0, stride_tensor = 0, stride_data = 0;
    if (sn_backend_tensor_batch_is_2d(tensors, offsets, sizes, data_offsets, n_tensors,
                &base_offset, &size, &stride_tensor, &stride_data)) {
        sn_backend_tensor_get_2d(tensors[0], data_ptrs[0], base_offset, size,
                n_tensors, stride_tensor, stride_data);
        return;
    }

    for (size_t i = 0; i < n_tensors; i++) {
        sn_backend_tensor_get(tensors[i], data_ptrs[i], offsets[i], sizes[i]);
    }
}

void sn_backend_tensor_memset(struct sn_tensor * tensor, uint8_t value, size_t offset, size_t size) {
    SN_ASSERT(tensor);
    sn_backend_buffer_t buf = tensor->view_src ? tensor->view_src->buffer : tensor->buffer;

    if (size == 0) {
        return;
    }

    SN_ASSERT(buf != NULL && "tensor buffer not set");
    SN_ASSERT(tensor->data != NULL && "tensor not allocated");
    SN_ASSERT(offset + size <= sn_nbytes(tensor) && "tensor write out of bounds");

    if (buf->iface.memset_tensor == NULL) {
        SN_ASSERT(buf->iface.set_tensor != NULL && "memset not implemented by backend buffer");

        // fallback: write the value in chunks with set_tensor
        const std::vector<uint8_t> chunk(std::min(size, (size_t) 1024*1024), value);
        for (size_t chunk_offset = 0; chunk_offset < size; chunk_offset += chunk.size()) {
            sn_backend_tensor_set(tensor, chunk.data(), offset + chunk_offset, std::min(size - chunk_offset, chunk.size()));
        }
        return;
    }

    buf->iface.memset_tensor(buf, tensor, value, offset, size);
}

void sn_backend_synchronize(sn_backend_t backend) {
    SN_ASSERT(backend);
    if (backend->iface.synchronize == NULL) {
        return;
    }

    backend->iface.synchronize(backend);
}

sn_backend_graph_plan_t sn_backend_graph_plan_create(sn_backend_t backend, struct sn_cgraph * cgraph) {
    SN_ASSERT(backend);
    SN_ASSERT(backend->iface.graph_plan_create != NULL);

    return backend->iface.graph_plan_create(backend, cgraph);
}

void sn_backend_graph_plan_free(sn_backend_t backend, sn_backend_graph_plan_t plan) {
    SN_ASSERT(backend);
    SN_ASSERT(backend->iface.graph_plan_free != NULL);

    backend->iface.graph_plan_free(backend, plan);
}

enum sn_status sn_backend_graph_plan_compute(sn_backend_t backend, sn_backend_graph_plan_t plan) {
    SN_ASSERT(backend);
    SN_ASSERT(backend->iface.graph_plan_compute != NULL);

    return backend->iface.graph_plan_compute(backend, plan);
}

enum sn_status sn_backend_graph_compute(sn_backend_t backend, struct sn_cgraph * cgraph) {
    enum sn_status err = sn_backend_graph_compute_async(backend, cgraph);
    sn_backend_synchronize(backend);
    return err;
}

enum sn_status sn_backend_graph_compute_async(sn_backend_t backend, struct sn_cgraph * cgraph) {
    SN_ASSERT(backend);
    return backend->iface.graph_compute(backend, cgraph);
}

bool sn_backend_supports_op(sn_backend_t backend, const struct sn_tensor * op) {
    SN_ASSERT(backend);
    return sn_backend_dev_supports_op(backend->device, op);
}

bool sn_backend_supports_buft(sn_backend_t backend, sn_backend_buffer_type_t buft) {
    SN_ASSERT(backend);
    return sn_backend_dev_supports_buft(backend->device, buft);
}

bool sn_backend_offload_op(sn_backend_t backend, const struct sn_tensor * op) {
    SN_ASSERT(backend);
    return sn_backend_dev_offload_op(backend->device, op);
}

sn_backend_dev_t sn_backend_get_device(sn_backend_t backend) {
    SN_ASSERT(backend);
    return backend->device;
}

// backend copy

void sn_backend_tensor_copy(const struct sn_tensor * src, struct sn_tensor * dst) {
    SN_ASSERT(sn_are_same_layout(src, dst) && "cannot copy tensors with different layouts");

    if (src == dst) {
        return;
    }

    // 视图张量自身不持有 buffer（只有 view_src + view_offs），存储位置一律按底层张量判定。
    sn_backend_buffer_t src_buf = src->view_src ? src->view_src->buffer : src->buffer;
    sn_backend_buffer_t dst_buf = dst->view_src ? dst->view_src->buffer : dst->buffer;

    if (sn_backend_buffer_is_host(src_buf)) {
        sn_backend_tensor_set(dst, src->data, 0, sn_nbytes(src));
    } else if (sn_backend_buffer_is_host(dst_buf)) {
        sn_backend_tensor_get(src, dst->data, 0, sn_nbytes(src));
    } else if (!sn_backend_buffer_copy_tensor(src, dst)) {
#ifndef NDEBUG
        SN_LOG_DEBUG("%s: warning: slow copy from %s to %s\n", __func__, sn_backend_buffer_name(src_buf), sn_backend_buffer_name(dst_buf));
#endif // NDEBUG
        size_t nbytes = sn_nbytes(src);
        void * data = malloc(nbytes);
        sn_backend_tensor_get(src, data, 0, nbytes);
        sn_backend_tensor_set(dst, data, 0, nbytes);
        free(data);
    }
}

void sn_backend_tensor_copy_n(const struct sn_tensor * const * srcs, struct sn_tensor * const * dsts, size_t n_tensors) {
    if (n_tensors == 0) {
        return;
    }

    for (size_t i = 0; i < n_tensors; ++i) {
        SN_ASSERT(sn_are_same_layout(srcs[i], dsts[i]) && "cannot copy tensors with different layouts");
    }

    sn_backend_buffer_t buf = dsts[0]->view_src ? dsts[0]->view_src->buffer : dsts[0]->buffer;
    bool same_buft = true;
    for (size_t i = 0; i < n_tensors; ++i) {
        sn_backend_buffer_t dst_buf = dsts[i]->view_src ? dsts[i]->view_src->buffer : dsts[i]->buffer;
        if (dst_buf->buft != buf->buft) {
            same_buft = false;
            break;
        }
    }

    // if cpy_tensor_n returns false, it must not have performed any copies
    if (same_buft && buf->iface.cpy_tensor_n != NULL) {
        if (buf->iface.cpy_tensor_n(buf, srcs, dsts, n_tensors)) {
            return;
        }
    }

    if (!same_buft) {
        std::vector<std::vector<size_t>> groups;
        sn_backend_tensor_buft_groups(n_tensors, [&](size_t i) {
            return dsts[i]->view_src ? dsts[i]->view_src->buffer : dsts[i]->buffer;
        }, groups);

        for (size_t g = 0; g < groups.size(); g++) {
            std::vector<const sn_tensor *> g_srcs;
            std::vector<sn_tensor *> g_dsts;
            g_srcs.reserve(groups[g].size());
            g_dsts.reserve(groups[g].size());

            for (size_t i : groups[g]) {
                g_srcs.push_back(srcs[i]);
                g_dsts.push_back(dsts[i]);
            }

            sn_backend_tensor_copy_n(g_srcs.data(), g_dsts.data(), g_srcs.size());
        }
        return;
    }

    for (size_t i = 0; i < n_tensors; ++i) {
        sn_backend_tensor_copy(srcs[i], dsts[i]);
    }
}

void sn_backend_tensor_copy_async(sn_backend_t backend_src, sn_backend_t backend_dst, const struct sn_tensor * src, struct sn_tensor * dst) {
    SN_ASSERT(sn_are_same_layout(src, dst) && "cannot copy tensors with different layouts");

    if (src == dst) {
        return;
    }

    SN_ASSERT(backend_dst);
    if (backend_dst->iface.cpy_tensor_async != NULL) {
        if (backend_dst->iface.cpy_tensor_async(backend_src, backend_dst, src, dst)) {
            return;
        }
    }

    // an async copy would normally happen after all the queued operations on both backends are completed
    // to simulate the same behavior, we need to synchronize both backends first, and do a blocking copy
    sn_backend_synchronize(backend_src);
    sn_backend_synchronize(backend_dst);
    sn_backend_tensor_copy(src, dst);
}

// events

sn_backend_event_t sn_backend_event_new(sn_backend_dev_t device) {
    // null device is allowed for the transition period to the device interface
    if (device == NULL || device->iface.event_new == NULL) {
        return NULL;
    }
    return device->iface.event_new(device);
}

void sn_backend_event_free(sn_backend_event_t event) {
    if (event == NULL) {
        return;
    }
    event->device->iface.event_free(event->device, event);
}

void sn_backend_event_record(sn_backend_event_t event, sn_backend_t backend) {
    SN_ASSERT(backend);
    SN_ASSERT(backend->iface.event_record != NULL);

    backend->iface.event_record(backend, event);
}

void sn_backend_event_synchronize(sn_backend_event_t event) {
    SN_ASSERT(event);
    SN_ASSERT(event->device->iface.event_synchronize);

    event->device->iface.event_synchronize(event->device, event);
}

void sn_backend_event_wait(sn_backend_t backend, sn_backend_event_t event) {
    SN_ASSERT(backend);
    SN_ASSERT(backend->iface.event_wait != NULL);

    backend->iface.event_wait(backend, event);
}

static void sn_backend_graph_optimize(sn_backend_t backend, struct sn_cgraph * cgraph, struct sn_backend_graph_optimize_params * params) {
    SN_ASSERT(backend);
    if (backend->iface.graph_optimize != NULL) {
        backend->iface.graph_optimize(backend, cgraph, params);
    }
}

// Backend device

const char * sn_backend_dev_name(sn_backend_dev_t device) {
    SN_ASSERT(device);
    return device->iface.get_name(device);
}

const char * sn_backend_dev_description(sn_backend_dev_t device) {
    SN_ASSERT(device);
    return device->iface.get_description(device);
}

void sn_backend_dev_memory(sn_backend_dev_t device, size_t * free, size_t * total) {
    SN_ASSERT(device);
    device->iface.get_memory(device, free, total);
}

enum sn_backend_dev_type sn_backend_dev_type(sn_backend_dev_t device) {
    SN_ASSERT(device);
    return device->iface.get_type(device);
}

void sn_backend_dev_get_props(sn_backend_dev_t device, struct sn_backend_dev_props * props) {
    SN_ASSERT(device);
    memset(props, 0, sizeof(*props));
    device->iface.get_props(device, props);
}

sn_backend_reg_t sn_backend_dev_backend_reg(sn_backend_dev_t device) {
    SN_ASSERT(device);
    return device->reg;
}

sn_backend_t sn_backend_dev_init(sn_backend_dev_t device, const char * params) {
    SN_ASSERT(device);
    return device->iface.init_backend(device, params);
}

sn_backend_buffer_type_t sn_backend_dev_buffer_type(sn_backend_dev_t device) {
    SN_ASSERT(device);
    return device->iface.get_buffer_type(device);
}

sn_backend_buffer_type_t sn_backend_dev_host_buffer_type(sn_backend_dev_t device) {
    SN_ASSERT(device);
    if (device->iface.get_host_buffer_type == NULL) {
        return NULL;
    }

    return device->iface.get_host_buffer_type(device);
}

sn_backend_buffer_t sn_backend_dev_buffer_from_host_ptr(sn_backend_dev_t device, void * ptr, size_t size, size_t max_tensor_size) {
    SN_ASSERT(device);
    return device->iface.buffer_from_host_ptr(device, ptr, size, max_tensor_size);
}

bool sn_backend_dev_supports_op(sn_backend_dev_t device, const struct sn_tensor * op) {
    SN_ASSERT(device);
    return device->iface.supports_op(device, op);
}

bool sn_backend_dev_supports_buft(sn_backend_dev_t device, sn_backend_buffer_type_t buft) {
    SN_ASSERT(device);
    return device->iface.supports_buft(device, buft);
}

bool sn_backend_dev_offload_op(sn_backend_dev_t device, const struct sn_tensor * op) {
    SN_ASSERT(device);
    if (device->iface.offload_op != NULL) {
        return device->iface.offload_op(device, op);
    }

    return false;
}

// Backend (reg)

const char * sn_backend_reg_name(sn_backend_reg_t reg) {
    SN_ASSERT(reg);
    return reg->iface.get_name(reg);
}

size_t sn_backend_reg_dev_count(sn_backend_reg_t reg) {
    SN_ASSERT(reg);
    return reg->iface.get_device_count(reg);
}

sn_backend_dev_t sn_backend_reg_dev_get(sn_backend_reg_t reg, size_t index) {
    SN_ASSERT(reg);
    return reg->iface.get_device(reg, index);
}

void * sn_backend_reg_get_proc_address(sn_backend_reg_t reg, const char * name) {
    SN_ASSERT(reg);
    if (!reg->iface.get_proc_address) {
        return NULL;
    }
    return reg->iface.get_proc_address(reg, name);
}

// multi-buffer buffer

struct sn_backend_multi_buffer_context {
    sn_backend_buffer_t * buffers;
    size_t n_buffers;
};

static void sn_backend_multi_buffer_free_buffer(sn_backend_buffer_t buffer) {
    SN_ASSERT(buffer);
    sn_backend_multi_buffer_context * ctx = (sn_backend_multi_buffer_context *) buffer->context;
    for (size_t i = 0; i < ctx->n_buffers; i++) {
        sn_backend_buffer_free(ctx->buffers[i]);
    }

    free(ctx->buffers);
    free(ctx);
}

static void sn_backend_multi_buffer_clear(sn_backend_buffer_t buffer, uint8_t value) {
    SN_ASSERT(buffer);
    sn_backend_multi_buffer_context * ctx = (sn_backend_multi_buffer_context *) buffer->context;
    for (size_t i = 0; i < ctx->n_buffers; i++) {
        sn_backend_buffer_clear(ctx->buffers[i], value);
    }
}

static const struct sn_backend_buffer_i sn_backend_multi_buffer_i = {
    /* .free_buffer     = */ sn_backend_multi_buffer_free_buffer,
    /* .get_base        = */ NULL,
    /* .init_tensor     = */ NULL,
    /* .memset_tensor   = */ NULL,
    /* .set_tensor      = */ NULL,
    /* .get_tensor      = */ NULL,
    /* .set_tensor_2d   = */ NULL,
    /* .get_tensor_2d   = */ NULL,
    /* .cpy_tensor      = */ NULL,
    /* .clear           = */ sn_backend_multi_buffer_clear,
    /* .reset           = */ NULL,
    /* .set_tensor_n    = */ NULL,
    /* .get_tensor_n    = */ NULL,
    /* .cpy_tensor_n    = */ NULL,
};

sn_backend_buffer_t sn_backend_multi_buffer_alloc_buffer(sn_backend_buffer_t * buffers, size_t n_buffers) {
    sn_backend_multi_buffer_context * ctx = (sn_backend_multi_buffer_context *) malloc(sizeof(struct sn_backend_multi_buffer_context));
    ctx->n_buffers = n_buffers;
    ctx->buffers = (sn_backend_buffer_t *) malloc(n_buffers * sizeof(sn_backend_buffer_t));

    SN_ASSERT(ctx->buffers != NULL);

    size_t total_size = 0;
    for (size_t i = 0; i < n_buffers; i++) {
        ctx->buffers[i] = buffers[i];
        total_size += sn_backend_buffer_get_size(buffers[i]);
    }

    return sn_backend_buffer_init(buffers[0]->buft, sn_backend_multi_buffer_i, ctx, total_size);
}

bool sn_backend_buffer_is_multi_buffer(sn_backend_buffer_t buffer) {
    SN_ASSERT(buffer);
    return buffer->iface.free_buffer == sn_backend_multi_buffer_free_buffer;
}

void sn_backend_multi_buffer_set_usage(sn_backend_buffer_t buffer, enum sn_backend_buffer_usage usage) {
    SN_ASSERT(buffer);
    SN_ASSERT(sn_backend_buffer_is_multi_buffer(buffer));
    sn_backend_multi_buffer_context * ctx = (sn_backend_multi_buffer_context *) buffer->context;
    for (size_t i = 0; i < ctx->n_buffers; i++) {
        sn_backend_buffer_set_usage(ctx->buffers[i], usage);
    }
}

// creates a copy of the tensor with the same memory layout
static struct sn_tensor * sn_dup_tensor_layout(struct sn_context * ctx, const struct sn_tensor * tensor) {
    struct sn_tensor * dup = sn_dup_tensor(ctx, tensor);
    for (int i = 0; i < SN_MAX_DIMS; i++) {
        dup->nb[i] = tensor->nb[i];
    }
    return dup;
}

static bool sn_is_view_op(enum sn_op op) {
    return op == SN_OP_VIEW || op == SN_OP_RESHAPE || op == SN_OP_PERMUTE || op == SN_OP_TRANSPOSE;
}

// scheduler

#ifndef SN_SCHED_MAX_BACKENDS
#define SN_SCHED_MAX_BACKENDS 16
#endif

#ifndef SN_SCHED_MAX_SPLIT_INPUTS
#define SN_SCHED_MAX_SPLIT_INPUTS 30
#endif

#ifndef SN_SCHED_MAX_COPIES
#define SN_SCHED_MAX_COPIES 4
#endif

struct sn_backend_sched_split {
    int backend_id;
    int i_start;
    int i_end;
    struct sn_tensor ** inputs;
    int n_inputs;
    int inputs_capacity;
    // graph view of this split
    struct sn_cgraph graph;
};

struct sn_backend_sched {
    bool is_reset; // true if the scheduler has been reset since the last graph split
    bool is_alloc;

    int n_backends;

    sn_backend_t backends[SN_SCHED_MAX_BACKENDS];
    sn_backend_buffer_type_t bufts[SN_SCHED_MAX_BACKENDS];
    sn_gallocr_t galloc;

    // hash map of the nodes in the graph
    struct sn_hash_set  hash_set;
    int                 * hv_tensor_backend_ids;   // [hash_set.size]
    struct sn_tensor ** hv_tensor_copies;        // [hash_set.size][n_backends][n_copies]
    bool                * hv_tensor_requires_copy; // [hash_set.size] decides if input needs to be copied to each split

    int * node_backend_ids; // [graph_size]
    int * leaf_backend_ids; // [graph_size]

    int * prev_node_backend_ids; // [graph_size]
    int * prev_leaf_backend_ids; // [graph_size]

    // copy of the graph with modified inputs
    struct sn_cgraph graph;

    // graph splits
    struct sn_backend_sched_split * splits;
    int n_splits;
    int splits_capacity;

    // pipeline parallelism support
    int n_copies;
    int cur_copy;
    int next_copy;
    sn_backend_event_t events[SN_SCHED_MAX_BACKENDS][SN_SCHED_MAX_COPIES];
    struct sn_tensor ** graph_inputs;
    int n_graph_inputs;
    int graph_inputs_capacity;

    struct sn_context * ctx;

    sn_backend_sched_eval_callback callback_eval;
    void * callback_eval_user_data;

    sn_backend_sched_copy_callback callback_copy;
    void * callback_copy_user_data;

    sn_backend_sched_realloc_callback callback_realloc;
    void * callback_realloc_user_data;

    char * context_buffer;
    size_t context_buffer_size;

    bool op_offload;

    int debug;

    // graph size of the current and the previous scheduling, used by the realloc callback and for debugging
    // graph reallocations [SN_SCHED_DEBUG_REALLOC]
    int graph_size;
    int prev_graph_size;

    int debug_realloc;

    // inputs of the next split read from the backend of the current split before it computes, see sn_backend_sched_prefetch_inputs
    sn_backend_event_t prefetch_events[SN_SCHED_MAX_BACKENDS]; // created on first use, NULL if the backend has no events
    bool                 prefetch_tried [SN_SCHED_MAX_BACKENDS];
    struct sn_tensor * prefetched[SN_SCHED_MAX_SPLIT_INPUTS];
    int n_prefetched;
    int prefetch_split;     // the split that reads the prefetched inputs
    int prefetch_backend_id; // the backend that copies them
};

#define hash_id(tensor) sn_hash_find_or_insert(&sched->hash_set, tensor)
#define tensor_backend_id(tensor) sched->hv_tensor_backend_ids[hash_id(tensor)]
#define tensor_id_copy(id, backend_id, copy_id) sched->hv_tensor_copies[(id) * sched->n_backends * sched->n_copies + (backend_id) * sched->n_copies + (copy_id)]
#define tensor_copy(tensor, backend_id, copy_id) tensor_id_copy(hash_id(tensor), backend_id, copy_id)

static void sn_backend_sched_split_inputs_grow(struct sn_backend_sched_split * split) {
    int new_cap = SN_SCHED_MAX_SPLIT_INPUTS;
    if (split->inputs_capacity > 0) {
        new_cap = 2*split->inputs_capacity;
        SN_LOG_DEBUG("%s: increasing split inputs capacity from %d to %d\n", __func__, split->inputs_capacity, new_cap);
    }
    auto * pnew = (struct sn_tensor **) realloc((void *) split->inputs, new_cap * sizeof(struct sn_tensor *));
    if (pnew == NULL) {
        SN_LOG_ERROR("%s: failed to allocate %zu bytes\n", __func__, new_cap * sizeof(struct sn_tensor *));
        SN_ABORT("failed to grow split inputs container");
    }
    split->inputs = pnew;
    split->inputs_capacity = new_cap;
}

static void sn_backend_sched_graph_inputs_grow(sn_backend_sched_t sched) {
    int new_cap = SN_SCHED_MAX_SPLIT_INPUTS;
    if (sched->graph_inputs_capacity > 0) {
        new_cap = 2*sched->graph_inputs_capacity;
        SN_LOG_DEBUG("%s: increasing graph inputs capacity from %d to %d\n", __func__, sched->graph_inputs_capacity, new_cap);
    }
    auto * pnew = (struct sn_tensor **) realloc((void *) sched->graph_inputs, new_cap * sizeof(struct sn_tensor *));
    if (pnew == NULL) {
        SN_LOG_ERROR("%s: failed to allocate %zu bytes\n", __func__, new_cap * sizeof(struct sn_tensor *));
        SN_ABORT("failed to grow graph inputs container");
    }
    sched->graph_inputs = pnew;
    sched->graph_inputs_capacity = new_cap;
}

// returns the priority of the backend, lower id is higher priority
static int sn_backend_sched_backend_id(sn_backend_sched_t sched, sn_backend_t backend) {
    for (int i = 0; i < sched->n_backends; i++) {
        if (sched->backends[i] == backend) {
            return i;
        }
    }
    return -1;
}

static int sn_backend_sched_backend_from_buffer(sn_backend_sched_t sched, const struct sn_tensor * tensor, const struct sn_tensor * op) {
    sn_backend_buffer_t buffer = tensor->view_src ? tensor->view_src->buffer : tensor->buffer;
    if (buffer == NULL) {
        return -1;
    }

    // find highest prio backend that supports the buffer type and the op
    for (int i = 0; i < sched->n_backends; i++) {
        if (sn_backend_supports_buft(sched->backends[i], buffer->buft) &&
            sn_backend_supports_op(sched->backends[i], op)) {
            return i;
        }
    }

#ifndef NDEBUG
    SN_LOG_DEBUG("%s: warning: no backend supports op %s with a weight with buffer type %s used in tensor %s, the weight will need to be copied\n",
        __func__, sn_op_desc(tensor), sn_backend_buffer_name(buffer), tensor->name);
#endif

    return -1;
}

#if 0
#define SN_SCHED_MAX_SPLITS_DEBUG 4096
static char causes[SN_DEFAULT_GRAPH_SIZE*16 + SN_SCHED_MAX_SPLITS_DEBUG*SN_SCHED_MAX_SPLIT_INPUTS][128]; // debug only
#define SET_CAUSE(node, ...) sprintf(causes[hash_id(node)], __VA_ARGS__)
#define GET_CAUSE(node) causes[hash_id(node)]
#else
#define SET_CAUSE(node, ...)
#define GET_CAUSE(node) ""
#endif

// returns the backend that should be used for the node based on the current locations
static int sn_backend_sched_backend_id_from_cur(sn_backend_sched_t sched, struct sn_tensor * tensor) {
    // assign pre-allocated nodes to their backend
    int cur_backend_id = sn_backend_sched_backend_from_buffer(sched, tensor, tensor);
    if (cur_backend_id != -1) {
        SET_CAUSE(tensor, "1.dst");
        return cur_backend_id;
    }

    // view_src
    if (tensor->view_src != NULL) {
        cur_backend_id = sn_backend_sched_backend_from_buffer(sched, tensor->view_src, tensor);
        if (cur_backend_id != -1) {
            SET_CAUSE(tensor, "1.vsrc");
            return cur_backend_id;
        }
    }

    if (tensor->buffer || (tensor->view_src && tensor->view_src->buffer)) {
        // since the tensor is pre-allocated, it cannot be moved to another backend
        sn_backend_buffer_t buffer = tensor->view_src ? tensor->view_src->buffer : tensor->buffer;
        SN_ABORT("pre-allocated tensor (%s) in a buffer (%s) that cannot run the operation (%s)", tensor->name, sn_backend_buffer_name(buffer), sn_op_name(tensor->op));
    }

    // graph input
    if (tensor->flags & SN_TENSOR_FLAG_INPUT) {
        cur_backend_id = sched->n_backends - 1; // last backend (assumed CPU)
        SET_CAUSE(tensor, "1.inp");
        return cur_backend_id;
    }

    // operations with weights are preferably run on the same backend as the weights
    // TODO: there are exceptions (see below) - not an ideal solution
    bool allow = true;

    // skip ROPE since the rope freqs tensor is too small to choose a backend based on it
    allow = allow && tensor->op != SN_OP_ROPE;

    // skip FLASH_ATTN_EXT since the sinks tensor is too small to choose a based based on it
    allow = allow && tensor->op != SN_OP_FLASH_ATTN_EXT;

    if (allow) {
        for (int i = 0; i < SN_MAX_SRC; i++) {
            const struct sn_tensor * src = tensor->src[i];
            if (src == NULL) {
                continue;
            }
            if (src->buffer != NULL && src->buffer->usage == SN_BACKEND_BUFFER_USAGE_WEIGHTS) {
                int src_backend_id = sn_backend_sched_backend_from_buffer(sched, src, tensor);
                // check if a backend with higher prio wants to offload the op
                if (sched->op_offload && src_backend_id == sched->n_backends - 1 && sn_backend_buffer_is_host(src->buffer)) {
                    for (int b = 0; b < src_backend_id; b++) {
                        if (sn_backend_supports_op(sched->backends[b], tensor) && sn_backend_offload_op(sched->backends[b], tensor)) {
                            SET_CAUSE(tensor, "1.off");
                            return b;
                        }
                    }
                }
                SET_CAUSE(tensor, "1.wgt%d", i);
                return src_backend_id;
            }
        }
    }

    return -1;
}

static char * fmt_size(size_t size) {
    static char buffer[128];
    if (size >= 1024*1024) {
        snprintf(buffer, sizeof(buffer), "%zuM", size/1024/1024);
    } else {
        snprintf(buffer, sizeof(buffer), "%zuK", size/1024);
    }
    return buffer;
}

static void sn_backend_sched_print_assignments(sn_backend_sched_t sched, struct sn_cgraph * graph) {
    int cur_split = 0;
    for (int i = 0; i < graph->n_nodes; i++) {
        if (cur_split < sched->n_splits && i == sched->splits[cur_split].i_start) {
            sn_backend_t split_backend = sched->backends[sched->splits[cur_split].backend_id];
            SN_LOG_DEBUG("\n## SPLIT #%d: %s # %d inputs", cur_split, sn_backend_name(split_backend),
                sched->splits[cur_split].n_inputs);
            for (int j = 0; j < sched->splits[cur_split].n_inputs; j++) {
                if (j == 0) {
                    SN_LOG_DEBUG(": ");
                }
                SN_LOG_DEBUG("[%s (%5.5s)] ", sched->splits[cur_split].inputs[j]->name,
                    fmt_size(sn_nbytes(sched->splits[cur_split].inputs[j])));
            }
            SN_LOG_DEBUG("\n");
            cur_split++;
        }
        struct sn_tensor * node = graph->nodes[i];
        if (sn_is_view_op(node->op)) {
            continue;
        }
        if (sched->debug > 1) {
            sn_backend_t tensor_backend = sn_backend_sched_get_tensor_backend(sched, node);
            SN_LOG_DEBUG("node #%3d (%10.10s): %20.20s (%5.5s) [%5.5s %8.8s] use=%d,c=%d:", i, sn_op_desc(node), node->name,
                fmt_size(sn_nbytes(node)), tensor_backend ? sn_backend_name(tensor_backend) : "NULL", GET_CAUSE(node),
                graph->use_counts[sn_hash_find(&graph->visited_hash_set, node)], node->flags & SN_TENSOR_FLAG_COMPUTE ? 1 : 0);
            for (int j = 0; j < SN_MAX_SRC; j++) {
                struct sn_tensor * src = node->src[j];
                if (src == NULL) {
                    continue;
                }
                sn_backend_t src_backend = sn_backend_sched_get_tensor_backend(sched, src);
                SN_LOG_DEBUG(" %20.20s (%5.5s) [%5.5s %8.8s]", src->name,
                    fmt_size(sn_nbytes(src)), src_backend ? sn_backend_name(src_backend) : "NULL", GET_CAUSE(src));
            }
            SN_LOG_DEBUG("\n");
        }
    }
}

static bool sn_backend_sched_buffer_supported(sn_backend_sched_t sched, struct sn_tensor * t, int backend_id) {
    sn_backend_buffer_t buf = t->view_src ? t->view_src->buffer : t->buffer;
    sn_backend_buffer_type_t buft = NULL;

    if (buf) {
        // the tensor is already allocated
        buft = buf->buft;
    } else {
        // see if the tensor already has a backend assigned, and use the buffer type of that backend
        int tensor_backend_id = tensor_backend_id(t);
        if (tensor_backend_id == -1 && t->view_src) {
            tensor_backend_id = tensor_backend_id(t->view_src);
        }
        if (tensor_backend_id != -1) {
            buft = sched->bufts[tensor_backend_id];
        }
    }

    return buft != NULL && sn_backend_supports_buft(sched->backends[backend_id], buft);
}

static void sn_backend_sched_set_if_supported(sn_backend_sched_t sched, struct sn_tensor * node, int cur_backend_id, int * node_backend_id) {
    if (sn_backend_supports_op(sched->backends[cur_backend_id], node)) {
        *node_backend_id = cur_backend_id;
        SET_CAUSE(node, "2.sup");
    }
}

// assigns backends to ops and splits the graph into subgraphs that can be computed on the same backend
void sn_backend_sched_split_graph(sn_backend_sched_t sched, struct sn_cgraph * graph) {
    // reset splits
    sched->n_splits = 0;
    sched->n_graph_inputs = 0;
    sched->is_reset = false;

    struct sn_init_params params = {
        /* .mem_size =   */ sched->context_buffer_size,
        /* .mem_buffer = */ sched->context_buffer,
        /* .no_alloc =   */ true
    };

    sn_free(sched->ctx);

    sched->ctx = sn_init(params);
    if (sched->ctx == NULL) {
        SN_ABORT("%s: failed to initialize context\n", __func__);
    }

    graph->uid = sn_graph_next_uid();

    // pass 1: assign backends to ops with pre-allocated inputs
    for (int i = 0; i < graph->n_leafs; i++) {
        struct sn_tensor * leaf = graph->leafs[i];
        int * leaf_backend_id = &tensor_backend_id(leaf);
        // do not overwrite user assignments
        if (*leaf_backend_id == -1) {
            *leaf_backend_id = sn_backend_sched_backend_id_from_cur(sched, leaf);
        }
    }

    for (int i = 0; i < graph->n_nodes; i++) {
        struct sn_tensor * node = graph->nodes[i];
        int * node_backend_id = &tensor_backend_id(node);
        // do not overwrite user assignments
        if (*node_backend_id == -1) {
            *node_backend_id = sn_backend_sched_backend_id_from_cur(sched, node);

#if 0
            // src
            if (node->op == SN_OP_NONE) {
                continue;
            }

            for (int j = 0; j < SN_MAX_SRC; j++) {
                struct sn_tensor * src = node->src[j];
                if (src == NULL) {
                    continue;
                }
                int * src_backend_id = &tensor_backend_id(src);
                if (*src_backend_id == -1) {
                    *src_backend_id = sn_backend_sched_backend_id_from_cur(sched, src);
                }
            }
#endif
        }
    }

    // pass 2: expand current backend assignments
    // assign the same backend to adjacent nodes
    // expand gpu backends (i.e. non last prio) up and down, ignoring cpu (the lowest priority backend)
    // thus, cpu will never be used unless weights are on cpu, or there are no gpu ops between cpu ops
    // ops unsupported by the backend being expanded will be left unassigned so that they can be assigned later when the locations of its inputs are known
    // expand gpu down
    {
        int cur_backend_id = -1;
        for (int i = 0; i < graph->n_nodes; i++) {
            struct sn_tensor * node = graph->nodes[i];
            if (sn_is_view_op(node->op)) {
                continue;
            }
            int * node_backend_id = &tensor_backend_id(node);
            if (*node_backend_id != -1) {
                if (*node_backend_id == sched->n_backends - 1) {
                    // skip cpu (lowest prio backend)
                    cur_backend_id = -1;
                } else {
                    cur_backend_id = *node_backend_id;
                }
            } else if (cur_backend_id != -1) {
                sn_backend_sched_set_if_supported(sched, node, cur_backend_id, node_backend_id);
            }
        }
    }
    // expand gpu up
    {
        int cur_backend_id = -1;
        for (int i = graph->n_nodes - 1; i >= 0; i--) {
            struct sn_tensor * node = graph->nodes[i];
            if (sn_is_view_op(node->op)) {
                continue;
            }
            int * node_backend_id = &tensor_backend_id(node);
            if (*node_backend_id != -1) {
                if (*node_backend_id == sched->n_backends - 1) {
                    // skip cpu (lowest prio backend)
                    cur_backend_id = -1;
                } else {
                    cur_backend_id = *node_backend_id;
                }
            } else if (cur_backend_id != -1) {
                sn_backend_sched_set_if_supported(sched, node, cur_backend_id, node_backend_id);
            }
        }
    }
    // expand rest down
    {
        int cur_backend_id = -1;
        for (int i = 0; i < graph->n_nodes; i++) {
            struct sn_tensor * node = graph->nodes[i];
            if (sn_is_view_op(node->op)) {
                continue;
            }
            int * node_backend_id = &tensor_backend_id(node);
            if (*node_backend_id != -1) {
                cur_backend_id = *node_backend_id;
            } else if (cur_backend_id != -1) {
                sn_backend_sched_set_if_supported(sched, node, cur_backend_id, node_backend_id);
            }
        }
    }
    // expand rest up
    {
        int cur_backend_id = -1;
        for (int i = graph->n_nodes - 1; i >= 0; i--) {
            struct sn_tensor * node = graph->nodes[i];
            if (sn_is_view_op(node->op)) {
                continue;
            }
            int * node_backend_id = &tensor_backend_id(node);
            if (*node_backend_id != -1) {
                cur_backend_id = *node_backend_id;
            } else if (cur_backend_id != -1) {
                sn_backend_sched_set_if_supported(sched, node, cur_backend_id, node_backend_id);
            }
        }
    }

    // pass 3: upgrade nodes to higher prio backends with compatible buffer types
    // if the tensor is already in the same buffer type (*) as another higher priority backend, we should move it there
    // however, we also need to verify that the sources are in compatible buffer types
    // (*) the actual requirement is more relaxed, the buffer type of the backend should be supported by all the users of this tensor further down the graph
    // however, this is slow to verify, so we have a more strict requirement that the buffer type is the same
    // this is not uncommon since multiple backends can use host memory, with the same buffer type (eg. BLAS and CPU)
    // additionally, set remaining unassigned nodes to the backend with the most supported inputs
    // only nodes that could not be assigned during expansion due to the backend not supporting the op should be unassigned at this point
    for (int i = 0; i < graph->n_nodes; i++) {
        struct sn_tensor * node = graph->nodes[i];
        if (sn_is_view_op(node->op)) {
            continue;
        }
        int * node_backend_id = &tensor_backend_id(node);
        if (*node_backend_id == -1) {
            // unassigned node: find the backend with the most supported inputs
            int n_supported_best = -1;
            for (int b = 0; b < sched->n_backends; b++) {
                if (sn_backend_supports_op(sched->backends[b], node)) {
                    int n_supported = 0;
                    for (int j = 0; j < SN_MAX_SRC; j++) {
                        struct sn_tensor * src = node->src[j];
                        if (src == NULL) {
                            continue;
                        }
                        if ((tensor_backend_id(src) != -1 || tensor_backend_id(src->view_src) != -1) && sn_backend_sched_buffer_supported(sched, src, b)) {
                            n_supported++;
                        }
                    }
                    if (n_supported > n_supported_best) {
                        n_supported_best = n_supported;
                        *node_backend_id = b;
                        SET_CAUSE(node, "3.best");
                    }
                }
            }
        } else {
            // assigned node: upgrade to higher prio backend if possible
            for (int b = 0; b < *node_backend_id; b++) {
                if (sched->bufts[b] == sched->bufts[*node_backend_id] && sn_backend_supports_op(sched->backends[b], node)) {
                    bool supported = true;
                    for (int j = 0; j < SN_MAX_SRC; j++) {
                        struct sn_tensor * src = node->src[j];
                        if (src == NULL) {
                            continue;
                        }
                        if (!sn_backend_sched_buffer_supported(sched, src, b)) {
                            supported = false;
                            break;
                        }
                    }
                    if (supported) {
                        *node_backend_id = b;
                        SET_CAUSE(node, "3.upg");
                        break;
                    }
                }
            }
        }
    }

    // pass 4: assign backends to remaining src from dst and view_src
    for (int i = 0; i < graph->n_nodes; i++) {
        struct sn_tensor * node = graph->nodes[i];
        int * cur_backend_id = &tensor_backend_id(node);
        if (node->view_src != NULL && *cur_backend_id == -1) {
            *cur_backend_id = tensor_backend_id(node->view_src);
            SET_CAUSE(node, "4.vsrc");
        }
        for (int j = 0; j < SN_MAX_SRC; j++) {
            struct sn_tensor * src = node->src[j];
            if (src == NULL) {
                continue;
            }
            int * src_backend_id = &tensor_backend_id(src);
            if (*src_backend_id == -1) {
                if (src->view_src != NULL) {
                    // views are always on the same backend as the source
                    *src_backend_id = tensor_backend_id(src->view_src);
                    SET_CAUSE(src, "4.vsrc");
                } else {
                    *src_backend_id = *cur_backend_id;
                    SET_CAUSE(src, "4.cur");
                }
            }
        }
        // if the node is still unassigned, assign it to the first backend that supports it
        for (int b = 0; b < sched->n_backends && *cur_backend_id == -1; b++) {
            sn_backend_sched_set_if_supported(sched, node, b, cur_backend_id);
        }
        SN_ASSERT(*cur_backend_id != -1);
    }

    // pass 5: split graph, find tensors that need to be copied
    {
        int i_split = 0;
        struct sn_backend_sched_split * split = &sched->splits[0];
        // find the backend of the first split, skipping view ops
        int i = 0;
        for (; i < graph->n_nodes; i++) {
            struct sn_tensor * node = graph->nodes[i];
            if (!sn_is_view_op(node->op)) {
                split->backend_id = tensor_backend_id(node);
                break;
            }
        }
        split->i_start = 0;
        split->n_inputs = 0;
        int cur_backend_id = split->backend_id;
        bool split_has_nodes = false;
        for (; i < graph->n_nodes; i++) {
            struct sn_tensor * node = graph->nodes[i];

            if (sn_is_view_op(node->op)) {
                continue;
            }

            const int node_backend_id = tensor_backend_id(node);

            SN_ASSERT(node_backend_id != -1); // all nodes should be assigned by now, this can happen if there is no CPU fallback

            // check if we should start a new split based on the sources of the current node
            // this also applies to a split without inputs, e.g. one that follows a split that only writes to a host buffer
            bool need_new_split = false;
            if (node_backend_id == cur_backend_id && split_has_nodes) {
                for (int j = 0; j < SN_MAX_SRC; j++) {
                    struct sn_tensor * src = node->src[j];
                    if (src == NULL) {
                        continue;
                    }
                    // check if a weight is on a different and incompatible backend
                    // by starting a new split, the memory of the previously offloaded weights can be reused
                    if (src->buffer != NULL && src->buffer->usage == SN_BACKEND_BUFFER_USAGE_WEIGHTS) {
                        int src_backend_id = tensor_backend_id(src);
                        if (src_backend_id != cur_backend_id && !sn_backend_sched_buffer_supported(sched, src, cur_backend_id)) {
                            need_new_split = true;
                            break;
                        }
                    }
                }
            }

            if (node_backend_id != cur_backend_id || need_new_split) {
                split->i_end = i;
                i_split++;
                if (i_split >= sched->splits_capacity) {
                    int old_cap = sched->splits_capacity;
                    sched->splits_capacity *= 2;
                    sched->splits = (sn_backend_sched_split *)
                        realloc(sched->splits, sched->splits_capacity * sizeof(struct sn_backend_sched_split));
                    SN_ASSERT(sched->splits != NULL);
                    for (int k = old_cap; k < sched->splits_capacity; k++) {
                        memset(&sched->splits[k], 0, sizeof(struct sn_backend_sched_split));
                    }
                }
                split = &sched->splits[i_split];
                split->backend_id = node_backend_id;
                split->i_start = i;
                split->n_inputs = 0;
                cur_backend_id = node_backend_id;
            }
            split_has_nodes = true;

            // find inputs that are not on the same backend
            for (int j = 0; j < SN_MAX_SRC; j++) {
                struct sn_tensor * src = node->src[j];
                if (src == NULL) {
                    continue;
                }

                size_t src_id = hash_id(src);
                const int src_backend_id = sched->hv_tensor_backend_ids[src_id];
                SN_ASSERT(src_backend_id != -1); // all inputs should be assigned by now

                if (src_backend_id != cur_backend_id && !sn_backend_sched_buffer_supported(sched, src, cur_backend_id)) {
                    // create a copy of the input in the split's backend
                    if (tensor_id_copy(src_id, cur_backend_id, 0) == NULL) {
                        sn_backend_t backend = sched->backends[cur_backend_id];
                        for (int c = 0; c < sched->n_copies; c++) {
                            struct sn_tensor * tensor_copy = sn_dup_tensor_layout(sched->ctx, src);
                            sn_format_name(tensor_copy, "%s#%s#%d", sn_backend_name(backend), src->name, c);
                            if (sched->n_copies > 1) {
                                sn_set_input(tensor_copy);
                                sn_set_output(tensor_copy); // prevent sn-alloc from overwriting the tensor
                            }
                            tensor_id_copy(src_id, cur_backend_id, c) = tensor_copy;
                            SET_CAUSE(tensor_copy, "4.cpy");
                        }
                        int n_inputs = split->n_inputs++;
                        if (n_inputs >= split->inputs_capacity) {
                            sn_backend_sched_split_inputs_grow(split);
                        }
                        split->inputs[n_inputs] = src;
                    }
                    // inputs of nodes that are not computed (e.g. the unselected branches of sn_build_forward_select)
                    // stay in the split so that the allocation does not change, but they do not need to be copied
                    if (node->flags & SN_TENSOR_FLAG_COMPUTE) {
                        sched->hv_tensor_requires_copy[src_id] = true;
                    }
                    node->src[j] = tensor_id_copy(src_id, cur_backend_id, sched->cur_copy);
                }
            }
        }
        split->i_end = graph->n_nodes;
        sched->n_splits = i_split + 1;
    }

    if (sched->debug) {
        sn_backend_sched_print_assignments(sched, graph);
    }

    // pass 6: collect all input tensors into graph_inputs
    //         this includes inputs not consumed by any node (e.g. the embeddings input of a text-only batch) so that
    //         the graph composition does not depend on which inputs are used, which would otherwise cause graph
    //         reallocations when switching between different types of batches [SN_SCHED_DEBUG_REALLOC]
    if (sched->n_copies > 1) {
        for (int i = 0; i < graph->n_leafs; i++) {
            struct sn_tensor * leaf = graph->leafs[i];
            if ((leaf->flags & SN_TENSOR_FLAG_INPUT) == 0) {
                continue;
            }

            const size_t leaf_id = hash_id(leaf);
            const int leaf_backend_id = tensor_backend_id(leaf);
            SN_ASSERT(leaf_backend_id != -1); // all leafs should be assigned by now

            if (tensor_id_copy(leaf_id, leaf_backend_id, 0) == NULL) {
                sn_backend_t backend = sched->backends[leaf_backend_id];
                for (int c = 0; c < sched->n_copies; c++) {
                    struct sn_tensor * tensor_copy;
                    if (c == sched->cur_copy) {
                        tensor_copy = leaf; // use the original tensor as the current copy
                    } else {
                        tensor_copy = sn_dup_tensor_layout(sched->ctx, leaf);
                        sn_format_name(tensor_copy, "%s#%s#%d", sn_backend_name(backend), leaf->name, c);
                    }
                    sn_set_input(tensor_copy);
                    sn_set_output(tensor_copy); // prevent sn-alloc from overwriting the tensor
                    tensor_id_copy(leaf_id, leaf_backend_id, c) = tensor_copy;
                    SET_CAUSE(tensor_copy, "6.cpy");
                }
            }

            int n_graph_inputs = sched->n_graph_inputs++;
            if (n_graph_inputs >= sched->graph_inputs_capacity) {
                sn_backend_sched_graph_inputs_grow(sched);
            }
            sched->graph_inputs[n_graph_inputs] = leaf;
        }
    }

    // swap node_backend_ids and leaf _backend_ids with prevs
    {
        int * tmp = sched->node_backend_ids;
        sched->node_backend_ids = sched->prev_node_backend_ids;
        sched->prev_node_backend_ids = tmp;

        tmp = sched->leaf_backend_ids;
        sched->leaf_backend_ids = sched->prev_leaf_backend_ids;
        sched->prev_leaf_backend_ids = tmp;
    }

    // optimize the split graphs and collect the allocation dependencies added by the backends
    // this needs to happen before we make graph_copy, so they are in sync
    // TODO: this may create many small allocations in the scheduler, restructure to use a flat array
    std::unordered_map<sn_tensor *, std::vector<sn_tensor *>> alloc_deps;

    struct sn_backend_graph_optimize_params opt_params = {
        /* .add_alloc_dep = */ [](void * user_data, sn_tensor * tensor, sn_tensor * until) {
            auto & deps = *(std::unordered_map<sn_tensor *, std::vector<sn_tensor *>> *) user_data;
            std::vector<sn_tensor *> & keep = deps[until];
            if (std::find(keep.begin(), keep.end(), tensor) == keep.end()) {
                keep.push_back(tensor);
            }
        },
        /* .user_data     = */ &alloc_deps,
    };

    for (int i = 0; i < sched->n_splits; i++) {
        struct sn_backend_sched_split * split = &sched->splits[i];
        split->graph = sn_graph_view(graph, split->i_start, split->i_end);

        sn_backend_graph_optimize(sched->backends[split->backend_id], &split->graph, &opt_params);
    }

    // each dep is added to graph_copy as a SN_OP_NONE node with the kept tensors as srcs
    int n_dep_nodes = 0;
    for (const auto & it : alloc_deps) {
        n_dep_nodes += (it.second.size() + SN_MAX_SRC - 1) / SN_MAX_SRC;
    }

    int total_inputs = sched->n_graph_inputs;
    for (int i = 0; i < sched->n_splits; i++) {
        total_inputs += sched->splits[i].n_inputs;
    }
    int graph_size = std::max(graph->n_nodes, graph->n_leafs) + total_inputs * 2 * sched->n_copies + n_dep_nodes;

    // remember the actual graph_size for performing reallocation checks later
    sched->prev_graph_size = sched->graph_size;
    sched->graph_size = graph_size;

    if (sched->graph.size < graph_size) {
        sched->graph.size = graph_size;
        sched->graph.nodes = (sn_tensor **) realloc(sched->graph.nodes, graph_size * sizeof(struct sn_tensor *));
        sched->graph.leafs = (sn_tensor **) realloc(sched->graph.leafs, graph_size * sizeof(struct sn_tensor *));
        SN_ASSERT(sched->graph.nodes != NULL);
        SN_ASSERT(sched->graph.leafs != NULL);
    }
    sched->graph.n_nodes = 0;
    sched->graph.n_leafs = 0;

    struct sn_cgraph * graph_copy = &sched->graph;

    int n_dep_nodes_added = 0;

    for (int i = 0; i < sched->n_splits; i++) {
        struct sn_backend_sched_split * split = &sched->splits[i];

        // add inputs to the graph copy so that they are allocated by sn-alloc at the start of the split
        for (int j = 0; j < split->n_inputs; j++) {
            assert(graph_copy->size > (graph_copy->n_nodes + 1));

            struct sn_tensor * input = split->inputs[j];
            const size_t input_id = hash_id(input);
            struct sn_tensor * input_cpy = tensor_id_copy(input_id, split->backend_id, sched->cur_copy);

            // add a dependency to the input source so that it is not freed before the copy is done
            struct sn_tensor * input_dep = sn_view_tensor(sched->ctx, input);
            input_dep->src[0] = input;
            sched->node_backend_ids[graph_copy->n_nodes] = sched->hv_tensor_backend_ids[input_id];
            graph_copy->nodes[graph_copy->n_nodes++] = input_dep;

            // add a dependency to the input copy so that it is allocated at the start of the split
            sched->node_backend_ids[graph_copy->n_nodes] = split->backend_id;
            graph_copy->nodes[graph_copy->n_nodes++] = input_cpy;
        }

        for (int j = split->i_start; j < split->i_end; j++) {
            assert(graph_copy->size > graph_copy->n_nodes);
            sched->node_backend_ids[graph_copy->n_nodes] = tensor_backend_id(graph->nodes[j]);
            graph_copy->nodes[graph_copy->n_nodes++] = graph->nodes[j];

            if (alloc_deps.empty()) {
                continue;
            }

            // add a dependency node so that the kept tensors are not freed before this node is computed
            auto it = alloc_deps.find(graph->nodes[j]);
            if (it != alloc_deps.end()) {
                const std::vector<sn_tensor *> & keep = it->second;
                for (size_t k = 0; k < keep.size(); k += SN_MAX_SRC) {
                    struct sn_tensor * dep = sn_view_tensor(sched->ctx, keep[k]);
                    for (size_t s = 0; s < SN_MAX_SRC && k + s < keep.size(); s++) {
                        dep->src[s] = keep[k + s];
                    }
                    assert(graph_copy->size > graph_copy->n_nodes);
                    sched->node_backend_ids[graph_copy->n_nodes] = split->backend_id;
                    graph_copy->nodes[graph_copy->n_nodes++] = dep;
                    n_dep_nodes_added++;
                }
            }
        }
    }

    // a mismatch means a backend added a dep with an `until` tensor that is not a node of the optimized graph
    SN_ASSERT(n_dep_nodes_added == n_dep_nodes);

    if (sched->n_copies > 1) {
        // add input copies as leafs so that they are allocated first
        for (int i = 0; i < sched->n_graph_inputs; i++) {
            struct sn_tensor * input = sched->graph_inputs[i];
            size_t id = hash_id(input);
            int backend_id = tensor_backend_id(input);
            for (int c = 0; c < sched->n_copies; c++) {
                struct sn_tensor * input_cpy = tensor_id_copy(id, backend_id, c);
                sched->leaf_backend_ids[graph_copy->n_leafs] = backend_id;
                assert(graph_copy->size > graph_copy->n_leafs);
                graph_copy->leafs[graph_copy->n_leafs++] = input_cpy;
            }
        }

        for (int i = 0; i < sched->n_splits; i++) {
            struct sn_backend_sched_split * split = &sched->splits[i];
            int backend_id = split->backend_id;
            for (int j = 0; j < split->n_inputs; j++) {
                struct sn_tensor * input = split->inputs[j];
                size_t id = hash_id(input);
                for (int c = 0; c < sched->n_copies; c++) {
                    struct sn_tensor * input_cpy = tensor_id_copy(id, backend_id, c);
                    sched->leaf_backend_ids[graph_copy->n_leafs] = backend_id;
                    assert(graph_copy->size > graph_copy->n_leafs);
                    graph_copy->leafs[graph_copy->n_leafs++] = input_cpy;
                }
            }
        }
    }

    // add leafs from the original graph
    for (int i = 0; i < graph->n_leafs; i++) {
        struct sn_tensor * leaf = graph->leafs[i];
        sched->leaf_backend_ids[graph_copy->n_leafs] = tensor_backend_id(leaf);
        assert(graph_copy->size > graph_copy->n_leafs);
        graph_copy->leafs[graph_copy->n_leafs++] = leaf;
    }

    // set ids for all splits
    for (int i = 0; i < sched->n_splits; ++i) {
        sched->splits[i].graph.uid = sn_graph_next_uid();
    }
}

static bool sn_backend_sched_alloc_splits(sn_backend_sched_t sched) {
    bool backend_ids_changed = false;
    for (int i = 0; i < sched->graph.n_nodes; i++) {
        if (sched->node_backend_ids[i] != sched->prev_node_backend_ids[i] &&
            sched->bufts[sched->node_backend_ids[i]] != sched->bufts[sched->prev_node_backend_ids[i]]) {
            backend_ids_changed = true;
            break;
        }
    }
    if (!backend_ids_changed) {
        for (int i = 0; i < sched->graph.n_leafs; i++) {
            if (sched->leaf_backend_ids[i] != sched->prev_leaf_backend_ids[i] &&
                sched->bufts[sched->leaf_backend_ids[i]] != sched->bufts[sched->prev_leaf_backend_ids[i]]) {
                backend_ids_changed = true;
                break;
            }
        }
    }

    // allocate graph
    if (backend_ids_changed || !sn_gallocr_alloc_graph(sched->galloc, &sched->graph)) {
#ifndef NDEBUG
        SN_LOG_DEBUG("%s: failed to allocate graph, reserving (backend_ids_changed = %d)\n", __func__, backend_ids_changed);
#endif

        // a reallocation with an unchanged graph size means that the previous reservation was not sufficient
        const bool graph_size_changed = sched->prev_graph_size != sched->graph_size;

        if (sched->callback_realloc != NULL) {
            sched->callback_realloc(sched, &sched->graph, backend_ids_changed, graph_size_changed, sched->callback_realloc_user_data);
        }

        if (sched->debug_realloc > 0) {
            // we are interested only in situations where the graph was reallocated even though its size remained the same [SN_SCHED_DEBUG_REALLOC]
            const bool unexpected = !backend_ids_changed && !graph_size_changed;

            if (unexpected || sched->debug_realloc > 1) {
                SN_ABORT("%s: unexpected graph reallocation (graph size = %d, nodes = %d, leafs = %d), debug_realloc = %d\n", __func__,
                        sched->graph_size, sched->graph.n_nodes, sched->graph.n_leafs, sched->debug_realloc);
            }
        }

        // the re-allocation may cause the split inputs to be moved to a different address
        // synchronize without sn_backend_sched_synchronize to avoid changing cur_copy
        for (int i = 0; i < sched->n_backends; i++) {
            sn_backend_synchronize(sched->backends[i]);
        }

        if (!sn_gallocr_reserve_n(sched->galloc, &sched->graph, sched->node_backend_ids, sched->leaf_backend_ids)) {
            SN_LOG_ERROR("%s: failed to reserve graph buffers\n", __func__);
            return false;
        }
        if (!sn_gallocr_alloc_graph(sched->galloc, &sched->graph)) {
            SN_LOG_ERROR("%s: failed to allocate graph\n", __func__);
            return false;
        }
    }

    return true;
}

static bool sn_backend_sched_is_host_weight(const struct sn_tensor * t) {
    return t->buffer != NULL &&
        sn_backend_buffer_get_usage(t->buffer) == SN_BACKEND_BUFFER_USAGE_WEIGHTS &&
        sn_backend_buffer_is_host(t->buffer);
}

static void sn_backend_sched_copy_input(sn_backend_sched_t sched, struct sn_backend_sched_split * split, struct sn_tensor * input) {
    const int split_backend_id = split->backend_id;
    sn_backend_t split_backend = sched->backends[split_backend_id];
    sn_backend_t input_backend = sn_backend_sched_get_tensor_backend(sched, input);
    struct sn_tensor * input_cpy = tensor_copy(input, split_backend_id, sched->cur_copy);

    // read before the previous split, wait for the copy only
    if (split == &sched->splits[sched->prefetch_split]) {
        for (int i = 0; i < sched->n_prefetched; i++) {
            if (sched->prefetched[i] == input) {
                sn_backend_event_synchronize(sched->prefetch_events[sched->prefetch_backend_id]);
                return;
            }
        }
    }

    if (input->flags & SN_TENSOR_FLAG_INPUT) {
        // inputs from the user must be copied immediately to prevent the user overwriting the data before the copy is done
        if (sched->events[split_backend_id][sched->cur_copy] != NULL) {
            sn_backend_event_synchronize(sched->events[split_backend_id][sched->cur_copy]);
        } else {
            sn_backend_synchronize(split_backend);
        }
        sn_backend_tensor_copy(input, input_cpy);
        return;
    }

    // wait for the split backend to finish using the input before overwriting it
    if (sched->events[split_backend_id][sched->cur_copy] != NULL) {
        sn_backend_event_wait(split_backend, sched->events[split_backend_id][sched->cur_copy]);
    } else {
        sn_backend_synchronize(split_backend);
    }

    if (sched->callback_copy != NULL && sn_backend_sched_is_host_weight(input) &&
        sched->callback_copy(split_backend, input, input_cpy, &split->graph, sched->callback_copy_user_data)) {
        return;
    }

    // try async copy, but if not possible, we can still use a sync copy without synchronizing the dst backend, since we handle the synchronization here with multiple copies and events
    // TODO: add public function to facilitate this, since applications do not have direct access to the backend interface
    if (!split_backend->iface.cpy_tensor_async || !split_backend->iface.cpy_tensor_async(input_backend, split_backend, input, input_cpy)) {
        sn_backend_synchronize(input_backend);
        if (sched->events[split_backend_id][sched->cur_copy] != NULL) {
            sn_backend_event_synchronize(sched->events[split_backend_id][sched->cur_copy]);
        } else {
            sn_backend_synchronize(split_backend);
        }
        sn_backend_tensor_copy(input, input_cpy);
    }
}

// the inputs of the next split that are computed on the backend of this split before it, and copied to host memory,
// are copied before this split computes, so that the next split waits for these copies instead of this split
// e.g. a CPU split runs while a GPU split computes, if it reads only the results of the earlier splits
static void sn_backend_sched_prefetch_inputs(sn_backend_sched_t sched, int split_id) {
    sched->n_prefetched = 0;
    if (split_id + 1 >= sched->n_splits) {
        return;
    }
    struct sn_backend_sched_split * split = &sched->splits[split_id];
    struct sn_backend_sched_split * next  = &sched->splits[split_id + 1];
    const int backend_id = split->backend_id;
    sn_backend_t backend = sched->backends[backend_id];
    if (backend->iface.get_tensor_async == NULL) {
        return;
    }

    for (int i = 0; i < next->n_inputs && sched->n_prefetched < SN_SCHED_MAX_SPLIT_INPUTS; i++) {
        struct sn_tensor * input = next->inputs[i];
        if ((input->flags & SN_TENSOR_FLAG_INPUT) || tensor_backend_id(input) != backend_id) {
            continue;
        }
        struct sn_tensor * input_cpy = tensor_copy(input, next->backend_id, sched->cur_copy);
        if (input_cpy->buffer == NULL || !sn_backend_buffer_is_host(input_cpy->buffer)) {
            continue;
        }

        // only results of earlier splits, the copy callback of this split runs later and can write other tensors (e.g. the MoE cache)
        const struct sn_tensor * base = input->view_src ? input->view_src : input;
        if (base->buffer == NULL || sn_backend_buffer_get_usage(base->buffer) != SN_BACKEND_BUFFER_USAGE_COMPUTE) {
            continue;
        }

        // not if this split computes or writes the input
        bool written = false;
        for (int j = 0; j < split->graph.n_nodes && !written; j++) {
            const struct sn_tensor * node = split->graph.nodes[j];
            written = !sn_is_view_op(node->op) && (node == base || node->view_src == base);
        }
        if (written) {
            continue;
        }

        if (!sched->prefetch_tried[backend_id]) {
            sched->prefetch_tried[backend_id]  = true;
            sched->prefetch_events[backend_id] = sn_backend_event_new(backend->device);
        }
        if (sched->prefetch_events[backend_id] == NULL) {
            return;
        }

        sn_backend_tensor_get_async(backend, input, input_cpy->data, 0, sn_nbytes(input));
        sched->prefetched[sched->n_prefetched++] = input;
    }

    if (sched->n_prefetched > 0) {
        sched->prefetch_split      = split_id + 1;
        sched->prefetch_backend_id = backend_id;
        sn_backend_event_record(sched->prefetch_events[backend_id], backend);
    }
}

static enum sn_status sn_backend_sched_compute_splits(sn_backend_sched_t sched) {
    SN_ASSERT(sched);
    struct sn_backend_sched_split * splits = sched->splits;

    int prev_backend_id = -1;

    for (int split_id = 0; split_id < sched->n_splits; split_id++) {
        struct sn_backend_sched_split * split = &splits[split_id];
        int split_backend_id = split->backend_id;
        sn_backend_t split_backend = sched->backends[split_backend_id];

        // ensure the previous split's async work has completed before we start
        // this split, the allocator may have reused buffer regions across splits
        if (split->n_inputs == 0 && prev_backend_id >= 0 && prev_backend_id != split_backend_id) {
            if (sched->events[prev_backend_id][sched->cur_copy] != NULL) {
                sn_backend_event_synchronize(sched->events[prev_backend_id][sched->cur_copy]);
            } else {
                sn_backend_synchronize(sched->backends[prev_backend_id]);
            }
        }

        // copy the input tensors to the split backend
        // the weights in host memory are copied last, so that the copy callback can read the other inputs of the split
        for (int input_id = 0; input_id < split->n_inputs; input_id++) {
            struct sn_tensor * input = split->inputs[input_id];
            if (!sn_backend_sched_is_host_weight(input) && sched->hv_tensor_requires_copy[hash_id(input)]) {
                sn_backend_sched_copy_input(sched, split, input);
            }
        }
        // after the copies above, which may read host memory reused by the copies of the next split
        // before the weights, whose copy callback may queue large uploads
        sn_backend_sched_prefetch_inputs(sched, split_id);
        for (int input_id = 0; input_id < split->n_inputs; input_id++) {
            struct sn_tensor * input = split->inputs[input_id];
            if (sn_backend_sched_is_host_weight(input) && sched->hv_tensor_requires_copy[hash_id(input)]) {
                sn_backend_sched_copy_input(sched, split, input);
            }
        }

        if (!sched->callback_eval) {
            enum sn_status ec = sn_backend_graph_compute_async(split_backend, &split->graph);
            if (ec != SN_STATUS_SUCCESS) {
                return ec;
            }
        } else {
            // similar to sn_backend_compare_graph_backend
            for (int j0 = 0; j0 < split->graph.n_nodes; j0++) {
                struct sn_tensor * t = split->graph.nodes[j0];

                // check if the user needs data from this node
                bool need = sched->callback_eval(t, true, sched->callback_eval_user_data);

                int j1 = j0;

                // determine the range [j0, j1] of nodes that can be computed together
                while (!need && j1 < split->graph.n_nodes - 1) {
                    t = split->graph.nodes[++j1];
                    need = sched->callback_eval(t, true, sched->callback_eval_user_data);
                }

                struct sn_cgraph gv = sn_graph_view(&split->graph, j0, j1 + 1);

                enum sn_status ec = sn_backend_graph_compute_async(split_backend, &gv);
                if (ec != SN_STATUS_SUCCESS) {
                    return ec;
                }

                // TODO: pass backend to the callback, then the user can decide if they want to synchronize
                sn_backend_synchronize(split_backend);

                if (need && !sched->callback_eval(t, false, sched->callback_eval_user_data)) {
                    break;
                }

                j0 = j1;
            }
        }

        // record the event of this split
        if (sched->events[split_backend_id][sched->cur_copy] != NULL) {
            sn_backend_event_record(sched->events[split_backend_id][sched->cur_copy], split_backend);
        }

        prev_backend_id = split_backend_id;
    }

    return SN_STATUS_SUCCESS;
}

sn_backend_sched_t sn_backend_sched_new(
        sn_backend_t * backends,
        sn_backend_buffer_type_t * bufts,
        int n_backends,
        size_t graph_size,
        bool parallel,
        bool op_offload) {
    SN_ASSERT(n_backends > 0);
    SN_ASSERT(n_backends <= SN_SCHED_MAX_BACKENDS);
    SN_ASSERT(sn_backend_dev_type(sn_backend_get_device(backends[n_backends - 1])) == SN_BACKEND_DEVICE_TYPE_CPU);

    struct sn_backend_sched * sched = (sn_backend_sched *) calloc(1, sizeof(struct sn_backend_sched));

    const char * SN_SCHED_DEBUG = getenv("SN_SCHED_DEBUG");
    sched->debug = SN_SCHED_DEBUG ? atoi(SN_SCHED_DEBUG) : 0;

    sched->debug_realloc = 0;
#ifdef SN_SCHED_NO_REALLOC
    sched->debug_realloc = 1;
#endif
    const char * SN_SCHED_DEBUG_REALLOC = getenv("SN_SCHED_DEBUG_REALLOC");
    sched->debug_realloc = SN_SCHED_DEBUG_REALLOC ? atoi(SN_SCHED_DEBUG_REALLOC) : sched->debug_realloc;

    sched->n_backends = n_backends;
    sched->n_copies = parallel ? SN_SCHED_MAX_COPIES : 1;

    // initialize hash table
    // FIXME: needs to be size*2 to account for leafs (do it in graph_split instead)
    sched->hash_set    = sn_hash_set_new(graph_size);
    sched->hv_tensor_backend_ids   = (int *) malloc(sched->hash_set.size * sizeof(sched->hv_tensor_backend_ids[0]));
    sched->hv_tensor_copies        = (sn_tensor **) malloc(sched->hash_set.size * sched->n_backends * sched->n_copies * sizeof(struct sn_tensor *));
    sched->hv_tensor_requires_copy = (bool *) malloc(sched->hash_set.size * sizeof(sched->hv_tensor_requires_copy[0]));

    const size_t sn_sched_max_splits = graph_size; // at most there is one split for each node in the graph
    const size_t nodes_size = graph_size + sn_sched_max_splits*SN_SCHED_MAX_SPLIT_INPUTS*2;
    sched->node_backend_ids = (int *) calloc(nodes_size, sizeof(sched->node_backend_ids[0]));
    sched->leaf_backend_ids = (int *) calloc(nodes_size, sizeof(sched->leaf_backend_ids[0]));
    sched->prev_node_backend_ids = (int *) calloc(nodes_size, sizeof(sched->prev_node_backend_ids[0]));
    sched->prev_leaf_backend_ids = (int *) calloc(nodes_size, sizeof(sched->prev_leaf_backend_ids[0]));

    sched->graph_size      = 0;
    sched->prev_graph_size = 0;

    sched->context_buffer_size = sn_sched_max_splits*SN_SCHED_MAX_SPLIT_INPUTS*2*sizeof(struct sn_tensor) + sn_graph_overhead_custom(graph_size, false);
    sched->context_buffer = (char *) malloc(sched->context_buffer_size);

    const int initial_splits_capacity = 16;
    sched->splits = (sn_backend_sched_split *) calloc(initial_splits_capacity, sizeof(sched->splits[0]));
    sched->splits_capacity = initial_splits_capacity;

    sched->graph_inputs_capacity = SN_SCHED_MAX_SPLIT_INPUTS;
    sched->graph_inputs = (struct sn_tensor **) calloc(sched->graph_inputs_capacity, sizeof(struct sn_tensor *));

    for (int b = 0; b < n_backends; b++) {
        sched->backends[b] = backends[b];
        sched->bufts[b] = bufts ? bufts[b] : sn_backend_get_default_buffer_type(backends[b]);
        SN_ASSERT(sn_backend_supports_buft(backends[b], sched->bufts[b]));

        if (sched->n_copies > 1) {
            for (int c = 0; c < sched->n_copies; c++) {
                sched->events[b][c] = sn_backend_event_new(backends[b]->device);
            }
        }
    }

    sched->galloc = sn_gallocr_new_n(sched->bufts, n_backends);
    sched->op_offload = op_offload;

    sn_backend_sched_reset(sched);

    return sched;
}

void sn_backend_sched_free(sn_backend_sched_t sched) {
    if (sched == NULL) {
        return;
    }
    for (int b = 0; b < sched->n_backends; b++) {
        for (int c = 0; c < sched->n_copies; c++) {
            sn_backend_event_free(sched->events[b][c]);
        }
        sn_backend_event_free(sched->prefetch_events[b]);
    }
    sn_gallocr_free(sched->galloc);
    sn_free(sched->ctx);
    sn_hash_set_free(&sched->hash_set);
    for (int i = 0; i < sched->splits_capacity; i++) {
        free(sched->splits[i].inputs);
    }
    free(sched->splits);
    free(sched->graph_inputs);
    free(sched->hv_tensor_backend_ids);
    free(sched->hv_tensor_copies);
    free(sched->hv_tensor_requires_copy);
    free(sched->node_backend_ids);
    free(sched->leaf_backend_ids);
    free(sched->prev_node_backend_ids);
    free(sched->prev_leaf_backend_ids);
    free(sched->context_buffer);
    free(sched->graph.nodes);
    free(sched->graph.leafs);
    free(sched);
}

void sn_backend_sched_reset(sn_backend_sched_t sched) {
    SN_ASSERT(sched);
    // reset state for the next run
    if (!sched->is_reset) {
        sn_hash_set_reset(&sched->hash_set);
        memset(sched->hv_tensor_backend_ids,  -1, sched->hash_set.size * sizeof(sched->hv_tensor_backend_ids[0]));
        memset(sched->hv_tensor_copies,        0, sched->hash_set.size * sched->n_backends * sched->n_copies * sizeof(struct sn_tensor *));
        memset(sched->hv_tensor_requires_copy, 0, sched->hash_set.size * sizeof(sched->hv_tensor_requires_copy[0]));
        sched->is_reset = true;
    }
    sched->is_alloc = false;
}

void sn_backend_sched_reserve_size(sn_backend_sched_t sched, struct sn_cgraph * measure_graph, size_t * sizes) {
    SN_ASSERT(sched);
    SN_ASSERT((int)sched->hash_set.size >= measure_graph->n_nodes + measure_graph->n_leafs);
    SN_ASSERT(sizes);

    sn_backend_sched_reset(sched);

    sn_backend_sched_synchronize(sched);

    sn_backend_sched_split_graph(sched, measure_graph);

    sn_gallocr_reserve_n_size(sched->galloc, &sched->graph, sched->node_backend_ids, sched->leaf_backend_ids, sizes);
}

bool sn_backend_sched_reserve(sn_backend_sched_t sched, struct sn_cgraph * measure_graph) {
    SN_ASSERT(sched);
    SN_ASSERT((int)sched->hash_set.size >= measure_graph->n_nodes + measure_graph->n_leafs);

    sn_backend_sched_synchronize(sched);

    sn_backend_sched_split_graph(sched, measure_graph);

    if (!sn_gallocr_reserve_n(sched->galloc, &sched->graph, sched->node_backend_ids, sched->leaf_backend_ids)) {
        return false;
    }

    sn_backend_sched_reset(sched);

    return true;
}

bool sn_backend_sched_alloc_graph(sn_backend_sched_t sched, struct sn_cgraph * graph) {
    SN_ASSERT(sched);
    SN_ASSERT((int)sched->hash_set.size >= graph->n_nodes + graph->n_leafs);
    SN_ASSERT(!sched->is_alloc);

    sched->cur_copy = sched->next_copy;
    sched->next_copy = (sched->next_copy + 1) % sched->n_copies;

    sn_backend_sched_split_graph(sched, graph);

    if (!sn_backend_sched_alloc_splits(sched)) {
        return false;
    }

    sched->is_alloc = true;

    return true;
}

enum sn_status sn_backend_sched_graph_compute(sn_backend_sched_t sched, struct sn_cgraph * graph) {
    enum sn_status err = sn_backend_sched_graph_compute_async(sched, graph);
    sn_backend_sched_synchronize(sched);
    return err;
}

enum sn_status sn_backend_sched_graph_compute_async(sn_backend_sched_t sched, struct sn_cgraph * graph) {
    SN_ASSERT(sched);
    if (!sched->is_reset && !sched->is_alloc) {
        sn_backend_sched_reset(sched);
    }

    if (!sched->is_alloc) {
        if (!sn_backend_sched_alloc_graph(sched, graph)) {
            return SN_STATUS_ALLOC_FAILED;
        }
    }

    return sn_backend_sched_compute_splits(sched);
}

void sn_backend_sched_synchronize(sn_backend_sched_t sched) {
    SN_ASSERT(sched);
    for (int i = 0; i < sched->n_backends; i++) {
        sn_backend_synchronize(sched->backends[i]);
    }
    if (!sched->is_alloc) {
        // if the graph is not already allocated, always use copy 0 after a synchronization
        // this ensures that during generation the same copy is used every time,
        // which avoids changes in the graph that could cause CUDA or other graphs to be disabled
        sched->next_copy = 0;
    }
}

void sn_backend_sched_set_eval_callback(sn_backend_sched_t sched, sn_backend_sched_eval_callback callback, void * user_data) {
    SN_ASSERT(sched);
    sched->callback_eval = callback;
    sched->callback_eval_user_data = user_data;
}

void sn_backend_sched_set_copy_callback(sn_backend_sched_t sched, sn_backend_sched_copy_callback callback, void * user_data) {
    SN_ASSERT(sched);
    sched->callback_copy = callback;
    sched->callback_copy_user_data = user_data;
}

void sn_backend_sched_set_realloc_callback(sn_backend_sched_t sched, sn_backend_sched_realloc_callback callback, void * user_data) {
    SN_ASSERT(sched);
    sched->callback_realloc = callback;
    sched->callback_realloc_user_data = user_data;
}

int sn_backend_sched_get_n_splits(sn_backend_sched_t sched) {
    SN_ASSERT(sched);
    return sched->n_splits;
}

int sn_backend_sched_get_n_copies(sn_backend_sched_t sched) {
    SN_ASSERT(sched);
    return sched->n_copies;
}

int sn_backend_sched_get_n_backends(sn_backend_sched_t sched) {
    SN_ASSERT(sched);
    return sched->n_backends;
}

sn_backend_t sn_backend_sched_get_backend(sn_backend_sched_t sched, int i) {
    SN_ASSERT(sched);
    SN_ASSERT(i >= 0 && i < sched->n_backends);
    return sched->backends[i];
}

sn_backend_buffer_type_t sn_backend_sched_get_buffer_type(sn_backend_sched_t sched, sn_backend_t backend) {
    SN_ASSERT(sched);
    int backend_index = sn_backend_sched_backend_id(sched, backend);
    SN_ASSERT(backend_index >= 0 && backend_index < sched->n_backends);

    return sched->bufts[backend_index];
}

size_t sn_backend_sched_get_buffer_size(sn_backend_sched_t sched, sn_backend_t backend) {
    SN_ASSERT(sched);
    int backend_index = sn_backend_sched_backend_id(sched, backend);
    SN_ASSERT(backend_index >= 0 && backend_index < sched->n_backends);

    return sn_gallocr_get_buffer_size(sched->galloc, backend_index);
}

void sn_backend_sched_set_tensor_backend(sn_backend_sched_t sched, struct sn_tensor * node, sn_backend_t backend) {
    SN_ASSERT(sched);
    int backend_index = sn_backend_sched_backend_id(sched, backend);
    SN_ASSERT(backend_index >= 0 && backend_index < sched->n_backends);
    tensor_backend_id(node) = backend_index;
    SET_CAUSE(node, "usr");
    sched->is_reset = false;
}

sn_backend_t sn_backend_sched_get_tensor_backend(sn_backend_sched_t sched, struct sn_tensor * node) {
    SN_ASSERT(sched);
    int backend_index = tensor_backend_id(node);
    if (backend_index == -1) {
        return NULL;
    }
    return sched->backends[backend_index];
}

// utils

bool sn_op_alloc_size_may_expand(enum sn_op op) {
    switch (op) {
        case SN_OP_FLASH_ATTN_EXT:
        case SN_OP_MUL_MAT:
        case SN_OP_MUL_MAT_ID:
        case SN_OP_CUMSUM:
        case SN_OP_ARGSORT:
        case SN_OP_TOP_K:
        case SN_OP_ARGMAX:
        case SN_OP_CONV_2D:
            return true;
        default:
            return false;
    }
}

enum sn_status sn_backend_view_init(struct sn_tensor * tensor) {
    SN_ASSERT(tensor);
    SN_ASSERT(tensor->buffer == NULL);
    SN_ASSERT(tensor->view_src != NULL);
    SN_ASSERT(tensor->view_src->buffer != NULL);
    SN_ASSERT(tensor->view_src->data != NULL);

    tensor->buffer = tensor->view_src->buffer;
    tensor->data = (char *)tensor->view_src->data + tensor->view_offs;
    return sn_backend_buffer_init_tensor(tensor->buffer, tensor);
}

enum sn_status sn_backend_tensor_alloc(sn_backend_buffer_t buffer, struct sn_tensor * tensor, void * addr) {
    SN_ASSERT(tensor);
    SN_ASSERT(tensor->buffer == NULL);
    SN_ASSERT(tensor->data == NULL);
    SN_ASSERT(tensor->view_src == NULL);
    SN_ASSERT(addr >= sn_backend_buffer_get_base(buffer));
    SN_ASSERT(sn_backend_buffer_is_meta(buffer) ||
        (char *) addr + sn_backend_buffer_get_alloc_size(buffer, tensor) <=
        (char *) sn_backend_buffer_get_base(buffer) + sn_backend_buffer_get_size(buffer));

    tensor->buffer = buffer;
    tensor->data = addr;
    return sn_backend_buffer_init_tensor(buffer, tensor);
}

static struct sn_tensor * graph_copy_dup_tensor(struct sn_hash_set hash_set, struct sn_tensor ** node_copies,
    struct sn_context * ctx_allocated, struct sn_context * ctx_unallocated, struct sn_tensor * src) {

    SN_ASSERT(src != NULL);
    SN_ASSERT(src->data && "graph must be allocated");

    size_t id = sn_hash_insert(&hash_set, src);
    if (id == SN_HASHSET_ALREADY_EXISTS) {
        return node_copies[sn_hash_find(&hash_set, src)];
    }

    struct sn_tensor * dst = sn_dup_tensor_layout(src->data && !src->view_src ? ctx_allocated : ctx_unallocated, src);
    if (src->view_src != NULL) {
        dst->view_src = graph_copy_dup_tensor(hash_set, node_copies, ctx_allocated, ctx_unallocated, src->view_src);
        dst->view_offs = src->view_offs;
    }
    dst->op = src->op;
    dst->flags = src->flags;
    dst->expert_table = src->expert_table;
    memcpy(dst->op_params, src->op_params, sizeof(dst->op_params));
    sn_set_name(dst, src->name);

    // copy src
    for (int i = 0; i < SN_MAX_SRC; i++) {
        struct sn_tensor * s = src->src[i];
        if (s == NULL) {
            continue;
        }
        dst->src[i] = graph_copy_dup_tensor(hash_set, node_copies, ctx_allocated, ctx_unallocated, s);
    }

    node_copies[id] = dst;
    return dst;
}

static void graph_copy_init_tensor(struct sn_hash_set * hash_set, struct sn_tensor ** node_copies, bool * node_init, struct sn_tensor * src) {
    size_t id = sn_hash_find(hash_set, src);
    if (node_init[id]) {
        return;
    }
    node_init[id] = true;

    struct sn_tensor * dst = node_copies[id];
    if (dst->view_src != NULL) {
        graph_copy_init_tensor(hash_set, node_copies, node_init, src->view_src);
        enum sn_status status = sn_backend_view_init(dst);
        SN_ASSERT(status == SN_STATUS_SUCCESS);
    }
    else {
        sn_backend_tensor_copy(src, dst);
    }

    // init src
    for (int i = 0; i < SN_MAX_SRC; i++) {
        struct sn_tensor * s = src->src[i];
        if (s == NULL) {
            continue;
        }
        graph_copy_init_tensor(hash_set, node_copies, node_init, s);
    }
}

struct sn_backend_graph_copy sn_backend_graph_copy(sn_backend_t backend, struct sn_cgraph * graph) {
    SN_ASSERT(graph);
    struct sn_hash_set hash_set = sn_hash_set_new(graph->visited_hash_set.size);
    struct sn_tensor ** node_copies = (sn_tensor **) calloc(hash_set.size, sizeof(node_copies[0])); // NOLINT
    bool * node_init = (bool *) calloc(hash_set.size, sizeof(node_init[0]));

    struct sn_init_params params = {
        /* .mem_size   = */ sn_tensor_overhead()*hash_set.size + sn_graph_overhead_custom(graph->size, false),
        /* .mem_buffer = */ NULL,
        /* .no_alloc   = */ true
    };

    struct sn_context * ctx_allocated = sn_init(params);
    struct sn_context * ctx_unallocated = sn_init(params);

    if (ctx_allocated == NULL || ctx_unallocated == NULL) {
        SN_LOG_ERROR("%s: failed to allocate context for graph copy\n", __func__);
        sn_hash_set_free(&hash_set);
        free(node_copies);
        free(node_init);
        sn_free(ctx_allocated);
        sn_free(ctx_unallocated);
        return {
            /* .buffer           = */ NULL,
            /* .ctx_allocated    = */ NULL,
            /* .ctx_unallocated  = */ NULL,
            /* .graph            = */ NULL,
        };
    }

    // dup nodes
    for (int i = 0; i < graph->n_nodes; i++) {
        struct sn_tensor * node = graph->nodes[i];
        graph_copy_dup_tensor(hash_set, node_copies, ctx_allocated, ctx_unallocated, node);
    }

    // allocate nodes
    sn_backend_buffer_t buffer = sn_backend_alloc_ctx_tensors(ctx_allocated, backend);
    if (buffer == NULL) {
        SN_LOG_ERROR("%s: failed to allocate buffer for graph copy\n", __func__);
        sn_hash_set_free(&hash_set);
        free(node_copies);
        free(node_init);
        sn_free(ctx_allocated);
        sn_free(ctx_unallocated);
        return {
            /* .buffer           = */ NULL,
            /* .ctx_allocated    = */ NULL,
            /* .ctx_unallocated  = */ NULL,
            /* .graph            = */ NULL,
        };
    }

    //printf("copy buffer size: %zu MB\n", sn_backend_buffer_get_size(buffer) / 1024 / 1024);

    // copy data and init views
    for (int i = 0; i < graph->n_nodes; i++) {
        struct sn_tensor * node = graph->nodes[i];
        graph_copy_init_tensor(&hash_set, node_copies, node_init, node);
    }

    // build graph copy
    struct sn_cgraph * graph_copy = sn_new_graph_custom(ctx_allocated, graph->size, false);
    for (int i = 0; i < graph->n_nodes; i++) {
        struct sn_tensor * node = graph->nodes[i];
        struct sn_tensor * node_copy = node_copies[sn_hash_find(&hash_set, node)];
        graph_copy->nodes[i] = node_copy;
    }
    graph_copy->n_nodes = graph->n_nodes;

    sn_hash_set_free(&hash_set);
    free(node_copies);
    free(node_init);

    return {
        /* .buffer           = */ buffer,
        /* .ctx_allocated    = */ ctx_allocated,
        /* .ctx_unallocated  = */ ctx_unallocated,
        /* .graph            = */ graph_copy,
    };
}

void sn_backend_graph_copy_free(struct sn_backend_graph_copy copy) {
    sn_backend_buffer_free(copy.buffer);
    sn_free(copy.ctx_allocated);
    sn_free(copy.ctx_unallocated);
}

bool sn_backend_compare_graph_backend(sn_backend_t backend1, sn_backend_t backend2, struct sn_cgraph * graph, sn_backend_eval_callback callback, void * user_data, struct sn_tensor const * const * test_nodes, size_t num_test_nodes) {
    struct sn_backend_graph_copy copy = sn_backend_graph_copy(backend2, graph);
    if (copy.buffer == NULL) {
        return false;
    }

    struct sn_cgraph * g1 = graph;
    struct sn_cgraph * g2 = copy.graph;

    assert(g1->n_nodes == g2->n_nodes);

    if (num_test_nodes != 0) {
        SN_ASSERT(test_nodes);
        // Compute the whole graph and only test the output for specific tensors
        sn_backend_graph_compute(backend1, g1);
        sn_backend_graph_compute(backend2, g2);

        bool verified = false;
        for (int i = 0; i < g1->n_nodes; i++) {
            for (size_t j = 0; j < num_test_nodes; ++j) {
                if (g1->nodes[i] == test_nodes[j]) {
                    callback(i, g1->nodes[i], g2->nodes[i], user_data);
                    verified = true;
                }
            }
        }
        SN_ASSERT(verified);
    } else {
        for (int i = 0; i < g1->n_nodes; i++) {
            struct sn_tensor * t1 = g1->nodes[i];
            struct sn_tensor * t2 = g2->nodes[i];

            assert(t1->op == t2->op && sn_are_same_layout(t1, t2));

            struct sn_cgraph g1v = sn_graph_view(g1, i, i + 1);
            struct sn_cgraph g2v = sn_graph_view(g2, i, i + 1);

            sn_backend_graph_compute(backend1, &g1v);
            sn_backend_graph_compute(backend2, &g2v);

            if (sn_is_view_op(t1->op)) {
                continue;
            }

            // compare results, calculate rms etc
            if (!callback(i, t1, t2, user_data)) {
                break;
            }
        }
    }
    sn_backend_graph_copy_free(copy);

    return true;
}

// CPU backend - buffer

static void * sn_backend_cpu_buffer_get_base(sn_backend_buffer_t buffer) {
    SN_ASSERT(buffer);
    uintptr_t data = (uintptr_t)buffer->context;

    // align the buffer
    if (data % TENSOR_ALIGNMENT != 0) {
        data = SN_PAD(data, TENSOR_ALIGNMENT);
    }

    return (void *)data;
}

static void sn_backend_cpu_buffer_free_buffer(sn_backend_buffer_t buffer) {
    SN_ASSERT(buffer);
    sn_aligned_free(buffer->context, buffer->size);
}

static void sn_backend_cpu_buffer_memset_tensor(sn_backend_buffer_t buffer, struct sn_tensor * tensor, uint8_t value, size_t offset, size_t size) {
    SN_ASSERT(tensor);
    memset((char *)tensor->data + offset, value, size);

    SN_UNUSED(buffer);
}

static void sn_backend_cpu_buffer_set_tensor(sn_backend_buffer_t buffer, struct sn_tensor * tensor, const void * data, size_t offset, size_t size) {
    SN_ASSERT(tensor);
    memcpy((char *)tensor->data + offset, data, size);

    SN_UNUSED(buffer);
}

static void sn_backend_cpu_buffer_get_tensor(sn_backend_buffer_t buffer, const struct sn_tensor * tensor, void * data, size_t offset, size_t size) {
    SN_ASSERT(tensor);
    memcpy(data, (const char *)tensor->data + offset, size);

    SN_UNUSED(buffer);
}

static bool sn_backend_cpu_buffer_cpy_tensor(sn_backend_buffer_t buffer, const struct sn_tensor * src, struct sn_tensor * dst) {
    SN_ASSERT(src);
    sn_backend_buffer_t src_buf = src->view_src ? src->view_src->buffer : src->buffer;
    if (sn_backend_buffer_is_host(src_buf)) {
        memcpy(dst->data, src->data, sn_nbytes(src));
        return true;
    }
    return false;

    SN_UNUSED(buffer);
}

static void sn_backend_cpu_buffer_clear(sn_backend_buffer_t buffer, uint8_t value) {
    SN_ASSERT(buffer);
    memset(buffer->context, value, buffer->size);
}

static const struct sn_backend_buffer_i sn_backend_cpu_buffer_i = {
    /* .free_buffer     = */ sn_backend_cpu_buffer_free_buffer,
    /* .get_base        = */ sn_backend_cpu_buffer_get_base,
    /* .init_tensor     = */ NULL, // no initialization required
    /* .memset_tensor   = */ sn_backend_cpu_buffer_memset_tensor,
    /* .set_tensor      = */ sn_backend_cpu_buffer_set_tensor,
    /* .get_tensor      = */ sn_backend_cpu_buffer_get_tensor,
    /* .set_tensor_2d   = */ NULL,
    /* .get_tensor_2d   = */ NULL,
    /* .cpy_tensor      = */ sn_backend_cpu_buffer_cpy_tensor,
    /* .clear           = */ sn_backend_cpu_buffer_clear,
    /* .reset           = */ NULL,
    /* .set_tensor_n    = */ NULL,
    /* .get_tensor_n    = */ NULL,
    /* .cpy_tensor_n    = */ NULL,
};

static const struct sn_backend_buffer_i sn_backend_cpu_buffer_from_ptr_i = {
    /* .free_buffer     = */ NULL, // ptr is not owned by the buffer, so it does not need to be freed
    /* .get_base        = */ sn_backend_cpu_buffer_get_base,
    /* .init_tensor     = */ NULL, // no initialization required
    /* .memset_tensor   = */ sn_backend_cpu_buffer_memset_tensor,
    /* .set_tensor      = */ sn_backend_cpu_buffer_set_tensor,
    /* .get_tensor      = */ sn_backend_cpu_buffer_get_tensor,
    /* .set_tensor_2d   = */ NULL,
    /* .get_tensor_2d   = */ NULL,
    /* .cpy_tensor      = */ sn_backend_cpu_buffer_cpy_tensor,
    /* .clear           = */ sn_backend_cpu_buffer_clear,
    /* .reset           = */ NULL,
    /* .set_tensor_n    = */ NULL,
    /* .get_tensor_n    = */ NULL,
    /* .cpy_tensor_n    = */ NULL,
};

// CPU backend buffer type

// this buffer type is defined here to make it available to all backends

static const char * sn_backend_cpu_buffer_type_get_name(sn_backend_buffer_type_t buft) {
    return "CPU";

    SN_UNUSED(buft);
}

static sn_backend_buffer_t sn_backend_cpu_buffer_type_alloc_buffer(sn_backend_buffer_type_t buft, size_t size) {
    void * data = sn_aligned_malloc(size);

    if (data == NULL) {
        SN_LOG_ERROR("%s: failed to allocate buffer of size %zu\n", __func__, size);
        return NULL;
    }

    return sn_backend_buffer_init(buft, sn_backend_cpu_buffer_i, data, size);
}

static size_t sn_backend_cpu_buffer_type_get_alignment(sn_backend_buffer_type_t buft) {
    return TENSOR_ALIGNMENT;

    SN_UNUSED(buft);
}

static bool sn_backend_cpu_buffer_type_is_host(sn_backend_buffer_type_t buft) {
    return true;

    SN_UNUSED(buft);
}

sn_backend_buffer_type_t sn_backend_cpu_buffer_type(void) {
    static struct sn_backend_buffer_type sn_backend_cpu_buffer_type = {
        /* .iface   = */ {
            /* .get_name            = */ sn_backend_cpu_buffer_type_get_name,
            /* .alloc_buffer        = */ sn_backend_cpu_buffer_type_alloc_buffer,
            /* .alloc_buffer_n      = */ NULL,
            /* .get_alignment       = */ sn_backend_cpu_buffer_type_get_alignment,
            /* .get_max_size        = */ NULL, // defaults to SIZE_MAX
            /* .get_alloc_size      = */ NULL, // defaults to sn_nbytes
            /* .get_alloc_size_n    = */ NULL,
            /* .is_host             = */ sn_backend_cpu_buffer_type_is_host,
        },
        /* .device  = */ NULL, // FIXME sn_backend_reg_dev_get(sn_backend_cpu_reg(), 0),
        /* .context = */ NULL,
    };

    return &sn_backend_cpu_buffer_type;
}

static const char * sn_backend_cpu_buffer_from_ptr_type_get_name(sn_backend_buffer_type_t buft) {
    return "CPU_Mapped";

    SN_UNUSED(buft);
}

static sn_backend_buffer_type_t sn_backend_cpu_buffer_from_ptr_type(void) {
    static struct sn_backend_buffer_type sn_backend_cpu_buffer_type = {
        /* .iface   = */ {
            /* .get_name            = */ sn_backend_cpu_buffer_from_ptr_type_get_name,
            /* .alloc_buffer        = */ sn_backend_cpu_buffer_type_alloc_buffer,
            /* .alloc_buffer_n      = */ NULL,
            /* .get_alignment       = */ sn_backend_cpu_buffer_type_get_alignment,
            /* .get_max_size        = */ NULL, // defaults to SIZE_MAX
            /* .get_alloc_size      = */ NULL, // defaults to sn_nbytes
            /* .get_alloc_size_n    = */ NULL,
            /* .is_host             = */ sn_backend_cpu_buffer_type_is_host,
        },
        /* .device  = */ NULL, // FIXME sn_backend_reg_dev_get(sn_backend_cpu_reg(), 0),
        /* .context = */ NULL,
    };

    return &sn_backend_cpu_buffer_type;
}

sn_backend_buffer_t sn_backend_cpu_buffer_from_ptr(void * ptr, size_t size) {
    SN_ASSERT((uintptr_t)ptr % TENSOR_ALIGNMENT == 0 && "buffer pointer must be aligned");
    return sn_backend_buffer_init(sn_backend_cpu_buffer_from_ptr_type(), sn_backend_cpu_buffer_from_ptr_i, ptr, size);
}
