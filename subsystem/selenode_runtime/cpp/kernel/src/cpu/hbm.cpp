#ifdef SN_USE_CPU_HBM

#include "selenode_backend.h"
#include "backend_impl.h"
#include "selenode_cpu.h"
#include "impl.h"

#include "hbm.h"

// buffer type HBM

#include <hbwmalloc.h>

static const char * sn_backend_cpu_hbm_buffer_type_get_name(sn_backend_buffer_type_t buft) {
    return "CPU_HBM";

    SN_UNUSED(buft);
}

static void sn_backend_cpu_hbm_buffer_free_buffer(sn_backend_buffer_t buffer) {
    hbw_free(buffer->context);
}

static sn_backend_buffer_t sn_backend_cpu_hbm_buffer_type_alloc_buffer(sn_backend_buffer_type_t buft,
                                                                           size_t                     size) {
    void * ptr;
    int    result = hbw_posix_memalign(&ptr, sn_backend_cpu_buffer_type_get_alignment(buft), size);
    if (result != 0) {
        SN_LOG_ERROR("failed to allocate HBM buffer of size %zu\n", size);
        return NULL;
    }

    sn_backend_buffer_t buffer = sn_backend_cpu_buffer_from_ptr(ptr, size);
    buffer->buft                 = buft;
    buffer->iface.free_buffer    = sn_backend_cpu_hbm_buffer_free_buffer;

    return buffer;
}

sn_backend_buffer_type_t sn_backend_cpu_hbm_buffer_type(void) {
    static struct sn_backend_buffer_type sn_backend_cpu_buffer_type_hbm = {
        /* .iface    = */ {
                           /* .get_name             = */ sn_backend_cpu_hbm_buffer_type_get_name,
                           /* .alloc_buffer         = */ sn_backend_cpu_hbm_buffer_type_alloc_buffer,
                           /* .alloc_buffer_n       = */ nullptr,
                           /* .get_alignment        = */ sn_backend_cpu_buffer_type_get_alignment,
                           /* .get_max_size         = */ nullptr,  // defaults to SIZE_MAX
                           /* .get_alloc_size       = */ nullptr,  // defaults to sn_nbytes
                           /* .get_alloc_size_n     = */ NULL,
                           /* .is_host              = */ sn_backend_cpu_buffer_type_is_host,
                           },
        /* .context  = */ nullptr,
    };

    return &sn_backend_cpu_buffer_type_hbm;
}
#endif
