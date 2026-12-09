// include/strata/artifact/model_family.hpp - one family only: qwen4exp.
#pragma once

#include <string>

namespace strata {

enum class ModelFamily {
    Unknown = 0,
    Qwen4Exp,  ///< Qwen3.8-Flash-Next and its fine-tunes / pruned variants
};

inline ModelFamily model_family_from_arch(const std::string& arch) {
    if (arch == "qwen4exp") return ModelFamily::Qwen4Exp;
    return ModelFamily::Unknown;
}

/// The GGUF architecture string (also the metadata key prefix: "<arch>.block_count").
inline const char* model_family_arch(ModelFamily f) {
    return f == ModelFamily::Qwen4Exp ? "qwen4exp" : "";
}

inline const char* model_family_title(ModelFamily f) {
    return f == ModelFamily::Qwen4Exp ? "Qwen3.8-Flash-Next" : "an unknown model";
}

inline bool model_family_runs(ModelFamily f) { return f == ModelFamily::Qwen4Exp; }

inline std::string model_family_not_supported(ModelFamily f) {
    if (model_family_runs(f)) return {};
    return "this build runs only qwen4exp";
}

} // namespace strata
