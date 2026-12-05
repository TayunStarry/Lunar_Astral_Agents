#ifndef __SD_API_GENERATION_H__
#define __SD_API_GENERATION_H__

#include <atomic>
#include <map>
#include <mutex>
#include <string>

#include "api/generation_template.h"
#include "api/options.h"
#include "dgl/context.h"
#include "dgl/graph.h"
#include "model_definition.h"

namespace sd::api {
    struct GenerationContext {
        std::shared_ptr<sni_opt_t> options;
        OptConfig config;
        dgl::Context execution;
        std::recursive_mutex mutex;
        bool executing = false;
        std::atomic<sni_cancel_mode_t> cancellation{SNI_CANCEL_RESET};
        dgl::RunEvents* active_run           = nullptr;
        sni_generation_progress_cb_t progress = nullptr;
        void* progress_data                  = nullptr;
        sni_prompt_image_cb_t prompt_image    = nullptr;
        void* prompt_image_data              = nullptr;
        int sample_pass                      = 0;
        std::atomic<SDVersion> family{VERSION_COUNT};
        prediction_t default_prediction = PREDICTION_COUNT;
        bool wan_image_condition        = false;
        bool wan_vision_condition       = false;
        bool wan_end_vision             = false;
        bool wan_vace                   = false;
        std::string embedded_audio_vae;
        ModelLoader::Dependencies probe_dependencies;

        GenerationContext(const sni_opt_t* source, Operation purpose);
        const ModelDefinition& model_definition();
        void check_cancelled() const;
    };

    class GenerationRun {
        GenerationContext& context_;

    public:
        explicit GenerationRun(GenerationContext& context);
        ~GenerationRun();
        GenerationRun(const GenerationRun&)            = delete;
        GenerationRun& operator=(const GenerationRun&) = delete;
    };

    struct GenerationProgram {
        std::string source;
        dgl::Values inputs;
    };

    dgl::Value execute_program(GenerationContext& context, const GenerationProgram& program, const dgl::Graph* compiled = nullptr);
    GenerationProgram component_program(GenerationContext& context);
    GenerationProgram image_program(GenerationContext& context, const ImageConfig& image, const sni_opt_t* explicit_options, int64_t seed);
    GenerationProgram video_program(GenerationContext& context, const VideoConfig& video, const sni_opt_t* explicit_options, int64_t seed);
    sni_status_t generate_images(GenerationContext& context, const sni_img_gen_opt_t* options, sni_result_t** result);
    sni_status_t generate_video(GenerationContext& context, const sni_vid_gen_opt_t* options, sni_result_t** result);
}

#endif  // __SD_API_GENERATION_H__
