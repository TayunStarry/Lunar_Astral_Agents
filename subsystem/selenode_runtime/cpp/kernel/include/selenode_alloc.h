#pragma once

#include "selenode_kernel.h"

#ifdef  __cplusplus
extern "C" {
#endif

typedef struct sn_backend_buffer_type * sn_backend_buffer_type_t;
typedef struct      sn_backend_buffer * sn_backend_buffer_t;
typedef struct             sn_backend * sn_backend_t;

// Tensor allocator
struct sn_tallocr {
    sn_backend_buffer_t buffer;
    void * base;
    size_t alignment;
    size_t offset;
};

SN_API struct sn_tallocr sn_tallocr_new(sn_backend_buffer_t buffer);
SN_API enum sn_status    sn_tallocr_alloc(struct sn_tallocr * talloc, struct sn_tensor * tensor);

// Graph allocator
/*
  Example usage:
    sn_gallocr_t galloc = sn_gallocr_new(sn_backend_cpu_buffer_type());

    // optional: create a worst-case graph and reserve the buffers to avoid reallocations
    sn_gallocr_reserve(galloc, build_graph(max_batch));

    // allocate the graph
    struct sn_cgraph * graph = build_graph(batch);
    sn_gallocr_alloc_graph(galloc, graph);

    printf("compute buffer size: %zu bytes\n", sn_gallocr_get_buffer_size(galloc, 0));

    // evaluate the graph
    sn_backend_graph_compute(backend, graph);
*/

// special tensor flags for use with the graph allocator:
//   sn_set_input(): all input tensors are allocated at the beginning of the graph in non-overlapping addresses
//   sn_set_output(): output tensors are never freed and never overwritten

typedef struct sn_gallocr * sn_gallocr_t;

SN_API sn_gallocr_t sn_gallocr_new(sn_backend_buffer_type_t buft);
SN_API sn_gallocr_t sn_gallocr_new_n(sn_backend_buffer_type_t * bufts, int n_bufs);
SN_API void           sn_gallocr_free(sn_gallocr_t galloc);

// pre-allocate buffers from a measure graph - does not allocate or modify the graph
// call with a worst-case graph to avoid buffer reallocations
// not strictly required for single buffer usage: sn_gallocr_alloc_graph will reallocate the buffers automatically if needed
// returns false if the buffer allocation failed
// sn_gallocr_resrve_n_size writes the buffer sizes per galloc buffer that would be allocated by sn_gallocr_reserve_n to sizes
SN_API bool sn_gallocr_reserve(sn_gallocr_t galloc, struct sn_cgraph * graph);
SN_API void sn_gallocr_reserve_n_size(
    sn_gallocr_t galloc,
    struct sn_cgraph * graph,
    const int * node_buffer_ids,
    const int * leaf_buffer_ids,
    size_t * sizes);
SN_API bool sn_gallocr_reserve_n(
    sn_gallocr_t galloc,
    struct sn_cgraph * graph,
    const int * node_buffer_ids,
    const int * leaf_buffer_ids);

// automatic reallocation if the topology changes when using a single buffer
// returns false if using multiple buffers and a re-allocation is needed (call sn_gallocr_reserve_n first to set the node buffers)
SN_API bool sn_gallocr_alloc_graph(sn_gallocr_t galloc, struct sn_cgraph * graph);

SN_API size_t sn_gallocr_get_buffer_size(sn_gallocr_t galloc, int buffer_id);

// Utils
// Create a buffer and allocate all the tensors in a sn_context

// returns the size of the buffer that would be allocated by sn_backend_alloc_ctx_tensors_from_buft. returns 0 on failure
SN_API size_t                       sn_backend_alloc_ctx_tensors_from_buft_size(struct sn_context * ctx, sn_backend_buffer_type_t buft);
// returns NULL on failure or if all tensors in ctx are already allocated or zero-sized
SN_API struct sn_backend_buffer * sn_backend_alloc_ctx_tensors_from_buft(struct sn_context * ctx, sn_backend_buffer_type_t buft);
SN_API struct sn_backend_buffer * sn_backend_alloc_ctx_tensors(struct sn_context * ctx, sn_backend_t backend);

#ifdef  __cplusplus
}
#endif
