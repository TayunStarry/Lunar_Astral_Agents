#pragma once

#include "selenode_kernel.h"

#ifdef __cplusplus
extern "C" {
#endif

SN_API void sn_critical_section_start(void);
SN_API void sn_critical_section_end(void);

#ifdef __cplusplus
}
#endif
