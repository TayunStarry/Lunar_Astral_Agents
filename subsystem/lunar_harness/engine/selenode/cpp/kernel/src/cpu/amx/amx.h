#include "selenode_backend.h"
#include "cpu_impl.h"

// SN internal header

#if defined(__AMX_INT8__) && defined(__AVX512VNNI__)
sn_backend_buffer_type_t sn_backend_amx_buffer_type(void);
#endif
