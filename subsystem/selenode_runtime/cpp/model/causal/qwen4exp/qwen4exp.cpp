// qwen4exp 通道实现：引擎编进本库同进程运行（源码在 cpp/kernel/src/qwen4 与 cpp/operator/src/qwen4），
// 本文件只做参数、行协议与分词，不含任何推理逻辑。没有子进程、没有管道、没有第二个 CUDA 上下文。
#include "model/qwen4exp.h"

#include "foundation/gguf_file.h"
#include "model/bpe_tokenizer.h"
#include "model/chat_template.h"
#include "model/qwen3vl_vision.h"

#include "operator/qwen4/host/serve_api.h"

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
    strata_serve_callbacks callbacks{};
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
    const int rc = strata_serve_run(static_cast<int>(argv.size()), argv.data(), &callbacks);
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

channel::Status Qwen4ExpChannel::load(const channel::LoadConfig& config) {
    config_ = config;
    if (config.pack.empty()) {
        return failure(channel::StatusCode::InvalidArgument, "缺少 pack（权重包路径）");
    }
    if (config.model_path.empty()) {
        return failure(channel::StatusCode::InvalidArgument, "缺少 model_path（主干 GGUF，分词器与模板来源）");
    }
    max_context_ = config.n_ctx > 0 ? config.n_ctx : 32768;

    // KV 上下文快照：按智能体标识保存整段会话。本通道把引擎写的会话文件登记进快照表，
    // 保留/淘汰/删除由主库 kv_snapshot_registry 统一管理（与 gemma4/qwen35 同一套生命周期）。
    fingerprint_ = hex64(fnv1a_text(config.pack + "|" + config.model_path + "|" + config.ple));
    snapshots_.configure(config.kv_prefix_cache_mb);
    {
        // 每个模型一个子目录，文件名里带指纹与智能体标识：换权重或换智能体都不会串。
        const std::filesystem::path root = config.kv_snapshot_dir.empty()
                                               ? std::filesystem::path("local_data/engine/kv_snapshots")
                                               : std::filesystem::u8path(config.kv_snapshot_dir);
        const std::filesystem::path stem = std::filesystem::u8path(config.model_path).stem();
        snapshot_dir_ = (root / stem.u8string()).lexically_normal().u8string();
        std::error_code ec;
        std::filesystem::create_directories(std::filesystem::u8path(snapshot_dir_), ec);
        prune_snapshots(snapshot_dir_, config.kv_snapshot_total_mb);
        std::fprintf(stderr, "qwen4exp: 上下文快照 %s（目录 %s，内存预算 %d MiB，目录预算 %d MiB）\n",
                     snapshots_.enabled() ? "开启" : "关闭", snapshot_dir_.c_str(),
                     config.kv_prefix_cache_mb, config.kv_snapshot_total_mb);
    }
    if (snapshots_.enabled()) kv_snapshot_registry().take(fingerprint_, &snapshots_);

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

    // 视觉投影（mmproj）：与 qwen3vl 同一个视觉塔（clip + qwen3vl_merger）。视觉塔在 CPU 上跑，
    // 显存留给引擎的权重与专家缓存。
    if (!config.mmproj_path.empty()) {
        vision_ = std::make_unique<Qwen3VLVisionEncoder>();
        const channel::Status st = vision_->load(config.mmproj_path, "cpu", config.threads);
        if (!st.ok()) {
            vision_.reset();
            return st;
        }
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
    args.push_back("--serve");

    engine_ = std::make_unique<Qwen4ExpServeHost>();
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

std::string Qwen4ExpChannel::snapshot_path(const std::string& key) const {
    const std::filesystem::path dir =
        snapshot_dir_.empty() ? std::filesystem::path(".") : std::filesystem::u8path(snapshot_dir_);
    const std::string name = "qwen4-" + fingerprint_.substr(0, 8) + "-" + hex64(fnv1a_text(key)) + ".session";
    return (dir / name).u8string();
}

void Qwen4ExpChannel::prune_snapshots(const std::string& dir, int total_mb) {
    if (total_mb <= 0 || dir.empty()) return;
    std::error_code ec;
    const std::filesystem::path root = std::filesystem::u8path(dir);
    if (!std::filesystem::is_directory(root, ec)) return;
    struct Item {
        std::filesystem::path path;
        uintmax_t bytes = 0;
        std::filesystem::file_time_type when{};
    };
    std::vector<Item> items;
    uintmax_t total = 0;
    for (const auto& entry : std::filesystem::directory_iterator(root, ec)) {
        if (ec) break;
        if (!entry.is_regular_file(ec) || entry.path().extension() != ".session") continue;
        const uintmax_t bytes = entry.file_size(ec);
        items.push_back({entry.path(), bytes, entry.last_write_time(ec)});
        total += bytes;
    }
    const uintmax_t budget = static_cast<uintmax_t>(total_mb) << 20;
    if (total <= budget) return;
    std::sort(items.begin(), items.end(), [](const Item& a, const Item& b) { return a.when < b.when; });
    size_t removed = 0;
    for (const Item& item : items) {
        if (total <= budget) break;
        std::filesystem::remove(item.path, ec);
        if (!ec) {
            total -= item.bytes;
            ++removed;
        }
        std::error_code ignored;
        std::filesystem::remove(std::filesystem::u8path(item.path.u8string() + ".meta"), ignored);
    }
    if (removed > 0) {
        std::fprintf(stderr, "qwen4exp: 快照目录超出预算，删除 %zu 个最旧会话（%s）\n", removed, dir.c_str());
    }
}

bool Qwen4ExpChannel::load_snapshot_meta(const std::string& session_path, KvSnapshot* out) {
    if (out == nullptr || session_path.empty()) return false;
    std::FILE* file = std::fopen((session_path + ".meta").c_str(), "rb");
    if (file == nullptr) return false;
    int32_t magic = 0;
    int64_t count = 0;
    uint64_t media = 0;
    bool ok = std::fread(&magic, sizeof magic, 1, file) == 1 && magic == 0x4d345134 /* "Q4SM" */ &&
              std::fread(&media, sizeof media, 1, file) == 1 &&
              std::fread(&count, sizeof count, 1, file) == 1 && count > 0 && count <= (1 << 24);
    if (ok) {
        out->tokens.assign(static_cast<size_t>(count), 0);
        ok = std::fread(out->tokens.data(), sizeof(int32_t), static_cast<size_t>(count), file) ==
             static_cast<size_t>(count);
        out->media_hash = media;
        out->external_path = session_path;
    }
    std::fclose(file);
    return ok;
}

void Qwen4ExpChannel::write_snapshot_meta(const std::string& session_path, const KvSnapshot& snapshot) {
    if (session_path.empty()) return;
    std::FILE* file = std::fopen((session_path + ".meta").c_str(), "wb");
    if (file == nullptr) return;
    const int32_t magic = 0x4d345134; /* "Q4SM" */
    const int64_t count = static_cast<int64_t>(snapshot.tokens.size());
    std::fwrite(&magic, sizeof magic, 1, file);
    std::fwrite(&snapshot.media_hash, sizeof snapshot.media_hash, 1, file);
    std::fwrite(&count, sizeof count, 1, file);
    if (count > 0) {
        std::fwrite(snapshot.tokens.data(), sizeof(int32_t), static_cast<size_t>(count), file);
    }
    std::fclose(file);
}

void Qwen4ExpChannel::unload() {
    // 卸载不写“整模型会话”：上下文已经按智能体标识落成快照文件，这里只把它们寄存在进程级表里，
    // 同一模型重载时取回（与 gemma4/qwen35 同一套生命周期）。
    if (engine_) {
        engine_->stop();
        engine_.reset();
    }
    if (snapshots_.entries() > 0) kv_snapshot_registry().put(fingerprint_, std::move(snapshots_));
    snapshots_ = KvSnapshotCache{};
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
    const bool persist = request.cache_priority >= 1 && !request.cache_key.empty() && snapshots_.enabled();
    if (persist) {
        KvSnapshot snap;
        // 先查进程内快照表；冷启动（表是空的）时读该标识在磁盘上的元数据。
        bool have = snapshots_.get(request.cache_key, &snap);
        if (!have) have = load_snapshot_meta(snapshot_path(request.cache_key), &snap);
        if (have) {
            // 只有「快照与 prompt 之一是另一个的前缀」才恢复：续写时快照整体是本轮 prompt 的前缀，
            // 重放时 prompt 是快照的前缀。月华这类每轮开头就变化的 prompt 公共前缀只有几个 token，
            // 恢复一个几百 MB 的旧会话既白读磁盘，又会让引擎从零重算（日志里 reused=0）。
            const size_t prompt_size = request.prompt_tokens.size();
            const size_t prefix = kv_common_prefix(snap.tokens, request.prompt_tokens);
            const bool covered = prefix > 0 && prefix == std::min(snap.tokens.size(), prompt_size);
            const bool usable = !snap.external_path.empty() &&
                                std::filesystem::exists(std::filesystem::u8path(snap.external_path)) &&
                                covered && snap.media_hash == kv_media_hash(request.media);
            if (usable && engine_restore(snap.external_path, 120000)) {
                std::fprintf(stderr, "qwen4exp: 复用智能体 %s 的会话（快照 %zu tok，公共前缀 %zu/%zu）\n",
                             request.cache_key.c_str(), snap.tokens.size(), prefix, prompt_size);
            } else if (!usable) {
                std::fprintf(stderr,
                             "qwen4exp: 快照与请求前缀不匹配，跳过恢复（快照 %zu tok，公共前缀 %zu/%zu）\n",
                             snap.tokens.size(), prefix, prompt_size);
            }
            snapshots_.put(request.cache_key, std::move(snap));   // 文件由下一次保存覆盖，淘汰时删除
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
            if (persist && out->stop != "cancel") {
                const std::string path = snapshot_path(request.cache_key);
                if (engine_save(path, 120000)) {
                    KvSnapshot snap;
                    snap.tokens = request.prompt_tokens;
                    snap.tokens.insert(snap.tokens.end(), out->tokens.begin(), out->tokens.end());
                    snap.media_hash = kv_media_hash(request.media);
                    snap.external_path = path;
                    write_snapshot_meta(path, snap);   // 冷启动按 key 恢复要靠它
                    snapshots_.put(request.cache_key, std::move(snap));
                } else {
                    std::fprintf(stderr, "qwen4exp: 快照保存失败（%s）\n", path.c_str());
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
