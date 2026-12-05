#include "common.cuh"

bool sn_cuda_op_mul_mat_use_fwht(const struct sn_tensor * op);

// Returns whether the Fast Walsh-Hadamard transform could be used.
bool sn_cuda_op_fwht(sn_backend_cuda_context & ctx, const sn_tensor * src, sn_tensor * dst);
