// include/strata/artifact/model_family.hpp - which model family a GGUF holds, from its general.architecture.
//
// Two families: Qwen3.8-Flash-Next (`qwen4exp`, the program's own engine) and Qwen3.6-35B-A3B (`qwen35moe`,
// whose engine is src/qwen35/q36_engine.cu and whose entry point is selenode::kernel::qwen35::run).  The reader, the
// geometry and the layout tables know both; each family is run by its own engine path.
//
// No dependencies: the GGUF reader (the architecture guard) and the core geometry both include this.
#pragma once

#include <string>

namespace selenode::kernel {

enum class ModelFamily {
    Unknown = 0,
    Qwen4Exp,    ///< Qwen3.8-Flash-Next and its fine-tunes / pruned variants
    Qwen35Moe,   ///< Qwen3.6-35B-A3B: plain pre-norm residual, dense attention, nextn MTP block
};

inline ModelFamily model_family_from_arch(const std::string& arch) {
    if (arch == "qwen4exp") return ModelFamily::Qwen4Exp;
    if (arch == "qwen35moe") return ModelFamily::Qwen35Moe;
    return ModelFamily::Unknown;
}

/// The GGUF architecture string (also the metadata key prefix: "<arch>.*").
inline const char* model_family_arch(ModelFamily f) {
    switch (f) {
    case ModelFamily::Qwen4Exp:
        return "qwen4exp";
    case ModelFamily::Qwen35Moe:
        return "qwen35moe";
    default:
        return "";
    }
}

/// The model's name for messages.
inline const char* model_family_title(ModelFamily f) {
    switch (f) {
    case ModelFamily::Qwen4Exp:
        return "Qwen3.8-Flash-Next";
    case ModelFamily::Qwen35Moe:
        return "Qwen3.6-35B-A3B";
    default:
        return "an unknown model";
    }
}

/// The family the program entry in src/program/generate.cpp runs (`strata generate` / the qwen4 serve path).
/// Qwen3.6 has an entry of its own (selenode::kernel::qwen35::run), so it is not one of them.
inline bool model_family_runs(ModelFamily f) { return f == ModelFamily::Qwen4Exp; }

inline std::string model_family_not_supported(ModelFamily f) {
    if (model_family_runs(f)) return {};
    if (f == ModelFamily::Unknown) return "this is not a model family this build knows";
    if (f == ModelFamily::Qwen35Moe)
        return std::string(model_family_title(f)) + " (architecture '" + model_family_arch(f) +
               "') runs through its own engine (selenode::kernel::qwen35::run), not the qwen4 program entry";
    return std::string(model_family_title(f)) + " (architecture '" + model_family_arch(f) + "') is not run by this build";
}

} // namespace selenode::kernel
