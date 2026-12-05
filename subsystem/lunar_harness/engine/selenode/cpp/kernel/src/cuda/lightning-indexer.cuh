#include "common.cuh"

void sn_cuda_lightning_indexer(sn_backend_cuda_context & ctx, sn_tensor * dst);
bool sn_cuda_lightning_indexer_supported(int device, const sn_tensor * dst);
