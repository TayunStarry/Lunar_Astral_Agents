#include "model/qwen35_concept_reverse.h"

#include "foundation/gguf_file.h"

#include <algorithm>
#include <cmath>
#include <cstring>
#include <numeric>

namespace selenode::model {
namespace {

channel::Status fail(channel::StatusCode code, std::string message) {
    return channel::Status::error(code, std::move(message));
}

bool read_vector_f32(const GgufFile* file, const std::string& name, int cols, int rows,
                     std::vector<float>* out, std::string* error) {
    const GgufFile::TensorInfo* info = file->find_tensor(name);
    if (info == nullptr) {
        *error = "reverse.concept 缺少张量: " + name;
        return false;
    }
    if (info->type != SN_TYPE_F32) {
        *error = "reverse.concept 张量必须是 F32: " + name;
        return false;
    }
    if (rows <= 1) {
        if (info->n_dims != 1 || info->ne[0] != static_cast<uint64_t>(cols)) {
            *error = "reverse.concept 向量维度不匹配: " + name;
            return false;
        }
        out->resize(static_cast<size_t>(cols));
        std::memcpy(out->data(), file->tensor_data(*info),
                    static_cast<size_t>(cols) * sizeof(float));
        return true;
    }
    if (info->n_dims != 2 || info->ne[0] != static_cast<uint64_t>(cols) ||
        info->ne[1] != static_cast<uint64_t>(rows)) {
        *error = "reverse.concept 矩阵维度不匹配（要求 ne[0]=输入宽, ne[1]=输出宽）: " + name;
        return false;
    }
    const size_t n = static_cast<size_t>(cols) * static_cast<size_t>(rows);
    out->resize(n);
    std::memcpy(out->data(), file->tensor_data(*info), n * sizeof(float));
    return true;
}

float gelu_exact(float x) {
    return 0.5f * x * (1.0f + std::erff(x * 0.70710678118654752440f));
}

float sigmoid(float x) {
    if (x >= 0.0f) {
        const float e = std::exp(-x);
        return 1.0f / (1.0f + e);
    }
    const float e = std::exp(x);
    return e / (1.0f + e);
}

void layer_norm(const float* x, int n, const std::vector<float>& w, const std::vector<float>& b,
                float eps, float* out) {
    double mean = 0.0;
    for (int i = 0; i < n; ++i) mean += x[i];
    mean /= static_cast<double>(n);
    double var = 0.0;
    for (int i = 0; i < n; ++i) {
        const double d = x[i] - mean;
        var += d * d;
    }
    var /= static_cast<double>(n);
    const float inv = static_cast<float>(1.0 / std::sqrt(var + static_cast<double>(eps)));
    const float mf = static_cast<float>(mean);
    for (int i = 0; i < n; ++i) out[i] = (x[i] - mf) * inv * w[i] + b[i];
}

void linear(const float* x, int in_dim, const std::vector<float>& w, const std::vector<float>& b,
            int out_dim, float* out) {
    for (int o = 0; o < out_dim; ++o) {
        const float* row = w.data() + static_cast<size_t>(o) * static_cast<size_t>(in_dim);
        float acc = b[static_cast<size_t>(o)];
        for (int i = 0; i < in_dim; ++i) acc += row[i] * x[i];
        out[o] = acc;
    }
}

}  // namespace

Qwen35ConceptReverse::Qwen35ConceptReverse() = default;
Qwen35ConceptReverse::~Qwen35ConceptReverse() = default;

void Qwen35ConceptReverse::unload() {
    loaded_ = false;
    dim_ = hidden_ = concept_count_ = 0;
    threshold_ = 0.35f;
    max_concepts_ = 6;
    memory_chars_ = 90;
    max_new_ = 64;
    lexicon_.clear();
    generic_.clear();
    image_texts_.clear();
    text_texts_.clear();
    image_vectors_.clear();
    text_vectors_.clear();
    image_head_ = ConceptHead{};
    text_head_ = ConceptHead{};
}

channel::Status Qwen35ConceptReverse::load_from_file(const GgufFile* file, int expected_dim) {
    unload();
    if (file == nullptr) {
        return fail(channel::StatusCode::InvalidArgument, "reverse.concept 模块 GGUF 视图为空");
    }
    const std::string arch = file->kv_str("general.architecture");
    if (arch != "pr11_concept_reverse" || file->kv_u32("pr11.reverse.contract_version", 0) != 1) {
        return fail(channel::StatusCode::Unsupported,
                    "reverse.concept 模块不是 pr11_concept_reverse v1 权重");
    }
    dim_ = static_cast<int>(file->kv_u32("pr11.reverse.dim", 0));
    hidden_ = static_cast<int>(file->kv_u32("pr11.reverse.hidden", 0));
    concept_count_ = static_cast<int>(file->kv_u32("pr11.reverse.concept_count", 0));
    threshold_ = file->kv_f32("pr11.reverse.threshold", 0.35f);
    max_concepts_ = static_cast<int>(file->kv_u32("pr11.reverse.max_concepts", 6));
    memory_chars_ = static_cast<int>(file->kv_u32("pr11.reverse.memory_chars", 90));
    max_new_ = static_cast<int>(file->kv_u32("pr11.reverse.max_new", 64));
    const int img_count = static_cast<int>(file->kv_u32("pr11.reverse.image_memory_count", 0));
    const int txt_count = static_cast<int>(file->kv_u32("pr11.reverse.text_memory_count", 0));
    if (dim_ != expected_dim || dim_ <= 0 || hidden_ <= 0 || concept_count_ <= 0 ||
        img_count <= 0 || txt_count <= 0) {
        return fail(channel::StatusCode::InvalidArgument,
                    "reverse.concept 维度与主干 hidden 不匹配或配置非法");
    }
    const size_t lex_n = file->arr_n("pr11.reverse.lexicon");
    if (static_cast<int>(lex_n) != concept_count_) {
        return fail(channel::StatusCode::InvalidArgument,
                    "reverse.concept 方言词典数量与 concept_count 不一致");
    }
    lexicon_.reserve(lex_n);
    for (size_t i = 0; i < lex_n; ++i) {
        const char* s = file->arr_str("pr11.reverse.lexicon", i);
        lexicon_.emplace_back(s != nullptr ? s : "");
    }
    const size_t gen_n = file->arr_n("pr11.reverse.generic_concepts");
    for (size_t i = 0; i < gen_n; ++i) {
        const char* s = file->arr_str("pr11.reverse.generic_concepts", i);
        if (s != nullptr) generic_.insert(s);
    }
    if (static_cast<int>(file->arr_n("pr11.reverse.image_memory_texts")) != img_count ||
        static_cast<int>(file->arr_n("pr11.reverse.text_memory_texts")) != txt_count) {
        return fail(channel::StatusCode::InvalidArgument,
                    "reverse.concept 记忆文本数量与声明不一致");
    }
    image_texts_.reserve(static_cast<size_t>(img_count));
    for (int i = 0; i < img_count; ++i) {
        const char* s = file->arr_str("pr11.reverse.image_memory_texts", static_cast<size_t>(i));
        image_texts_.emplace_back(s != nullptr ? s : "");
    }
    text_texts_.reserve(static_cast<size_t>(txt_count));
    for (int i = 0; i < txt_count; ++i) {
        const char* s = file->arr_str("pr11.reverse.text_memory_texts", static_cast<size_t>(i));
        text_texts_.emplace_back(s != nullptr ? s : "");
    }

    std::string err;
    const auto load_head = [&](const char* prefix, ConceptHead* head) -> bool {
        const std::string p(prefix);
        return read_vector_f32(file, p + ".net.0.weight", dim_, 1, &head->ln_w, &err) &&
               read_vector_f32(file, p + ".net.0.bias", dim_, 1, &head->ln_b, &err) &&
               read_vector_f32(file, p + ".net.1.weight", dim_, hidden_, &head->fc1_w, &err) &&
               read_vector_f32(file, p + ".net.1.bias", hidden_, 1, &head->fc1_b, &err) &&
               read_vector_f32(file, p + ".net.4.weight", hidden_, hidden_, &head->fc2_w, &err) &&
               read_vector_f32(file, p + ".net.4.bias", hidden_, 1, &head->fc2_b, &err) &&
               read_vector_f32(file, p + ".net.7.weight", hidden_, concept_count_, &head->fc3_w, &err) &&
               read_vector_f32(file, p + ".net.7.bias", concept_count_, 1, &head->fc3_b, &err);
    };
    if (!load_head("image_head", &image_head_) || !load_head("text_head", &text_head_)) {
        unload();
        return fail(channel::StatusCode::InvalidArgument, err);
    }
    if (!read_vector_f32(file, "image_memory.vectors", dim_, img_count, &image_vectors_, &err) ||
        !read_vector_f32(file, "text_memory.vectors", dim_, txt_count, &text_vectors_, &err)) {
        unload();
        return fail(channel::StatusCode::InvalidArgument, err);
    }
    loaded_ = true;
    return channel::Status::success();
}

void Qwen35ConceptReverse::run_head(const ConceptHead& head, const std::vector<float>& x,
                                    std::vector<float>* probs) const {
    probs->assign(static_cast<size_t>(concept_count_), 0.0f);
    std::vector<float> ln(static_cast<size_t>(dim_));
    layer_norm(x.data(), dim_, head.ln_w, head.ln_b, 1e-5f, ln.data());
    std::vector<float> h1(static_cast<size_t>(hidden_));
    linear(ln.data(), dim_, head.fc1_w, head.fc1_b, hidden_, h1.data());
    for (float& v : h1) v = gelu_exact(v);
    std::vector<float> h2(static_cast<size_t>(hidden_));
    linear(h1.data(), hidden_, head.fc2_w, head.fc2_b, hidden_, h2.data());
    for (float& v : h2) v = gelu_exact(v);
    std::vector<float> logits(static_cast<size_t>(concept_count_));
    linear(h2.data(), hidden_, head.fc3_w, head.fc3_b, concept_count_, logits.data());
    for (int i = 0; i < concept_count_; ++i) {
        (*probs)[static_cast<size_t>(i)] = sigmoid(logits[static_cast<size_t>(i)]);
    }
}

std::vector<std::string> Qwen35ConceptReverse::select_concepts(
    const std::vector<float>& probs) const {
    std::vector<int> order(static_cast<size_t>(concept_count_));
    std::iota(order.begin(), order.end(), 0);
    std::stable_sort(order.begin(), order.end(), [&](int a, int b) {
        return probs[static_cast<size_t>(a)] > probs[static_cast<size_t>(b)];
    });
    std::vector<std::string> out;
    for (int idx : order) {
        if (probs[static_cast<size_t>(idx)] < threshold_) break;
        const std::string& w = lexicon_[static_cast<size_t>(idx)];
        if (generic_.count(w) != 0) continue;
        bool duplicate = false;
        for (const auto& x : out) {
            if (w.find(x) != std::string::npos || x.find(w) != std::string::npos) {
                duplicate = true;
                break;
            }
        }
        if (duplicate) continue;
        out.push_back(w);
        if (static_cast<int>(out.size()) >= max_concepts_) break;
    }
    if (out.empty()) {
        const int k = std::min(3, concept_count_);
        for (int i = 0; i < k; ++i) out.push_back(lexicon_[static_cast<size_t>(order[i])]);
    }
    return out;
}

void Qwen35ConceptReverse::lookup_memory(const std::vector<float>& v, const std::string& modality,
                                         std::string* text, float* similarity) const {
    const auto scan = [&](const std::vector<float>& bank, int count,
                          const std::vector<std::string>& texts, bool* found, float* best,
                          int* best_idx) {
        for (int i = 0; i < count; ++i) {
            const float* row = bank.data() + static_cast<size_t>(i) * static_cast<size_t>(dim_);
            float dot = 0.0f;
            for (int d = 0; d < dim_; ++d) dot += row[d] * v[static_cast<size_t>(d)];
            if (!*found || dot > *best) {
                *found = true;
                *best = dot;
                *best_idx = i;
            }
        }
    };
    bool found = false;
    float best = -1e30f;
    int best_idx = 0;
    bool best_from_text = false;
    if (modality == "image") {
        scan(image_vectors_, static_cast<int>(image_texts_.size()), image_texts_, &found, &best, &best_idx);
    } else if (modality == "text") {
        best_from_text = true;
        scan(text_vectors_, static_cast<int>(text_texts_.size()), text_texts_, &found, &best, &best_idx);
    } else {
        int img_idx = 0;
        bool img_found = false;
        float img_best = -1e30f;
        scan(image_vectors_, static_cast<int>(image_texts_.size()), image_texts_, &img_found, &img_best, &img_idx);
        int txt_idx = 0;
        bool txt_found = false;
        float txt_best = -1e30f;
        scan(text_vectors_, static_cast<int>(text_texts_.size()), text_texts_, &txt_found, &txt_best, &txt_idx);
        if (img_found && (!txt_found || img_best >= txt_best)) {
            best = img_best;
            best_idx = img_idx;
            best_from_text = false;
            found = true;
        } else if (txt_found) {
            best = txt_best;
            best_idx = txt_idx;
            best_from_text = true;
            found = true;
        }
    }
    if (!found) {
        *text = "";
        *similarity = 0.0f;
        return;
    }
    *text = best_from_text ? text_texts_[static_cast<size_t>(best_idx)]
                           : image_texts_[static_cast<size_t>(best_idx)];
    *similarity = best;
}

channel::Status Qwen35ConceptReverse::infer(const float* vector, const std::string& modality,
                                            Result* out) const {
    if (!loaded_) {
        return fail(channel::StatusCode::Unsupported, "reverse.concept 概念模块未装载");
    }
    if (vector == nullptr || out == nullptr) {
        return fail(channel::StatusCode::InvalidArgument, "reverse.concept 输入或输出为空");
    }
    std::string mod = modality;
    std::transform(mod.begin(), mod.end(), mod.begin(),
                   [](unsigned char c) { return static_cast<char>(std::tolower(c)); });
    if (mod.empty()) mod = "auto";
    if (mod != "auto" && mod != "image" && mod != "text") {
        return fail(channel::StatusCode::InvalidArgument,
                    "reverse modality 仅支持 auto / image / text");
    }
    double sq = 0.0;
    for (int i = 0; i < dim_; ++i) {
        const double v = vector[i];
        if (!std::isfinite(v)) {
            return fail(channel::StatusCode::InvalidArgument, "reverse 向量包含 NaN 或 Inf");
        }
        sq += v * v;
    }
    const float inv = sq > 1e-24 ? static_cast<float>(1.0 / std::sqrt(sq)) : 1.0f;
    std::vector<float> v(static_cast<size_t>(dim_));
    for (int i = 0; i < dim_; ++i) v[static_cast<size_t>(i)] = vector[i] * inv;

    std::vector<float> p_img, p_txt;
    run_head(image_head_, v, &p_img);
    run_head(text_head_, v, &p_txt);
    std::vector<float> prob(static_cast<size_t>(concept_count_), 0.0f);
    if (mod == "image") {
        prob = p_img;
    } else if (mod == "text") {
        prob = p_txt;
    } else {
        for (int i = 0; i < concept_count_; ++i) {
            prob[static_cast<size_t>(i)] =
                0.5f * (p_img[static_cast<size_t>(i)] + p_txt[static_cast<size_t>(i)]);
        }
    }
    out->modality = mod;
    out->concepts = select_concepts(prob);
    out->top_concept_prob = *std::max_element(prob.begin(), prob.end());
    lookup_memory(v, mod, &out->memory_ref, &out->memory_similarity);
    return channel::Status::success();
}

}  // namespace selenode::model