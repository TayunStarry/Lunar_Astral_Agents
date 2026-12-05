#ifndef __SD_MODEL_VAE_AUDIO_VAE_HPP__
#define __SD_MODEL_VAE_AUDIO_VAE_HPP__

#include "core/graph_runner.h"
#include "core/util.h"

struct AudioVAERunner : public SNRunner {
    AudioVAERunner(sn_backend_t backend,
                   std::shared_ptr<RunnerWeightManager> weight_manager = nullptr)
        : SNRunner(backend, weight_manager) {}

    virtual void get_param_tensors(std::map<std::string, sn_tensor*>& tensors) = 0;
    virtual size_t get_params_mem_size()                                         = 0;
    virtual std::string get_desc()                                               = 0;
    virtual sd::Tensor<float> encode(int n_threads,
                                     const sd::Tensor<float>& waveform) {
        SNI_UNUSED(n_threads);
        SNI_UNUSED(waveform);
        return {};
    }
    virtual sd::Tensor<float> decode(int n_threads,
                                     const sd::Tensor<float>& latent_tensor) = 0;
    virtual int input_sample_rate() const {
        return output_sample_rate();
    }
    virtual int output_sample_rate() const = 0;
};

#endif  // __SD_MODEL_VAE_AUDIO_VAE_HPP__
