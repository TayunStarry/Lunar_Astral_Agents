#pragma once

#include "selenode_kernel.h"
#include "selenode_backend.h"

#ifdef  __cplusplus
extern "C" {
#endif

#ifdef SN_USE_HIP
#define SN_CUDA_NAME "ROCm"
#define SN_CUBLAS_NAME "hipBLAS"
#elif defined(SN_USE_MUSA)
#define SN_CUDA_NAME "MUSA"
#define SN_CUBLAS_NAME "muBLAS"
#else
#define SN_CUDA_NAME "CUDA"
#define SN_CUBLAS_NAME "cuBLAS"
#endif
#define SN_CUDA_MAX_DEVICES       16

// backend API
SN_BACKEND_API sn_backend_t sn_backend_cuda_init(int device);

SN_BACKEND_API bool sn_backend_is_cuda(sn_backend_t backend);

// device buffer
SN_BACKEND_API sn_backend_buffer_type_t sn_backend_cuda_buffer_type(int device);

// conduct allreduce operation between devices
SN_BACKEND_API bool sn_backend_cuda_allreduce_tensor(sn_backend_t * backends, struct sn_tensor ** tensors, size_t n_backends);

// pinned host buffer for use with the CPU backend for faster copies between CPU and GPU
SN_BACKEND_API sn_backend_buffer_type_t sn_backend_cuda_host_buffer_type(void);

SN_BACKEND_API int  sn_backend_cuda_get_device_count(void);
SN_BACKEND_API void sn_backend_cuda_get_device_description(int device, char * description, size_t description_size);
SN_BACKEND_API void sn_backend_cuda_get_device_memory(int device, size_t * free, size_t * total);

SN_BACKEND_API bool sn_backend_cuda_register_host_buffer(void * buffer, size_t size);
SN_BACKEND_API void sn_backend_cuda_unregister_host_buffer(void * buffer);

SN_BACKEND_API sn_backend_reg_t sn_backend_cuda_reg(void);

#ifdef  __cplusplus
}
#endif
