#pragma once

// sn-backend internal header

#include "selenode_backend.h"

#ifdef  __cplusplus
extern "C" {
#endif

    #define SN_BACKEND_API_VERSION 3

    //
    // Backend buffer type
    //

    struct sn_backend_buffer_type_i {
        const char *          (*get_name)        (sn_backend_buffer_type_t buft);
        // allocate a buffer of this type
        sn_backend_buffer_t (*alloc_buffer)    (sn_backend_buffer_type_t buft, size_t size);
        // (optional) allocate tensors from a list into a buffer of this type (defaults to alloc_buffer + linear allocator)
        sn_backend_buffer_t (*alloc_buffer_n)  (sn_backend_buffer_type_t buft, struct sn_tensor ** tensors, int n_tensors);
        // tensor alignment
        size_t                (*get_alignment)   (sn_backend_buffer_type_t buft);
        // (optional) max buffer size that can be allocated (defaults to SIZE_MAX)
        size_t                (*get_max_size)    (sn_backend_buffer_type_t buft);
        // (optional) data size needed to allocate the tensor, including padding (defaults to sn_nbytes)
        size_t                (*get_alloc_size)  (sn_backend_buffer_type_t buft, const struct sn_tensor * tensor);
        // (optional) total data size needed to allocate the given tensors, including padding and splitting (defaults to per-tensor get_alloc_size)
        size_t                (*get_alloc_size_n)(sn_backend_buffer_type_t buft, struct sn_tensor ** tensors, int n_tensors);
        // (optional) check if tensor data is in host memory and uses standard sn tensor layout (defaults to false)
        bool                  (*is_host)         (sn_backend_buffer_type_t buft);
    };

    struct sn_backend_buffer_type {
        struct sn_backend_buffer_type_i  iface;
        sn_backend_dev_t device;
        void * context;
    };

    // [TAG_ALLOC_SIZE_EXPAND]
    // returns true for ops that may require additional memory for fleeting data on some backends,
    // i.e. the backend buffer type's get_alloc_size may return more than sn_nbytes for the output tensor
    SN_API bool sn_op_alloc_size_may_expand(enum sn_op op);

    //
    // Backend buffer
    //

    // TODO: remove `set_tensor`, `get_tensor`, `set_tensor_2d`, `get_tensor_2d` and `cpy_tensor` from the buffer interface
    //       they are superseded by the `set_tensor_n`, `get_tensor_n`, `cpy_tensor_n` interface
    struct sn_backend_buffer_i {
        // (optional) free the buffer
        void         (*free_buffer)  (sn_backend_buffer_t buffer);
        // base address of the buffer
        void *       (*get_base)     (sn_backend_buffer_t buffer);
        // (optional) initialize a tensor in the buffer (eg. add tensor extras)
        enum sn_status (*init_tensor)(sn_backend_buffer_t buffer, struct sn_tensor * tensor);
        // (optional) fill tensor data with a value, sn_backend_tensor_memset falls back to set_tensor
        void         (*memset_tensor)(sn_backend_buffer_t buffer,       struct sn_tensor * tensor,     uint8_t value, size_t offset, size_t size);
        // tensor data access
        void         (*set_tensor)   (sn_backend_buffer_t buffer,       struct sn_tensor * tensor, const void * data, size_t offset, size_t size);
        void         (*get_tensor)   (sn_backend_buffer_t buffer, const struct sn_tensor * tensor,       void * data, size_t offset, size_t size);
        // (optional) 2d data copies
        void         (*set_tensor_2d)(sn_backend_buffer_t buffer,       struct sn_tensor * tensor, const void * data, size_t offset, size_t size, size_t n_copies, size_t stride_tensor, size_t stride_data);
        void         (*get_tensor_2d)(sn_backend_buffer_t buffer, const struct sn_tensor * tensor,       void * data, size_t offset, size_t size, size_t n_copies, size_t stride_tensor, size_t stride_data);

        // (optional) tensor copy: dst is in the buffer, src may be in any buffer, including buffers from a different backend (return false if not supported)
        bool         (*cpy_tensor)   (sn_backend_buffer_t buffer, const struct sn_tensor * src, struct sn_tensor * dst);
        // clear the entire buffer
        void         (*clear)        (sn_backend_buffer_t buffer, uint8_t value);
        // (optional) reset any internal state due to tensor initialization, such as tensor extras
        void         (*reset)        (sn_backend_buffer_t buffer);
        // (optional) batched tensor data copies
        void         (*set_tensor_n) (sn_backend_buffer_t buffer,       struct sn_tensor * const * tensors, const void * const * data, const size_t * offsets, const size_t * sizes, size_t n_tensors);
        void         (*get_tensor_n) (sn_backend_buffer_t buffer, const struct sn_tensor * const * tensors,       void * const * data, const size_t * offsets, const size_t * sizes, size_t n_tensors);
        // (optional) batched tensor copies: returns true if all copies were performed, false if unsupported and no copies were performed
        bool         (*cpy_tensor_n) (sn_backend_buffer_t buffer, const struct sn_tensor * const * srcs, struct sn_tensor * const * dsts, size_t n_tensors);
    };

    struct sn_backend_buffer {
        struct sn_backend_buffer_i  iface;
        sn_backend_buffer_type_t    buft;
        void * context;
        size_t size;
        enum sn_backend_buffer_usage usage;
    };

    SN_API sn_backend_buffer_t sn_backend_buffer_init(
                   sn_backend_buffer_type_t buft,
            struct sn_backend_buffer_i      iface,
                   void *                     context,
                   size_t                     size);

    // do not use directly, use sn_backend_tensor_copy instead
    SN_API bool sn_backend_buffer_copy_tensor(const struct sn_tensor * src, struct sn_tensor * dst);

    // multi-buffer
    // buffer that contains a collection of buffers
    SN_API sn_backend_buffer_t sn_backend_multi_buffer_alloc_buffer(sn_backend_buffer_t * buffers, size_t n_buffers);
    SN_API bool                  sn_backend_buffer_is_multi_buffer(sn_backend_buffer_t buffer);
    SN_API void                  sn_backend_multi_buffer_set_usage(sn_backend_buffer_t buffer, enum sn_backend_buffer_usage usage);
    SN_API void                  sn_backend_meta_buffer_set_usage (sn_backend_buffer_t buffer, enum sn_backend_buffer_usage usage);

    //
    // Backend (meta)
    //

    SN_API bool sn_backend_is_meta       (sn_backend_t backend);
    SN_API bool sn_backend_buffer_is_meta(sn_backend_buffer_t buf);
    SN_API bool sn_backend_buft_is_meta  (sn_backend_buffer_type_t buft);

    SN_API size_t         sn_backend_meta_n_backends    (sn_backend_t meta_backend);
    SN_API sn_backend_t sn_backend_meta_simple_backend(sn_backend_t meta_backend, size_t index);

    //
    // Backend (stream)
    //

    // passed to graph_optimize so the backend can add allocation dependencies:
    // if the backend executes parts of the graph out of order (e.g. on concurrent streams),
    // it must keep the affected tensors allocated until a node where execution is known to have joined
    struct sn_backend_graph_optimize_params {
        // keep `tensor` allocated at least until `until` (a node of the same graph) has been computed
        // can be called multiple times for the same tensor: the longest lifetime applies
        void (*add_alloc_dep)(void * user_data, struct sn_tensor * tensor, struct sn_tensor * until);
        void * user_data;
    };

    struct sn_backend_i {
        const char * (*get_name)(sn_backend_t backend);

        void (*free)(sn_backend_t backend);

        // (optional) asynchronous tensor data access
        void (*set_tensor_async)   (sn_backend_t backend,       struct sn_tensor * tensor, const void * data, size_t offset, size_t size);
        void (*get_tensor_async)   (sn_backend_t backend, const struct sn_tensor * tensor,       void * data, size_t offset, size_t size);
        void (*set_tensor_2d_async)(sn_backend_t backend,       struct sn_tensor * tensor, const void * data, size_t offset, size_t size, size_t n_copies, size_t stride_tensor, size_t stride_data);
        void (*get_tensor_2d_async)(sn_backend_t backend, const struct sn_tensor * tensor,       void * data, size_t offset, size_t size, size_t n_copies, size_t stride_tensor, size_t stride_data);
        bool (*cpy_tensor_async)(sn_backend_t backend_src, sn_backend_t backend_dst, const struct sn_tensor * src, struct sn_tensor * dst);

        // (optional) complete all pending operations (required if the backend supports async operations)
        void (*synchronize)(sn_backend_t backend);

        // (optional) graph plans (not used currently)
        // compute graph with a plan
        sn_backend_graph_plan_t (*graph_plan_create) (sn_backend_t backend, const struct sn_cgraph * cgraph);
        void                      (*graph_plan_free)   (sn_backend_t backend, sn_backend_graph_plan_t plan);
        // update the plan with a new graph - this should be faster than creating a new plan when the graph has the same topology
        void                      (*graph_plan_update) (sn_backend_t backend, sn_backend_graph_plan_t plan, const struct sn_cgraph * cgraph);
        // compute the graph with the plan
        enum sn_status          (*graph_plan_compute)(sn_backend_t backend, sn_backend_graph_plan_t plan);

        // compute graph (always async if supported by the backend)
        enum sn_status          (*graph_compute)     (sn_backend_t backend, struct sn_cgraph * cgraph);

        // (optional) event synchronization
        // record an event on this stream
        void (*event_record)(sn_backend_t backend, sn_backend_event_t event);
        // wait for an event on on a different stream
        void (*event_wait)  (sn_backend_t backend, sn_backend_event_t event);

        // (optional) sort/optimize the nodes in the graph
        void                      (*graph_optimize)    (sn_backend_t backend, struct sn_cgraph * cgraph, struct sn_backend_graph_optimize_params * params);
    };

    struct sn_backend {
        sn_guid_t guid;
        struct sn_backend_i iface;
        sn_backend_dev_t device;
        void * context;
    };

    struct sn_backend_event {
        struct sn_backend_device * device;
        void * context;
    };

    //
    // Backend device
    //

    // Note: if additional properties are needed, we should add a struct with all of them
    //       the current functions to obtain the properties can remain, since they are more convenient for often used properties
    struct sn_backend_device_i {
        // device name: short identifier for this device, such as "CPU" or "CUDA0"
        const char * (*get_name)(sn_backend_dev_t dev);

        // device description: short informative description of the device, could be the model name
        const char * (*get_description)(sn_backend_dev_t dev);

        // device memory in bytes: 0 bytes to indicate no memory to report
        void         (*get_memory)(sn_backend_dev_t dev, size_t * free, size_t * total);

        // device type
        enum sn_backend_dev_type (*get_type)(sn_backend_dev_t dev);

        // device properties
        void (*get_props)(sn_backend_dev_t dev, struct sn_backend_dev_props * props);

        // backend (stream) initialization
        sn_backend_t (*init_backend)(sn_backend_dev_t dev, const char * params);

        // preferred buffer type
        sn_backend_buffer_type_t (*get_buffer_type)(sn_backend_dev_t dev);

        // (optional) host buffer type (in system memory, typically this is a pinned memory buffer for faster transfers between host and device)
        sn_backend_buffer_type_t (*get_host_buffer_type)(sn_backend_dev_t dev);

        // (optional) buffer from pointer: create a buffer from a host pointer (useful for memory mapped models and importing data from other libraries)
        sn_backend_buffer_t (*buffer_from_host_ptr)(sn_backend_dev_t dev, void * ptr, size_t size, size_t max_tensor_size);

        // check if the backend can compute an operation
        bool (*supports_op)(sn_backend_dev_t dev, const struct sn_tensor * op);

        // check if the backend can use tensors allocated in a buffer type
        bool (*supports_buft)(sn_backend_dev_t dev, sn_backend_buffer_type_t buft);

        // (optional) check if the backend wants to run an operation, even if the weights are allocated in an incompatible buffer
        // these should be expensive operations that may benefit from running on this backend instead of the CPU backend
        bool (*offload_op)(sn_backend_dev_t dev, const struct sn_tensor * op);

        // (optional) event synchronization
        sn_backend_event_t (*event_new)         (sn_backend_dev_t dev);
        void                 (*event_free)        (sn_backend_dev_t dev, sn_backend_event_t event);
        void                 (*event_synchronize) (sn_backend_dev_t dev, sn_backend_event_t event);
    };

    struct sn_backend_device {
        struct sn_backend_device_i iface;
        sn_backend_reg_t reg;
        void * context;
    };

    //
    // Backend (reg)
    //

    struct sn_backend_reg_i {
        const char * (*get_name)(sn_backend_reg_t reg);

        // enumerate available devices
        size_t             (*get_device_count)(sn_backend_reg_t reg);
        sn_backend_dev_t (*get_device)(sn_backend_reg_t reg, size_t index);

        // (optional) get a pointer to a function in the backend
        // backends can add custom functions that are not part of the standard sn-backend interface
        void * (*get_proc_address)(sn_backend_reg_t reg, const char * name);
    };

    struct sn_backend_reg {
        int api_version; // initialize to SN_BACKEND_API_VERSION
        struct sn_backend_reg_i iface;
        void * context;
    };

    // Add backend dynamic loading support to the backend

    // Initialize the backend
    typedef sn_backend_reg_t (*sn_backend_init_t)(void);
    // Optional: obtain a score for the backend based on the system configuration
    // Higher scores are preferred, 0 means the backend is not supported in the current system
    typedef int                (*sn_backend_score_t)(void);

#ifdef SN_BACKEND_DL
#    ifdef __cplusplus
#        define SN_BACKEND_DL_IMPL(reg_fn)                             \
            extern "C" {                                                 \
            SN_BACKEND_API sn_backend_reg_t sn_backend_init(void); \
            }                                                            \
            sn_backend_reg_t sn_backend_init(void) {                 \
                return reg_fn();                                         \
            }
#        define SN_BACKEND_DL_SCORE_IMPL(score_fn)       \
            extern "C" {                                   \
            SN_BACKEND_API int sn_backend_score(void); \
            }                                              \
            int sn_backend_score(void) {                 \
                return score_fn();                         \
            }
#    else
#        define SN_BACKEND_DL_IMPL(reg_fn)                              \
            SN_BACKEND_API sn_backend_reg_t sn_backend_init(void);  \
            sn_backend_reg_t                  sn_backend_init(void) { \
                return reg_fn();                                          \
            }
#        define SN_BACKEND_DL_SCORE_IMPL(score_fn)        \
            SN_BACKEND_API int sn_backend_score(void);  \
            int                  sn_backend_score(void) { \
                return score_fn();                          \
            }
#    endif
#else
#    define SN_BACKEND_DL_IMPL(reg_fn)
#    define SN_BACKEND_DL_SCORE_IMPL(score_fn)
#endif

#ifdef  __cplusplus
}
#endif
