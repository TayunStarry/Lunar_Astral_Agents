#include "selenode_image.h"

#ifndef SELENODE_IMAGE_BUILD_COMMIT
#define SELENODE_IMAGE_BUILD_COMMIT unknown
#endif

#ifndef SELENODE_IMAGE_BUILD_VERSION
#define SELENODE_IMAGE_BUILD_VERSION unknown
#endif

#define STRINGIZE2(x) #x
#define STRINGIZE(x) STRINGIZE2(x)

const char* sni_commit(void) {
    return STRINGIZE(SELENODE_IMAGE_BUILD_COMMIT);
}

const char* sni_version(void) {
    return STRINGIZE(SELENODE_IMAGE_BUILD_VERSION);
}
