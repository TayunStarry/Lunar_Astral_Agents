// qwen36 通道实现：引擎编进本库同进程运行（源码在 cpp/kernel/src 与 cpp/operator/src/qwen35），
// 本文件只做参数、行协议与分词，不含任何推理逻辑。没有子进程、没有管道、没有第二个 CUDA 上下文。
#include "model/qwen36.h"

#include "foundation/gguf_file.h"
#include "kvstore/kv_store.h"
#include "model/bpe_tokenizer.h"
#include "model/chat_template.h"
#include "model/qwen3vl_vision.h"

#include "operator/host/serve_api.h"

#include <algorithm>
#include <atomic>
#include <chrono>
#include <condition_variable>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <deque>
#include <filesystem>
#include <mutex>
#include <thread>

namespace selenode::model {
namespace {

using Clock = std::chrono::steady_clock;

channel::Status failure(channel::StatusCode code, std::string message) {
    return channel::Status::error(code, std::move(message));
}

double ms_since(Clock::time_point start) {
    return std::chrono::duration<double, std::milli>(Clock::now() - start).count();
}

} // namespace

// 引擎宿主：引擎入口占一条自己的线程，请求行经回调进入引擎的那条输入线程，
// 引擎写出的字节经回调回到这里的行队列。语义与管道版一致，只是两端都在本进程里。
struct Qwen36ServeHost {
    snk_serve_callbacks callbacks{};
    std::thread worker;

    std::mutex in_mu;
    std::condition_variable in_cv;
    std::deque<std::string> in_lines;
    bool in_eof = false;

    std::mutex out_mu;
    std::condition_variable out_cv;
    std::deque<std::string> out_lines;
    std::string out_partial;
    bool out_eof = false;

    std::atomic<bool> running{false};

    // 当前请求的图像嵌入：GENI 行只带名字，引擎按名字回调取用；DONE 之前保持有效。
    std::mutex blob_mu;
    std::string blob_name;
    const std::vector<uint8_t>* blob = nullptr;

    bool start(const std::vector<std::string>& args);
    bool write_line(const std::string& line);
    bool next_line(std::string* out, int timeout_ms);
    bool eof_reached();
    void stop();
    void set_blob(const std::string& name, const std::vector<uint8_t>* data);
    void clear_blob();

    // 引擎回调（free 函数转调）
    int read_line(char* buf, int cap);
    void on_text(const char* text, int len);
    const void* fetch_embedding(const char* name, int* bytes);

private:
    void run(const std::vector<std::string>& args);
};

namespace {

int host_read_line(void* user, char* out, int cap) {
    return static_cast<Qwen36ServeHost*>(user)->read_line(out, cap);
}

void host_write_text(void* user, const char* text, int len) {
    static_cast<Qwen36ServeHost*>(user)->on_text(text, len);
}

const void* host_fetch_embedding(void* user, const char* name, int* bytes) {
    return static_cast<Qwen36ServeHost*>(user)->fetch_embedding(name, bytes);
}

} // namespace

bool Qwen36ServeHost::start(const std::vector<std::string>& args) {
    callbacks.user = this;
    callbacks.read_line = &host_read_line;
    callbacks.write_text = &host_write_text;
    callbacks.fetch_embedding = &host_fetch_embedding;
    running.store(true);
    worker = std::thread([this, args] { run(args); });
    return true;
}

void Qwen36ServeHost::set_blob(const std::string& name, const std::vector<uint8_t>* data) {
    std::lock_guard<std::mutex> lk(blob_mu);
    blob_name = name;
    blob = data;
}

void Qwen36ServeHost::clear_blob() {
    std::lock_guard<std::mutex> lk(blob_mu);
    blob_name.clear();
    blob = nullptr;
}

const void* Qwen36ServeHost::fetch_embedding(const char* name, int* bytes) {
    std::lock_guard<std::mutex> lk(blob_mu);
    if (blob == nullptr || name == nullptr || blob_name != name) return nullptr;
    *bytes = static_cast<int>(blob->size());
    return blob->data();
}

void Qwen36ServeHost::run(const std::vector<std::string>& args) {
    // 引擎按 argv[0] 之后解析参数：给一个名字占位。
    std::vector<std::string> argv_text;
    argv_text.reserve(args.size() + 1);
    argv_text.push_back("qwen36");
    argv_text.insert(argv_text.end(), args.begin(), args.end());
    std::vector<const char*> argv;
    argv.reserve(argv_text.size());
    for (const std::string& s : argv_text) argv.push_back(s.c_str());
    const int rc = snk_q36_serve_run(static_cast<int>(argv.size()), argv.data(), &callbacks);
    if (rc != 0) std::fprintf(stderr, "qwen36: 引擎退出码 %d\n", rc);
    {
        std::lock_guard<std::mutex> lk(out_mu);
        out_eof = true;
    }
    out_cv.notify_all();
    running.store(false);
}

int Qwen36ServeHost::read_line(char* out, int cap) {
    std::unique_lock<std::mutex> lk(in_mu);
    in_cv.wait(lk, [this] { return !in_lines.empty() || in_eof; });
    if (in_lines.empty()) return 0;
    std::string line = std::move(in_lines.front());
    in_lines.pop_front();
    // 引擎给的缓冲按整条请求行给足（GEN 的全部 token id 在一行里）；真放不下就报错而不是悄悄截断，
    // 截断的 id 序列会被引擎当成另一段提示词。
    if (line.size() + 1 > static_cast<size_t>(cap)) {
        std::fprintf(stderr, "qwen36: 请求行 %zu 字节超过引擎缓冲 %d 字节，已丢弃\n", line.size(), cap);
        return 0;
    }
    std::memcpy(out, line.data(), line.size());
    out[line.size()] = '\0';
    return static_cast<int>(line.size());
}

void Qwen36ServeHost::on_text(const char* text, int len) {
    std::lock_guard<std::mutex> lk(out_mu);
    out_partial.append(text, static_cast<size_t>(len));
    size_t cut = 0;
    for (;;) {
        const size_t nl = out_partial.find('\n', cut);
        if (nl == std::string::npos) break;
        std::string line = out_partial.substr(cut, nl - cut);
        if (!line.empty() && line.back() == '\r') line.pop_back();
        out_lines.push_back(std::move(line));
        cut = nl + 1;
    }
    out_partial.erase(0, cut);
    out_cv.notify_all();
}

bool Qwen36ServeHost::write_line(const std::string& line) {
    if (!running.load()) return false;
    {
        std::lock_guard<std::mutex> lk(in_mu);
        if (in_eof) return false;
        in_lines.push_back(line);
    }
    in_cv.notify_one();
    return true;
}

bool Qwen36ServeHost::next_line(std::string* out, int timeout_ms) {
    std::unique_lock<std::mutex> lk(out_mu);
    if (!out_cv.wait_for(lk, std::chrono::milliseconds(timeout_ms),
                         [this] { return !out_lines.empty() || out_eof; })) {
        return false;
    }
    if (out_lines.empty()) return false;
    *out = std::move(out_lines.front());
    out_lines.pop_front();
    return true;
}

bool Qwen36ServeHost::eof_reached() {
    std::lock_guard<std::mutex> lk(out_mu);
    return out_eof && out_lines.empty();
}

void Qwen36ServeHost::stop() {
    // 引擎的 serve 循环在输入结束时自己收尾（释放权重与显存）后返回：这里给输入端的 EOF。
    {
        std::lock_guard<std::mutex> lk(in_mu);
        in_eof = true;
    }
    in_cv.notify_all();
    if (worker.joinable()) worker.join();
}

Qwen36Channel::Qwen36Channel() = default;
Qwen36Channel::~Qwen36Channel() { unload(); }

channel::Status Qwen36Channel::load(const channel::LoadConfig& in_config) {
    config_ = in_config;
    if (config_.model_path.empty()) {
        return failure(channel::StatusCode::InvalidArgument, "缺少 model_path（主干 GGUF，分词器与模板来源）");
    }
    max_context_ = config_.n_ctx > 0 ? config_.n_ctx : 32768;

    // 仓库条目的 owner：模型文件 + 体积 + 上下文 + KV 宽度。任一项变了，会话文件的字节就不是这一套的。
    {
        std::error_code ec;
        const std::uintmax_t size = std::filesystem::file_size(config_.model_path, ec);
        const std::string key = config_.model_path + "|q36|" + std::to_string(ec ? 0 : size) + "|" +
                                std::to_string(max_context_) + "|" + config_.kv_k;
        char buf[32];
        std::snprintf(buf, sizeof buf, "%016llx",
                      static_cast<unsigned long long>(std::hash<std::string>{}(key)));
        fingerprint_ = buf;
    }

    // 分词器与聊天模板只依赖 GGUF 元数据；读完就关掉映射，权重由引擎独占访问。
    std::string error;
    {
        std::unique_ptr<GgufFile> gguf = GgufFile::open(config_.model_path, &error);
        if (!gguf) {
            return failure(channel::StatusCode::Backend, "打开主干 GGUF 失败: " + error);
        }
        tokenizer_ = BpeTokenizer::load(*gguf, &error);
        if (!tokenizer_) {
            return failure(channel::StatusCode::Backend, "分词器装载失败: " + error);
        }
    }
    eos_ = tokenizer_->config().eos;
    template_error_.clear();
    if (!tokenizer_->config().chat_template.empty()) {
        chat_template_ = ChatTemplate::parse(tokenizer_->config().chat_template, &template_error_);
    }

    // 视觉投影（mmproj）：与 qwen3vl 同一个视觉塔（clip + qwen3vl_merger）。视觉塔在 CPU 上跑，
    // 显存留给引擎的权重与专家缓存。
    if (!config_.mmproj_path.empty()) {
        vision_ = std::make_unique<Qwen3VLVisionEncoder>();
        const channel::Status st = vision_->load(config_.mmproj_path, "cpu", config_.threads);
        if (!st.ok()) {
            vision_.reset();
            return st;
        }
        media_begin_ = tokenizer_->token_id("<|vision_start|>");
        media_end_ = tokenizer_->token_id("<|vision_end|>");
        media_placeholder_ = tokenizer_->token_id("<|image_pad|>");
        if (media_begin_ < 0 || media_end_ < 0 || media_placeholder_ < 0) {
            vision_.reset();
            return failure(channel::StatusCode::Unsupported, "词表缺少 Qwen3.6 图像标记");
        }
    }

    std::vector<std::string> args;
    args.push_back("--native");
    args.push_back(config_.model_path);
    if (vision_ != nullptr) args.push_back("--vision");
    args.push_back("--max-context");
    args.push_back(std::to_string(max_context_));
    // MTP 草稿数（GGUF 自带的 nextn 块）：0 关闭。
    if (config_.spec_draft_max > 0) {
        args.push_back("--mtp");
        args.push_back(std::to_string(config_.spec_draft_max));
        // 采样请求也用 MTP 投机：快约 1.4 倍，但每轮首 token 之后按贪心接受。
        if (config_.spec_sampled) args.push_back("--spec-sampled");
    }
    // CPU 专家池的 worker 数（专家不全放显存时由它算）；0 表示引擎按机器定。
    if (config_.threads > 0) {
        args.push_back("--pool-workers");
        args.push_back(std::to_string(config_.threads));
    }
    // 专家在显存里的额度（MiB）；0 表示引擎按剩余显存自动放置（放不下就走 CPU 专家池的混合模式）。
    if (config_.expert_vram_mb > 0) {
        args.push_back("--expert-vram");
        args.push_back(std::to_string(static_cast<double>(config_.expert_vram_mb) / 1024.0));
    }
    if (!config_.kv_k.empty()) {
        args.push_back("--kv");
        args.push_back(config_.kv_k == "f16" || config_.kv_k == "fp16" ? "fp16"
                        : config_.kv_k == "q8_0" || config_.kv_k == "fp8" ? "fp8"
                        : config_.kv_k == "q4_0" || config_.kv_k == "fp4" ? "fp4"
                                                                         : "fp32");
    }
    // 上下文连续性由本通道的 kvstore 快照提供；引擎侧的会话驻留与 SSD 换出只写不读，
    // 还会持续挤占快照的 SSD 预算，因此关闭。
    args.push_back("--conversation-cache-mib");
    args.push_back("0");
    args.push_back("--serve");

    engine_ = std::make_unique<Qwen36ServeHost>();
    if (std::getenv("SNK_ARGS_DUMP") != nullptr) {
        std::string all;
        for (const auto& a : args) { all += a; all += ' '; }
        std::fprintf(stderr, "qwen36 args: %s\n", all.c_str());
    }
    engine_->start(args);

    // 等 READY：权重装载与 warmup 在引擎内完成，装载期间的其它输出行按诊断信息转写到 stderr。
    const Clock::time_point deadline = Clock::now() + std::chrono::seconds(900);
    for (;;) {
        std::string line;
        if (engine_->next_line(&line, 1000)) {
            if (line.rfind("READY", 0) == 0) break;
            if (line.rfind("ERR", 0) == 0) {
                engine_->stop();
                engine_.reset();
                return failure(channel::StatusCode::Backend, "qwen36: " + line);
            }
            std::fprintf(stderr, "qwen36: %s\n", line.c_str());
            continue;
        }
        if (engine_->eof_reached()) {
            engine_->stop();
            engine_.reset();
            return failure(channel::StatusCode::Backend, "qwen36 引擎在 READY 之前退出");
        }
        if (Clock::now() > deadline) {
            engine_->stop();
            engine_.reset();
            return failure(channel::StatusCode::Backend, "等待 qwen36 READY 超时");
        }
    }
    return channel::Status::success();
}

void Qwen36Channel::unload() {
    if (engine_) {
        engine_->stop();
        engine_.reset();
    }
    vision_.reset();
    media_begin_ = media_end_ = media_placeholder_ = -1;
    tokenizer_.reset();
    chat_template_.reset();
}

channel::Status Qwen36Channel::encode_image(const channel::ImageInput& image,
                                            channel::MediaEmbedding* out) {
    if (vision_ == nullptr) {
        return failure(channel::StatusCode::Unsupported, "模型未装载视觉投影（mmproj）");
    }
    if (out == nullptr) {
        return failure(channel::StatusCode::InvalidArgument, "图像输出指针为空");
    }
    if (image.rgb == nullptr || image.width <= 0 || image.height <= 0) {
        return failure(channel::StatusCode::InvalidArgument, "图像像素为空");
    }
    return vision_->encode_image(image.rgb, image.width, image.height, &out->values,
                                 &out->n_tokens, &out->grid_w, &out->grid_h);
}

channel::Status Qwen36Channel::media_tokens(channel::MediaTokens* out) const {
    if (out == nullptr) {
        return failure(channel::StatusCode::InvalidArgument, "图像 token 输出为空");
    }
    if (media_begin_ < 0 || media_end_ < 0 || media_placeholder_ < 0) {
        return failure(channel::StatusCode::Unsupported, "词表缺少图像边界 token");
    }
    out->begin = media_begin_;
    out->end = media_end_;
    out->placeholder = media_placeholder_;
    return channel::Status::success();
}

channel::Status Qwen36Channel::tokenize(const std::string& text, std::vector<int32_t>* out) {
    return tokenize_ex(text, true, true, out);
}

channel::Status Qwen36Channel::tokenize_ex(const std::string& text, bool add_special, bool parse_special,
                                           std::vector<int32_t>* out) {
    if (!tokenizer_) return failure(channel::StatusCode::NotLoaded, "分词器未加载");
    if (out == nullptr) return failure(channel::StatusCode::InvalidArgument, "分词输出为空");
    tokenizer_->tokenize(text, add_special, parse_special, out);
    return channel::Status::success();
}

channel::Status Qwen36Channel::apply_chat_template(const std::string& vars_json, std::string* out) {
    if (out == nullptr) return failure(channel::StatusCode::InvalidArgument, "输出指针为空");
    if (!tokenizer_) return failure(channel::StatusCode::NotLoaded, "分词器未加载");
    if (!chat_template_) {
        return failure(channel::StatusCode::Unsupported,
                       template_error_.empty() ? "GGUF 未携带聊天模板" : "聊天模板解析失败: " + template_error_);
    }
    std::string render_error;
    if (!chat_template_->render(vars_json, tokenizer_->token_text(tokenizer_->config().bos),
                                eos_ >= 0 ? tokenizer_->token_text(eos_) : std::string(), out,
                                &render_error)) {
        return failure(channel::StatusCode::Internal, "聊天模板渲染失败: " + render_error);
    }
    return channel::Status::success();
}

channel::Status Qwen36Channel::token_piece(int32_t id, std::string* out) const {
    if (out == nullptr) return failure(channel::StatusCode::InvalidArgument, "输出指针为空");
    if (!tokenizer_) return failure(channel::StatusCode::NotLoaded, "分词器未加载");
    *out = tokenizer_->decode_token(id);
    return channel::Status::success();
}

int32_t Qwen36Channel::bos_token() const {
    return tokenizer_ ? tokenizer_->config().bos : -1;
}

// 会话复用归引擎：它按提示词的最长公共前缀挑会话（回合边界与周期性检查点都能落），
// 所以既能从前缀恢复、又不要求调用方严格延长；K/V 字节与恢复门槛由引擎自己算。
// 跨智能体 / 跨卸载的那一层在这里：引擎的会话可以导出成文件（SAVEAT / RESTORE），
// 文件进统一的 KV 仓库（按 模型指纹 + 智能体标识 记账，共用 SSD 预算与全库淘汰）。
channel::KvCapability Qwen36Channel::kv_capability() const {
    channel::KvCapability cap;
    cap.truncatable = true;
    cap.append_only = false;
    cap.max_ctx = max_context_;
    cap.bytes_per_token = 0;
    cap.media_sensitive = true;
    return cap;
}

// ---------------------------------------------------------------- 统一快照：会话文件 ↔ KV 仓库

std::string Qwen36Channel::kv_owner() const { return fingerprint_; }

std::string Qwen36Channel::kv_temp(const char* tag) const {
    kvstore::disk::ensure_dirs();
    return kvstore::disk::temp_path(tag);
}

void Qwen36Channel::kv_forget(const std::string& path) {
    if (path.empty()) return;
    std::error_code ec;
    std::filesystem::remove(path, ec);
}

// 命中：仓库里本智能体名下、token 序列严格短于这次提示词、且是它的前缀的那份会话文件，
// 取最长的装回引擎。装不回去（文件坏了 / 几何不同）就当没有，请求照旧由引擎自己读提示词。
size_t Qwen36Channel::kv_restore(const channel::GenerateRequest& request, std::string* tmp) {
    if (tmp == nullptr || request.cache_key.empty() || !kvstore::store().disk_enabled()) return 0;
    std::vector<std::pair<std::string, kvstore::Entry>> rows;
    if (!kvstore::store().list(fingerprint_, &rows)) return 0;
    const std::vector<int32_t>& prompt = request.prompt_tokens;
    const std::string* best = nullptr;
    size_t best_len = 0;
    std::string probe;   // 本智能体名下已有条目各自「长度@首个不同位置」，没命中时打一行便于定位
    for (const auto& row : rows) {
        const kvstore::Entry& e = row.second;
        if (row.first != request.cache_key) continue;   // 只有本智能体自己的会话：别人的前缀不可借用
        size_t same = 0;
        while (same < e.tokens.size() && same < prompt.size() && e.tokens[same] == prompt[same]) ++same;
        probe += " " + std::to_string(e.tokens.size()) + "@" + std::to_string(same);
        // 边界快照停在 prompt-1，所以它必须严格短于这次提示词；token 不同则不是它的前缀。
        if (e.tokens.empty() || e.tokens.size() >= prompt.size() || e.tokens.size() <= best_len) continue;
        if (same != e.tokens.size()) continue;
        best = &row.first;
        best_len = e.tokens.size();
    }
    if (best == nullptr) {
        if (!probe.empty()) {
            std::fprintf(stderr, "qwen36: no prefix hit for this agent (prompt %zu tok, held len@mismatch:%s)\n",
                         prompt.size(), probe.c_str());
        }
        return 0;
    }
    *tmp = kv_temp(".session");
    if (!kvstore::store().take_file(fingerprint_, *best, *tmp)) {
        kv_forget(*tmp);
        return 0;
    }
    if (!engine_->write_line("RESTORE " + *tmp)) {
        kv_forget(*tmp);
        return 0;
    }
    // RESTORE 是同步的，它的回执走在我们下一行之前：等到它，才知道装进去多少。
    size_t live = 0;
    const Clock::time_point deadline = Clock::now() + std::chrono::seconds(120);
    while (Clock::now() < deadline) {
        std::string reply;
        if (!engine_->next_line(&reply, 500)) {
            if (engine_->eof_reached()) break;
            continue;
        }
        if (reply.rfind("OK RESTORE", 0) == 0) {
            live = static_cast<size_t>(std::strtoll(reply.c_str() + 10, nullptr, 10));
            break;
        }
        if (reply.rfind("ERR", 0) == 0) {
            std::fprintf(stderr, "qwen36: %s\n", reply.c_str());
            break;
        }
    }
    kv_forget(*tmp);
    if (live == 0) return 0;
    return live;
}

// 本次请求在提示词边界（prompt-1 = live）留下的会话文件进仓库：tokens 就是它覆盖的前缀，
// 下一次同前缀的请求据此认出它。仓库拒收（超预算 / 写失败）时只记一行，请求本身不受影响。
void Qwen36Channel::kv_keep(const channel::GenerateRequest& request, const std::string& path, int64_t live) {
    const std::vector<int32_t>& prompt = request.prompt_tokens;
    if (path.empty() || live <= 0 || live > static_cast<int64_t>(prompt.size()) || request.cache_key.empty()) {
        kv_forget(path);
        return;
    }
    std::vector<int32_t> tokens(prompt.begin(), prompt.begin() + static_cast<long>(live));
    if (!kvstore::store().put_file(fingerprint_, request.cache_key, path, std::move(tokens), {},
                                   request.cache_priority)) {
        std::fprintf(stderr, "qwen36: the KV repository refused the session file (%lld tokens)\n",
                     static_cast<long long>(live));
    } else {
        // 一行账：导出多大、覆盖多少 token。增长式会话每轮只该多出「最后一段 + 尾部」的字节。
        std::error_code ec;
        const auto size = std::filesystem::file_size(std::filesystem::path(path), ec);
        std::fprintf(stderr, "qwen36: session file %.1f MiB for %lld tokens (repo disk %lld MiB / %lld MiB)\n",
                     ec ? 0.0 : static_cast<double>(size) / 1048576.0, static_cast<long long>(live),
                     static_cast<long long>(kvstore::store().disk_used() / 1048576),
                     static_cast<long long>(kvstore::store().disk_capacity() / 1048576));
    }
    kv_forget(path);
}

channel::Status Qwen36Channel::embed(const std::string& text, channel::EmbeddingResult* out) {
    (void)text;
    (void)out;
    return failure(channel::StatusCode::Unsupported, "qwen36 通道不支持嵌入");
}

channel::Status Qwen36Channel::generate(const channel::GenerateRequest& request,
                                        channel::GenerateResult* out) {
    if (out == nullptr) return failure(channel::StatusCode::InvalidArgument, "输出指针为空");
    if (!engine_ || !engine_->running.load()) {
        return failure(channel::StatusCode::NotLoaded, "qwen36 引擎未运行");
    }
    if (request.prompt_tokens.empty()) {
        return failure(channel::StatusCode::InvalidArgument, "提示词为空");
    }

    // 引擎的上下文检查是 `prompt + max_new <= max_context`，这里按同一口径夹取。
    const int prompt_tokens = static_cast<int>(request.prompt_tokens.size());
    int max_new = request.max_tokens;
    const int room = max_context_ - prompt_tokens;
    if (max_new <= 0 || max_new > room) max_new = room;
    if (max_new < 1) {
        return failure(channel::StatusCode::InvalidArgument,
                       "上下文已满，没有生成余量（prompt " + std::to_string(prompt_tokens) + " tok，上限 " +
                           std::to_string(max_context_) + " tok）");
    }

    const channel::SamplingConfig& s = request.sampling;
    int top_k = s.top_k <= 0 ? 64 : (s.top_k > 64 ? 64 : s.top_k);
    char keys[256];
    // 键名与引擎一致：temperature / top_p / top_k / min_p / penalty_repeat / seed（缺的键按引擎默认）。
    std::snprintf(keys, sizeof keys,
                  " temperature=%.4f top_p=%.4f top_k=%d min_p=%.4f penalty_repeat=%.4f seed=%u",
                  s.temperature, s.top_p, top_k, s.min_p, s.repeat_penalty, s.seed);

    // 带图请求：把每张图的嵌入打成 SVE1 记录（n, grid_w, grid_h, n_embd + n*n_embd 个 float），
    // 引擎按名字在内存里取用；图片内容指纹作为 img_keys 参与引擎会话缓存的比对。
    media_blob_.clear();
    std::string line;
    if (!request.media.empty()) {
        if (vision_ == nullptr) {
            return failure(channel::StatusCode::Unsupported, "模型未装载视觉投影（mmproj），无法处理图片");
        }
        const int dim = vision_->feature_dim();
        std::string img_keys;
        for (const channel::MediaEmbedding& m : request.media) {
            if (m.n_tokens <= 0 || m.grid_w <= 0 || m.grid_h <= 0 || m.grid_w * m.grid_h != m.n_tokens) {
                return failure(channel::StatusCode::InvalidArgument, "图像嵌入的 token 网格不合法");
            }
            if (m.values.size() != static_cast<size_t>(m.n_tokens) * static_cast<size_t>(dim)) {
                return failure(channel::StatusCode::InvalidArgument, "图像嵌入的维度与视觉塔输出不一致");
            }
            const int32_t hdr[5] = {0x31455653, m.n_tokens, m.grid_w, m.grid_h, dim};
            const uint8_t* hb = reinterpret_cast<const uint8_t*>(hdr);
            media_blob_.insert(media_blob_.end(), hb, hb + sizeof hdr);
            const uint8_t* vb = reinterpret_cast<const uint8_t*>(m.values.data());
            media_blob_.insert(media_blob_.end(), vb, vb + m.values.size() * sizeof(float));
            if (!img_keys.empty()) img_keys.push_back(',');
            char hex[24];
            std::snprintf(hex, sizeof hex, "%016llx", static_cast<unsigned long long>(m.content_hash));
            img_keys += hex;
        }
        media_blob_name_ = "qwen36-media";
        engine_->set_blob(media_blob_name_, &media_blob_);
        line = "GENI ";
        line += std::to_string(max_new);
        line += keys;
        line += " img_keys=";
        line += img_keys;
        line.push_back(' ');
        line += media_blob_name_;
    } else {
        line = "GEN ";
        line += std::to_string(max_new);
        line += keys;
    }
    line.push_back(' ');
    for (size_t i = 0; i < request.prompt_tokens.size(); ++i) {
        if (i != 0) line.push_back(',');
        line += std::to_string(request.prompt_tokens[i]);
    }

    out->tokens.clear();
    out->stop = "length";
    out->prompt_tokens = static_cast<int32_t>(request.prompt_tokens.size());
    out->cached_tokens = 0;
    out->draft_proposed = 0;
    out->draft_accepted = 0;
    out->prefill_ms = 0.0;
    out->gen_ms = 0.0;
    out->first_token_ms = 0.0;

    // 统一快照：先看仓库里有没有能当这次提示词前缀的会话文件（带图时跳过：token 序列分不出图片
    // 内容），再登记本次请求的导出目标——引擎读提示词到 prompt-1 时把那个边界的会话写进去，
    // 请求结束后由 kv_keep 收进仓库。仓库没开时一切照旧：引擎自己的会话缓存仍然在进程内复用。
    const bool kv_on = !request.cache_key.empty() && kvstore::store().disk_enabled() && request.media.empty();
    std::string save_tmp;
    if (kv_on) {
        std::string restore_tmp;
        kv_restore(request, &restore_tmp);
        if (request.cache_priority >= 1 && prompt_tokens >= 2) {
            // 边界退几格：正常是 1（末 token 重读，同一提示词下次从 prompt-1 续）。
            // 但提示词末尾若是模板的生成头（`<|im_start|>assistant\n`），下一轮这段后面会紧跟正文，
            // BPE 会在这里重新切分，停在 prompt-1 的 token 组就不再是下一轮提示词的严格前缀（实测差 3 个）。
            // 所以退到生成头之前：那里是上一段消息的收尾，追加正文不会改变它。
            int64_t back = 1;
            const int32_t im_start = tokenizer_ ? tokenizer_->token_id("<|im_start|>") : -1;
            const int32_t assistant = tokenizer_ ? tokenizer_->token_id("assistant") : -1;
            if (im_start >= 0) {
                const size_t n_tok = request.prompt_tokens.size();
                for (size_t i = n_tok; i-- > 0;) {
                    if (i + 1 >= n_tok) continue;
                    if (request.prompt_tokens[i] != im_start) continue;
                    const bool header = assistant < 0 || request.prompt_tokens[i + 1] == assistant;
                    if (!header) break;   // 末尾那段不是生成头，别往更早的消息里退
                    const int64_t b = static_cast<int64_t>(n_tok) - static_cast<int64_t>(i);
                    if (b >= 1 && b <= 8) back = b;
                    break;
                }
            }
            save_tmp = kv_temp(".session");
            if (!engine_->write_line("SAVEAT " + save_tmp + " " + std::to_string(back))) {
                kv_forget(save_tmp);
                save_tmp.clear();
            }
        }
    }

    const Clock::time_point t0 = Clock::now();
    if (!engine_->write_line(line)) {
        engine_->clear_blob();
        media_blob_.clear();
        kv_forget(save_tmp);
        engine_->stop();
        return failure(channel::StatusCode::Internal, "写入 qwen36 请求失败（引擎已退出）");
    }

    bool first = true;
    bool stop_sent = false;
    int64_t saved_live = 0;   // 引擎导出的边界位置（它写进会话文件的 token 数）
    for (;;) {
        std::string reply;
        if (!engine_->next_line(&reply, 20)) {
            // 超时（prefill 期间没有 token）：取消标志在这里才有机会生效。
            if (!stop_sent && request.cancel != nullptr && request.cancel->load()) {
                stop_sent = true;
                engine_->write_line("STOP");
            }
            if (engine_->eof_reached()) {
                engine_->clear_blob();
                media_blob_.clear();
                kv_forget(save_tmp);
                engine_->stop();
                return failure(channel::StatusCode::Internal, "qwen36 引擎退出（未收到 DONE）");
            }
            continue;
        }
        if (reply.rfind("SAVED ", 0) == 0) {
            long long live = 0, bytes = 0;
            std::sscanf(reply.c_str() + 6, "%lld %lld", &live, &bytes);
            saved_live = live;
            continue;
        }
        if (reply.rfind("SAVEERR", 0) == 0) {
            std::fprintf(stderr, "qwen36: %s\n", reply.c_str());
            continue;
        }
        if (reply.rfind("T ", 0) == 0) {
            const int32_t id = static_cast<int32_t>(std::strtol(reply.c_str() + 2, nullptr, 10));
            out->tokens.push_back(id);
            if (first) {
                first = false;
                out->first_token_ms = ms_since(t0);
            }
            // eos 由引擎判定并停止，这里只把它挡在文本流之外。
            if (id != eos_ && request.on_token && !request.on_token(id) && !stop_sent) {
                stop_sent = true;
                engine_->write_line("STOP");
            }
            continue;
        }
        if (reply.rfind("DONE ", 0) == 0) {
            // DONE <gen> <prompt> <prompt_ms> <decode_ms> <finish> <accepted> <offered> <reuse> ...
            long long produced = 0, prompt = 0, accepted = 0, offered = 0, reused = 0;
            double prefill_ms = 0.0, decode_ms = 0.0;
            char finish[32] = "";
            std::sscanf(reply.c_str() + 5, "%lld %lld %lf %lf %31s %lld %lld %lld", &produced, &prompt,
                        &prefill_ms, &decode_ms, finish, &accepted, &offered, &reused);
            out->prefill_ms = prefill_ms;
            out->gen_ms = decode_ms;
            out->draft_accepted = static_cast<int32_t>(accepted);
            out->draft_proposed = static_cast<int32_t>(offered);
            out->cached_tokens = static_cast<int32_t>(reused);
            if (prompt > 0) out->prompt_tokens = static_cast<int32_t>(prompt);
            out->stop = finish[0] != '\0' ? std::string(finish) : "length";
            (void)produced;
            engine_->clear_blob();
            media_blob_.clear();
            kv_keep(request, save_tmp, saved_live);   // 边界会话进仓库（没有边界导出时它什么也不做）
            if (out->stop == "cancel") {
                return failure(channel::StatusCode::Canceled, "qwen36: 请求已取消");
            }
            return channel::Status::success();
        }
        if (reply.rfind("ERR ", 0) == 0) {
            // ERR 之后不会再有 DONE：本次请求到此为止，引擎继续服务后续请求。
            engine_->clear_blob();
            media_blob_.clear();
            kv_forget(save_tmp);
            return failure(channel::StatusCode::Internal, "qwen36: " + reply.substr(4));
        }
        // INFO / PP / PSTAT 等不属于请求协议，忽略。
    }
}

} // namespace selenode::model
