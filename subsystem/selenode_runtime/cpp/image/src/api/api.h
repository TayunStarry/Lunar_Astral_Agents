#ifndef SNI_INTERNAL_API_H
#define SNI_INTERNAL_API_H

#include <exception>
#include <memory>
#include <new>

#include "dgl/diagnostic.h"
#include "selenode_image.h"

namespace sd::api {
    struct GenerationContext;
}

struct sni_ctx_t {
    std::unique_ptr<sd::api::GenerationContext> engine;
    sni_ctx_t();
    ~sni_ctx_t();
};

namespace sd::api {
    void clear_error();
    sni_status_t error(sni_status_t status, const char* key, const char* reason);

    template <typename Function>
    sni_status_t call(Function&& function, sni_status_t failure = SNI_STATUS_INVALID_ARGUMENT) noexcept {
        clear_error();
        try {
            return function();
        } catch (const sd::dgl::Error& exception) {
            return error(exception.status, nullptr, exception.what());
        } catch (const std::bad_alloc&) {
            return error(SNI_STATUS_OUT_OF_MEMORY, nullptr, "out of memory");
        } catch (const std::exception& exception) {
            return error(failure, nullptr, exception.what());
        } catch (...) {
            return error(failure, nullptr, "unexpected exception");
        }
    }
}

#endif  // SNI_INTERNAL_API_H
