#ifndef __SD_CONDITIONING_TEXTUAL_INVERSION_H__
#define __SD_CONDITIONING_TEXTUAL_INVERSION_H__

#include "core/tensor.hpp"
#include "model_loader.h"

namespace sd {
    bool read_textual_inversion(ModelLoader& loader, sn_context* ctx, int64_t hidden_size, int64_t hidden_size2, sn_type type, sn_type type2, sn_tensor*& first, sn_tensor*& second);

    struct TextualInversion {
        ModelLoader::Dependencies sources;
        ModelLoader::Dependencies dependencies;
        Tensor<float> first;
        Tensor<float> second;
        std::map<std::string, std::pair<int, int>> token_ranges;

        void load(int64_t hidden_size, int64_t hidden_size2);
    };
}

#endif  // __SD_CONDITIONING_TEXTUAL_INVERSION_H__
