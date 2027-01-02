// qwen4exp 通道实现：引擎编进本库同进程运行（源码在 cpp/kernel/src 与 cpp/operator/src），
// 本文件只做参数、行协议与分词，不含任何推理逻辑。没有子进程、没有管道、没有第二个 CUDA 上下文。
#include "model/qwen4exp.h"

#include "foundation/gguf_file.h"
#include "kvstore/kv_policy.h"
#include "kvstore/kv_stats.h"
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

uint64_t fnv1a_text(const std::string& text) {
    uint64_t hash = 1469598103934665603ull;
    for (unsigned char c : text) {
        hash ^= c;
        hash *= 1099511628211ull;
    }
    return hash;
}

std::string hex64(uint64_t value) {
    char text[17];
    std::snprintf(text, sizeof text, "%016llx", static_cast<unsigned long long>(value));
    return text;
}

} // namespace

// 引擎宿主：引擎入口占一条自己的线程，请求行经回调进入引擎的那条输入线程，
// 引擎写出的字节经回调回到这里的行队列。语义与管道版一致，只是两端都在本进程里。
struct Qwen4ExpServeHost {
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
    return static_cast<Qwen4ExpServeHost*>(user)->read_line(out, cap);
}

void host_write_text(void* user, const char* text, int len) {
    static_cast<Qwen4ExpServeHost*>(user)->on_text(text, len);
}

const void* host_fetch_embedding(void* user, const char* name, int* bytes) {
    return static_cast<Qwen4ExpServeHost*>(user)->fetch_embedding(name, bytes);
}

} // namespace

bool Qwen4ExpServeHost::start(const std::vector<std::string>& args) {
    callbacks.user = this;
    callbacks.read_line = &host_read_line;
    callbacks.write_text = &host_write_text;
    callbacks.fetch_embedding = &host_fetch_embedding;
    running.store(true);
    worker = std::thread([this, args] { run(args); });
    return true;
}

void Qwen4ExpServeHost::set_blob(const std::string& name, const std::vector<uint8_t>* data) {
    std::lock_guard<std::mutex> lk(blob_mu);
    blob_name = name;
    blob = data;
}

void Qwen4ExpServeHost::clear_blob() {
    std::lock_guard<std::mutex> lk(blob_mu);
    blob_name.clear();
    blob = nullptr;
}

const void* Qwen4ExpServeHost::fetch_embedding(const char* name, int* bytes) {
    std::lock_guard<std::mutex> lk(blob_mu);
    if (blob == nullptr || name == nullptr || blob_name != name) return nullptr;
    *bytes = static_cast<int>(blob->size());
    return blob->data();
}

void Qwen4ExpServeHost::run(const std::vector<std::string>& args) {
    // 引擎按 argv[0] 之后解析参数：给一个名字占位。
    std::vector<std::string> argv_text;
    argv_text.reserve(args.size() + 1);
    argv_text.push_back("qwen4exp");
    argv_text.insert(argv_text.end(), args.begin(), args.end());
    std::vector<const char*> argv;
    argv.reserve(argv_text.size());
    for (const std::string& s : argv_text) argv.push_back(s.c_str());
    const int rc = snk_serve_run(static_cast<int>(argv.size()), argv.data(), &callbacks);
    if (rc != 0) std::fprintf(stderr, "qwen4exp: 引擎退出码 %d\n", rc);
    {
        std::lock_guard<std::mutex> lk(out_mu);
        out_eof = true;
    }
    out_cv.notify_all();
    running.store(false);
}

int Qwen4ExpServeHost::read_line(char* out, int cap) {
    std::unique_lock<std::mutex> lk(in_mu);
    in_cv.wait(lk, [this] { return !in_lines.empty() || in_eof; });
    if (in_lines.empty()) return 0;
    std::string line = std::move(in_lines.front());
    in_lines.pop_front();
    // 引擎给的缓冲按整条请求行给足（GEN 的全部 token id 在一行里）；真放不下就报错而不是悄悄截断，
    // 截断的 id 序列会被引擎当成另一段提示词。
    if (line.size() + 1 > static_cast<size_t>(cap)) {
        std::fprintf(stderr, "qwen4exp: 请求行 %zu 字节超过引擎缓冲 %d 字节，已丢弃\n", line.size(), cap);
        return 0;
    }
    std::memcpy(out, line.data(), line.size());
    out[line.size()] = '\0';
    return static_cast<int>(line.size());
}

void Qwen4ExpServeHost::on_text(const char* text, int len) {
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

bool Qwen4ExpServeHost::write_line(const std::string& line) {
    if (!running.load()) return false;
    {
        std::lock_guard<std::mutex> lk(in_mu);
        if (in_eof) return false;
        in_lines.push_back(line);
    }
    in_cv.notify_one();
    return true;
}

bool Qwen4ExpServeHost::next_line(std::string* out, int timeout_ms) {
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

bool Qwen4ExpServeHost::eof_reached() {
    std::lock_guard<std::mutex> lk(out_mu);
    return out_eof && out_lines.empty();
}

void Qwen4ExpServeHost::stop() {
    // 引擎收到 QUIT 会自己收尾（保存学习到的专家档案、释放权重与显存）后返回；返回即线程结束。
    // 模块本身不卸载：引擎按「程序」写就，反复装载时沿用同一个模块，卸载只会把 cudart 从共享上下文里摘掉。
    write_line("QUIT");
    if (worker.joinable()) worker.join();
}

Qwen4ExpChannel::Qwen4ExpChannel() = default;
Qwen4ExpChannel::~Qwen4ExpChannel() { unload(); }

channel::Status Qwen4ExpChannel::load(const channel::LoadConfig& in_config) {
    // pack 不再由配置声明：标准 GGUF 的 manifest 是派生物，缺省就落在主干分片旁边（<模型目录>/pack），
    // 首次装载时由引擎按分片就地生成，配置里因此只留 GGUF 读取路径。
    channel::LoadConfig config = in_config;
    if (config.pack.empty() && !config.model_path.empty()) {
        config.pack = (std::filesystem::path(config.model_path).parent_path() / "pack").string();
    }
    config_ = config;
    if (config.pack.empty()) {
        return failure(channel::StatusCode::InvalidArgument, "缺少 pack（权重包路径）");
    }
    if (config.model_path.empty()) {
        return failure(channel::StatusCode::InvalidArgument, "缺少 model_path（主干 GGUF，分词器与模板来源）");
    }
    max_context_ = config.n_ctx > 0 ? config.n_ctx : 32768;

    // KV 上下文快照：按智能体标识保存整段会话。字节走 kvstore 的 SSD 层（内容寻址块），
    // 索引与保留/淘汰/删除与其它架构同一套规则（优先级 + LRU + ssd_mib 预算）。
    fingerprint_ = hex64(fnv1a_text(config.pack + "|" + config.model_path + "|" + config.ple));
    std::fprintf(stderr, "qwen4exp: 上下文快照 %s（块仓库目录 %s）\n",
                 kvstore::store().enabled() ? "开启" : "关闭", kvstore::disk::dir().c_str());

    // 分词器与聊天模板只依赖 GGUF 元数据；读完就关掉映射，权重由引擎独占访问。
    std::string error;
    {
        std::unique_ptr<GgufFile> gguf = GgufFile::open(config.model_path, &error);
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

    // 视觉投影（mmproj）：与 qwen3vl 同一个视觉塔（clip + qwen3vl_merger）。
    // 有 CUDA 时视觉塔上 GPU（1024×1024 实测 CPU 约 16s → CUDA 约 0.18s），
    // 并由引擎的 --vram-reserve-mib 预留图形工作区；显式 cpu 或 SNK_VISION_BACKEND=cpu 仍走 CPU。
    bool vision_on_gpu = false;
    if (!config.mmproj_path.empty()) {
        vision_ = std::make_unique<Qwen3VLVisionEncoder>();
        std::string vision_backend = config.backend.empty() ? "cpu" : config.backend;
        if (const char* env = std::getenv("SNK_VISION_BACKEND"); env != nullptr && env[0] != '\0') {
            vision_backend = env;
        }
        const channel::Status st = vision_->load(config.mmproj_path, vision_backend, config.threads);
        if (!st.ok()) {
            vision_.reset();
            return st;
        }
        vision_on_gpu = vision_->backend() == "cuda";
        std::fprintf(stderr, "qwen4exp: 视觉塔运行在 %s（%s）\n", vision_on_gpu ? "GPU" : "CPU",
                     vision_->backend().c_str());
        media_begin_ = tokenizer_->token_id("<|vision_start|>");
        media_end_ = tokenizer_->token_id("<|vision_end|>");
        media_placeholder_ = tokenizer_->token_id("<|image_pad|>");
        if (media_begin_ < 0 || media_end_ < 0 || media_placeholder_ < 0) {
            vision_.reset();
            return failure(channel::StatusCode::Unsupported, "词表缺少 Qwen4 图像标记");
        }
    }

    std::vector<std::string> args;
    args.push_back("--pack");
    args.push_back(config.pack);
    args.push_back("--native");
    args.push_back(config.model_path);
    if (vision_ != nullptr) {
        // GENI 请求（带图）与逐 cell 的图像位置表都由它开启。
        args.push_back("--vision");
    }
    if (!config.ple.empty()) {
        args.push_back("--ple-gguf");
        args.push_back(config.ple);
        // Engram 表的驻留方式：ssd=按需从磁盘读（引擎的 direct），mmap 映射，ram 锁页常驻。
        args.push_back("--ple-io");
        args.push_back(config.engram_placement == "mmap" || config.engram_placement == "ram"
                           ? config.engram_placement
                           : "direct");
        if (config.engram_row_cache > 0) {
            args.push_back("--ple-row-cache");
            args.push_back(std::to_string(config.engram_row_cache));
        }
    }
    if (!config.expert_profile.empty()) {
        args.push_back("--expert-profile");
        args.push_back(config.expert_profile);
    }
    if (!config.expert_cache_mode.empty()) {
        args.push_back("--expert-cache");
        args.push_back(config.expert_cache_mode);
    }
    args.push_back("--max-context");
    args.push_back(std::to_string(max_context_));
    if (config.spec_window > 0) {
        args.push_back("--spec");
        args.push_back(std::to_string(config.spec_window));
    }
    if (!config.prefill_mode.empty()) {
        args.push_back("--prefill");
        args.push_back(config.prefill_mode);
    }
    if (vision_on_gpu) {
        // 视觉塔权重此时已占住显存（引擎按 cudaMemGetInfo 看到的空闲量自然扣除）；
        // 这里再让引擎留出视觉塔单次编码的图工作区：2048×2048 最坏输入实测约 0.8 GiB
        // （权重+工作区合计峰值约 1.65 GiB，1024 档约 1.26 GiB），1280 MiB 留足余量。
        args.push_back("--vram-reserve-mib");
        args.push_back("1280");
    }
    // 上下文连续性由本通道的 kvstore 快照（SAVE / RESTORE）提供；引擎侧的会话驻留与 SSD 换出
    // 在当前工作负载下只写不读，还持续挤占快照的 SSD 预算，因此关闭。
    args.push_back("--conversation-cache-mib");
    args.push_back("0");
    args.push_back("--serve");

    engine_ = std::make_unique<Qwen4ExpServeHost>();
    if (std::getenv("SNK_ARGS_DUMP") != nullptr) {
        std::string all;
        for (const auto& a : args) { all += a; all += ' '; }
        std::fprintf(stderr, "qwen4exp args: %s\n", all.c_str());
    }
    engine_->start(args);

    // 等 READY：权重装载在引擎内完成，装载期间的其它输出行按诊断信息转写到 stderr。
    const Clock::time_point deadline = Clock::now() + std::chrono::seconds(900);
    for (;;) {
        std::string line;
        if (engine_->next_line(&line, 1000)) {
            if (line.rfind("READY", 0) == 0) break;
            if (line.rfind("ERR", 0) == 0) {
                engine_->stop();
                engine_.reset();
                return failure(channel::StatusCode::Backend, "qwen4exp: " + line);
            }
            std::fprintf(stderr, "qwen4exp: %s\n", line.c_str());
            continue;
        }
        if (engine_->eof_reached()) {
            engine_->stop();
            engine_.reset();
            return failure(channel::StatusCode::Backend, "qwen4exp 引擎在 READY 之前退出");
        }
        if (Clock::now() > deadline) {
            engine_->stop();
            engine_.reset();
            return failure(channel::StatusCode::Backend, "等待 qwen4exp READY 超时");
        }
    }

    // 冷启动不恢复任何“整模型会话”：上下文恢复只走按智能体标识的快照（首个请求按 key 命中）。
    return channel::Status::success();
}

bool Qwen4ExpChannel::engine_save(const std::string& path, int timeout_ms) {
    if (!engine_ || !engine_->running.load() || path.empty()) return false;
    engine_->write_line("SAVE " + path);
    const Clock::time_point deadline = Clock::now() + std::chrono::milliseconds(timeout_ms);
    for (;;) {
        std::string line;
        if (!engine_->next_line(&line, 250)) {
            if (engine_->eof_reached() || Clock::now() > deadline) return false;
            continue;
        }
        if (line.rfind("SAVED", 0) == 0) return true;
        if (line.rfind("ERR", 0) == 0 || line.rfind("SERR", 0) == 0) return false;
        // SESSION / SWAIT 是进度与等待提示，忽略。
    }
}

bool Qwen4ExpChannel::engine_restore(const std::string& path, int timeout_ms) {
    if (!engine_ || !engine_->running.load() || path.empty()) return false;
    engine_->write_line("RESTORE " + path);
    const Clock::time_point deadline = Clock::now() + std::chrono::milliseconds(timeout_ms);
    for (;;) {
        std::string line;
        if (!engine_->next_line(&line, 250)) {
            if (engine_->eof_reached() || Clock::now() > deadline) return false;
            continue;
        }
        if (line.rfind("RESTORED", 0) == 0) return true;
        // FATAL：恢复中途失败后引擎已退出，后续请求也不会成功。
        if (line.rfind("ERR", 0) == 0 || line.rfind("SERR", 0) == 0 || line.rfind("FATAL", 0) == 0) return false;
    }
}

bool Qwen4ExpChannel::capture_session(kvstore::Entry* out, int64_t* written) {
    if (out == nullptr) return false;
    if (written != nullptr) *written = 0;
    // 引擎只会整段写文件，所以这里先让引擎写一份临时会话，再切块进 CAS 并删掉临时文件。
    // 第二版给引擎加 SAVE_STREAM 之后，这段的临时文件与二次拷贝可以一起去掉。
    const std::string temp = kvstore::disk::temp_path(".session");
    if (!engine_save(temp, 120000)) {
        std::error_code ignored;
        std::filesystem::remove(std::filesystem::u8path(temp), ignored);
        return false;
    }
    std::string error;
    std::vector<kvstore::BlockRef> blocks;
    int64_t bytes = 0;
    const bool ok = kvstore::disk::chunk(temp, &blocks, &bytes, &error);
    {
        std::error_code ignored;
        std::filesystem::remove(std::filesystem::u8path(temp), ignored);
    }
    if (!ok) {
        std::fprintf(stderr, "qwen4exp: 会话切块失败（%s）\n", error.c_str());
        return false;
    }
    out->blocks = std::move(blocks);
    if (written != nullptr) *written = bytes;
    return true;
}

bool Qwen4ExpChannel::restore_session(const kvstore::Entry& snapshot) {
    if (snapshot.blocks.empty()) return false;
    const std::string temp = kvstore::disk::temp_path(".restore");
    std::string error;
    if (!kvstore::disk::materialize(snapshot.blocks, temp, &error)) {
        std::fprintf(stderr, "qwen4exp: 会话还原失败（%s）\n", error.c_str());
        return false;
    }
    const bool ok = engine_restore(temp, 120000);
    std::error_code ignored;
    std::filesystem::remove(std::filesystem::u8path(temp), ignored);
    return ok;
}

void Qwen4ExpChannel::unload() {
    // 卸载不写“整模型会话”：上下文已经按智能体标识落成快照，索引留在全局仓库里，
    // 同一模型重载时原样可见（与 gemma4/qwen35 同一套生命周期）。
    if (engine_) {
        engine_->stop();
        engine_.reset();
    }
    vision_.reset();
    media_begin_ = media_end_ = media_placeholder_ = -1;
    tokenizer_.reset();
    chat_template_.reset();
}

channel::Status Qwen4ExpChannel::encode_image(const channel::ImageInput& image,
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

channel::Status Qwen4ExpChannel::media_tokens(channel::MediaTokens* out) const {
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

channel::Status Qwen4ExpChannel::tokenize(const std::string& text, std::vector<int32_t>* out) {
    return tokenize_ex(text, true, true, out);
}

channel::Status Qwen4ExpChannel::tokenize_ex(const std::string& text, bool add_special, bool parse_special,
                                             std::vector<int32_t>* out) {
    if (!tokenizer_) return failure(channel::StatusCode::NotLoaded, "分词器未加载");
    if (out == nullptr) return failure(channel::StatusCode::InvalidArgument, "分词输出为空");
    tokenizer_->tokenize(text, add_special, parse_special, out);
    return channel::Status::success();
}

channel::Status Qwen4ExpChannel::apply_chat_template(const std::string& vars_json, std::string* out) {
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

channel::Status Qwen4ExpChannel::token_piece(int32_t id, std::string* out) const {
    if (out == nullptr) return failure(channel::StatusCode::InvalidArgument, "输出指针为空");
    if (!tokenizer_) return failure(channel::StatusCode::NotLoaded, "分词器未加载");
    *out = tokenizer_->decode_token(id);
    return channel::Status::success();
}

int32_t Qwen4ExpChannel::bos_token() const {
    return tokenizer_ ? tokenizer_->config().bos : -1;
}

channel::Status Qwen4ExpChannel::embed(const std::string& text, channel::EmbeddingResult* out) {
    (void)text;
    (void)out;
    return failure(channel::StatusCode::Unsupported, "qwen4exp 通道不支持嵌入");
}

channel::Status Qwen4ExpChannel::generate(const channel::GenerateRequest& request,
                                          channel::GenerateResult* out) {
    if (out == nullptr) return failure(channel::StatusCode::InvalidArgument, "输出指针为空");
    if (!engine_ || !engine_->running.load()) {
        return failure(channel::StatusCode::NotLoaded, "qwen4exp 引擎未运行");
    }
    if (request.prompt_tokens.empty()) {
        return failure(channel::StatusCode::InvalidArgument, "提示词为空");
    }

    // 按智能体标识复用整段会话：命中快照就让引擎从该状态继续，prompt 仍全量下发
    // （引擎按最长公共前缀只算新增）。媒体指纹不一致时不复用：同一段 token 无法区分图片内容。
    const bool persist = request.cache_priority >= 1 && !request.cache_key.empty() && kvstore::store().enabled();
    if (persist) {
        kvstore::Entry snap;
        // 全局仓库就是唯一索引：SSD 层的条目在进程启动时已由 manifest 重建，冷启动也能命中。
        const bool have = kvstore::store().take(fingerprint_, request.cache_key, &snap);
        if (!have) {
            kvstore::stats().note(kvstore::Event::skip_missing);
        }
        if (have) {
            // 只有「快照与 prompt 之一是另一个的前缀」才恢复：续写时快照整体是本轮 prompt 的前缀，
            // 重放时 prompt 是快照的前缀。月华这类每轮开头就变化的 prompt 公共前缀只有几个 token，
            // 恢复一个几百 MB 的旧会话既白读磁盘，又会让引擎从零重算（日志里 reused=0）。
            const size_t prompt_size = request.prompt_tokens.size();
            const size_t prefix = kvstore::common_prefix(snap.tokens, request.prompt_tokens);
            const bool covered = prefix > 0 && prefix == std::min(snap.tokens.size(), prompt_size);
            // 媒体指纹只比较快照覆盖到的 token 前缀内的图片：新回合追加了图片时，
            // 旧快照覆盖的是追加前的完整前缀，仍可恢复让引擎只算新增尾部。
            const size_t covered_tokens = covered ? std::min(snap.tokens.size(), prompt_size) : 0;
            const bool usable = !snap.blocks.empty() && covered &&
                                snap.media_hash == kvstore::media_hash_prefix(request.media, covered_tokens);
            if (usable && restore_session(snap)) {
                kvstore::stats().note(kvstore::Event::restored, kvstore::entry_disk_bytes(snap));
                std::fprintf(stderr, "qwen4exp: 复用智能体 %s 的会话（快照 %zu tok，公共前缀 %zu/%zu）\n",
                             request.cache_key.c_str(), snap.tokens.size(), prefix, prompt_size);
            } else if (!usable) {
                kvstore::stats().note(kvstore::Event::skip_short);
                std::fprintf(stderr,
                             "qwen4exp: 快照与请求前缀不匹配，跳过恢复（快照 %zu tok，公共前缀 %zu/%zu）\n",
                             snap.tokens.size(), prefix, prompt_size);
            } else {
                kvstore::stats().note(kvstore::Event::dropped_bad);
            }
            // 块与 manifest 都还在；条目放回库里，下次命中仍走同一条路径。
            kvstore::store().put(fingerprint_, request.cache_key, std::move(snap), request.cache_priority);
        }
    }

    // 引擎的上下文检查是 `prompt + max_new <= max_context - 8`（8 个 token 留给投机/verify 窗口），
    // 这里按同一口径夹取；否则刚好占满的请求会被引擎以「exceeds the context」拒绝。
    constexpr int kEngineContextSlack = 8;
    const int prompt_tokens = static_cast<int>(request.prompt_tokens.size());
    int max_new = request.max_tokens;
    const int room = max_context_ - prompt_tokens - kEngineContextSlack;
    if (max_new <= 0 || max_new > room) max_new = room;
    if (max_new < 1) {
        return failure(channel::StatusCode::InvalidArgument,
                       "上下文已满，没有生成余量（prompt " + std::to_string(prompt_tokens) + " tok，上限 " +
                           std::to_string(max_context_) + " tok）");
    }

    const channel::SamplingConfig& s = request.sampling;
    int top_k = s.top_k <= 0 ? 64 : (s.top_k > 64 ? 64 : s.top_k);
    char keys[256];
    // 键名与引擎一致：temperature / top_p / top_k / min_p / seed（缺的键按引擎默认）。
    std::snprintf(keys, sizeof keys,
                  " temperature=%.4f top_p=%.4f top_k=%d min_p=%.4f penalty_repeat=%.4f seed=%u",
                  s.temperature, s.top_p, top_k, s.min_p, s.repeat_penalty, s.seed);
    // 非人格智能体默认 cache_priority=0：一次性请求不切分检查点、不驻留会话缓存、
    // 也不把整段会话换出到 SSD；人格智能体（priority>=1）照常保留跨轮上下文。
    if (request.cache_priority < 1) {
        const size_t used = std::strlen(keys);
        std::snprintf(keys + used, sizeof(keys) - used, " ckpt=0");
    }

    // 带图请求：把每张图的嵌入打成 SVE1 记录（n, grid_w, grid_h, n_embd + n*n_embd 个 float），
    // 引擎按名字在内存里取用；图片内容指纹作为 img_keys 参与会话缓存的比对。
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
        media_blob_name_ = "qwen4exp-media";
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

    const Clock::time_point t0 = Clock::now();
    if (!engine_->write_line(line)) {
        engine_->clear_blob();
        media_blob_.clear();
        engine_->stop();
        return failure(channel::StatusCode::Internal, "写入 qwen4exp 请求失败（引擎已退出）");
    }

    bool first = true;
    bool stop_sent = false;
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
                engine_->stop();
                return failure(channel::StatusCode::Internal, "qwen4exp 引擎退出（未收到 DONE）");
            }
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
            // 把这一轮的完整会话（prompt + 生成）存成该智能体的快照：下一轮同标识的请求接着它继续。
            // 低于策略门槛的上下文不值得落盘：恢复一次的代价高于重算。
            if (persist && out->stop != "cancel" &&
                static_cast<int64_t>(request.prompt_tokens.size() + out->tokens.size()) >=
                    kvstore::current_policy().min_capture_tokens) {
                kvstore::Entry snap;
                snap.tokens = request.prompt_tokens;
                snap.tokens.insert(snap.tokens.end(), out->tokens.begin(), out->tokens.end());
                snap.media_hash = kvstore::media_hash_prefix(request.media, snap.tokens.size());
                int64_t written = 0;
                if (capture_session(&snap, &written)) {
                    if (kvstore::store().put(fingerprint_, request.cache_key, std::move(snap),
                                             request.cache_priority)) {
                        // 记的是真正写盘的字节（去重命中的块不写），写放大因此可以直接读出来。
                        kvstore::stats().note(kvstore::Event::saved, written);
                    }
                } else {
                    std::fprintf(stderr, "qwen4exp: 快照保存失败（智能体 %s）\n", request.cache_key.c_str());
                }
            }
            if (out->stop == "cancel") {
                return failure(channel::StatusCode::Canceled, "qwen4exp: 请求已取消");
            }
            return channel::Status::success();
        }
        if (reply.rfind("ERR ", 0) == 0) {
            // ERR 之后不会再有 DONE：本次请求到此为止，引擎继续服务后续请求。
            engine_->clear_blob();
            media_blob_.clear();
            return failure(channel::StatusCode::Internal, "qwen4exp: " + reply.substr(4));
        }
        // INFO / PSTAT / RESTORED / YIELDED 等不属于请求协议，忽略。
    }
}

} // namespace selenode::model
