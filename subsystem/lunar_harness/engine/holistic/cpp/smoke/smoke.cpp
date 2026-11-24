// 最小冒烟：动态加载 holistic_thinking_1.dll，验证导出与基础调用。
// 用法: smoke.exe <dll 路径> [模型参数 JSON] [chat|embed|tok]
#include <windows.h>

#include <cstdio>
#include <cstring>
#include <cstdint>
#include <chrono>
#include <fstream>
#include <iterator>
#include <sstream>
#include <string>
#include <vector>

namespace {

using ht_stream_cb = int32_t (*)(uint32_t, int32_t, const void *, int32_t, int32_t, void *);

int g_tokens = 0;
int g_quiet = 0;

int32_t on_event(uint32_t, int32_t kind, const void * data, int32_t len, int32_t, void *) {
    if (kind == 0 && data != nullptr && len > 0) {
        ++g_tokens;
        if (!g_quiet) {
            std::fwrite(data, 1, static_cast<size_t>(len), stdout);
            std::fflush(stdout);
        }
    }
    return 0;
}

template <typename T>
T sym(HMODULE m, const char * name) {
    FARPROC p = GetProcAddress(m, name);
    if (p == nullptr) {
        std::printf("[smoke] 缺少导出 %s\n", name);
        return nullptr;
    }
    return reinterpret_cast<T>(p);
}

std::string b64_encode(const std::vector<unsigned char> & in) {
    static const char * tbl =
        "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    std::string out;
    out.reserve((in.size() + 2) / 3 * 4);
    size_t i = 0;
    for (; i + 2 < in.size(); i += 3) {
        const uint32_t v = (in[i] << 16) | (in[i + 1] << 8) | in[i + 2];
        out.push_back(tbl[(v >> 18) & 63]);
        out.push_back(tbl[(v >> 12) & 63]);
        out.push_back(tbl[(v >> 6) & 63]);
        out.push_back(tbl[v & 63]);
    }
    if (i < in.size()) {
        uint32_t v = in[i] << 16;
        if (i + 1 < in.size()) {
            v |= in[i + 1] << 8;
        }
        out.push_back(tbl[(v >> 18) & 63]);
        out.push_back(tbl[(v >> 12) & 63]);
        out.push_back(i + 1 < in.size() ? tbl[(v >> 6) & 63] : '=');
        out.push_back('=');
    }
    return out;
}

} // namespace

int main(int argc, char ** argv) {
    if (argc < 2) {
        std::printf("用法: smoke.exe <dll> [params_json] [chat|embed|tok]\n");
        return 2;
    }

    HMODULE mod = LoadLibraryA(argv[1]);
    if (mod == nullptr) {
        std::printf("[smoke] LoadLibrary 失败: %lu\n", GetLastError());
        return 1;
    }
    std::printf("[smoke] LoadLibrary 成功\n");

    auto abi        = sym<int32_t (*)()>(mod, "ht_abi_version");
    auto init       = sym<int32_t (*)(const char *)>(mod, "ht_init");
    auto shutdown   = sym<void (*)()>(mod, "ht_shutdown");
    auto load       = sym<int32_t (*)(const char *, const char *, void **)>(mod, "ht_load_model");
    auto unload     = sym<int32_t (*)(void *)>(mod, "ht_unload_model");
    auto status     = sym<int32_t (*)(const char *, char *, int32_t)>(mod, "ht_status");
    auto lastErr    = sym<int32_t (*)(char *, int32_t)>(mod, "ht_last_error");
    auto freeStr    = sym<void (*)(char *)>(mod, "ht_free_string");
    auto chat       = sym<int32_t (*)(void *, const char *, ht_stream_cb, uint32_t, void *, char **)>(mod, "ht_chat");
    auto embedding  = sym<int32_t (*)(void *, const char *, char **)>(mod, "ht_embedding");
    auto tokenize   = sym<int32_t (*)(void *, const char *, char **)>(mod, "ht_tokenize");
    auto transcribe = sym<int32_t (*)(void *, const char *, char **)>(mod, "ht_transcribe");

    if (!abi || !init || !shutdown || !load || !unload || !status || !lastErr ||
        !freeStr || !chat || !embedding || !tokenize || !transcribe) {
        return 1;
    }

    std::printf("[smoke] abi=%d\n", abi());

    int rc = init("{}");
    if (rc != 0) {
        char err[1024] = {0};
        lastErr(err, sizeof(err));
        std::printf("[smoke] ht_init 失败 rc=%d: %s\n", rc, err);
        return 1;
    }

    if (argc >= 3) {
        std::string params = argv[2];
        if (params.size() > 1 && params[0] == '@') {
            std::ifstream in(params.c_str() + 1, std::ios::binary);
            if (!in) {
                std::printf("[smoke] 无法读取参数文件: %s\n", params.c_str() + 1);
                return 1;
            }
            std::ostringstream ss;
            ss << in.rdbuf();
            params = ss.str();
        }
        void * handle = nullptr;
        rc = load("smoke", params.c_str(), &handle);
        if (rc != 0) {
            char err[1024] = {0};
            lastErr(err, sizeof(err));
            std::printf("[smoke] ht_load_model 失败 rc=%d: %s\n", rc, err);
            shutdown();
            return 1;
        }
        std::printf("[smoke] ht_load_model 成功\n");

        char st[2048] = {0};
        if (status("smoke", st, sizeof(st)) == 0) {
            std::printf("[smoke] status: %s\n", st);
        }

        char * out = nullptr;
        if (tokenize(handle, "hello world", &out) == 0 && out != nullptr) {
            std::printf("[smoke] tokenize: %s\n", out);
            freeStr(out);
            out = nullptr;
        }

        const std::string mode = (argc >= 4) ? argv[3] : "tok";
        if (mode == "chat") {
            const char * req =
                "{\"messages\":[{\"role\":\"user\",\"content\":\"Reply with exactly: OK\"}],"
                "\"max_tokens\":16,\"temperature\":0,\"seed\":42}";
            std::printf("[smoke] chat tokens: ");
            rc = chat(handle, req, on_event, 7, nullptr, &out);
            std::printf("\n[smoke] chat rc=%d out=%s\n", rc, out ? out : "(null)");
            if (out) { freeStr(out); out = nullptr; }
        } else if (mode == "embed") {
            rc = embedding(handle, "{\"input\":\"hello world\"}", &out);
            if (rc == 0 && out != nullptr) {
                std::string s(out);
                if (s.size() > 240) {
                    s = s.substr(0, 240) + "...";
                }
                std::printf("[smoke] embedding rc=%d head=%s\n", rc, s.c_str());
                freeStr(out);
                out = nullptr;
            } else {
                char err[1024] = {0};
                lastErr(err, sizeof(err));
                std::printf("[smoke] embedding 失败 rc=%d: %s\n", rc, err);
            }
        } else if (mode == "tool") {
            const char * req =
                "{\"messages\":[{\"role\":\"user\",\"content\":\"查一下北京天气\"}],"
                "\"tools\":[{\"type\":\"function\",\"function\":{\"name\":\"get_weather\","
                "\"description\":\"查询城市天气\",\"parameters\":{\"type\":\"object\","
                "\"properties\":{\"city\":{\"type\":\"string\",\"description\":\"城市名\"}},"
                "\"required\":[\"city\"]}}}],"
                "\"tool_choice\":\"auto\",\"max_tokens\":128,\"temperature\":0,\"thinking\":false}";
            rc = chat(handle, req, on_event, 7, nullptr, &out);
            std::printf("\n[smoke] tool rc=%d out=%s\n", rc, out ? out : "(null)");
            if (out) { freeStr(out); out = nullptr; }
        } else if (mode == "asr") {
            if (argc < 5) {
                std::printf("[smoke] asr 模式需要 WAV 路径\n");
            } else {
                std::ifstream in(argv[4], std::ios::binary);
                std::vector<unsigned char> wav((std::istreambuf_iterator<char>(in)),
                                               std::istreambuf_iterator<char>());
                std::printf("[smoke] wav bytes=%zu\n", wav.size());
                const std::string req = "{\"audio\":\"" + b64_encode(wav) +
                                        "\",\"max_tokens\":64,\"temperature\":0}";
                rc = transcribe(handle, req.c_str(), &out);
                std::printf("[smoke] transcribe rc=%d out=%s\n", rc, out ? out : "(null)");
                if (out) { freeStr(out); out = nullptr; }
            }
        } else if (mode == "chatfile") {
            if (argc < 5) {
                std::printf("[smoke] chatfile 模式需要请求 JSON 路径\n");
            } else {
                std::ifstream in(argv[4], std::ios::binary);
                std::ostringstream ss;
                ss << in.rdbuf();
                const std::string req = ss.str();
                g_quiet = 1;
                g_tokens = 0;
                rc = chat(handle, req.c_str(), on_event, 21, nullptr, &out);
                if (out) { freeStr(out); out = nullptr; }
                std::printf("[smoke] warm rc=%d tokens=%d\n", rc, g_tokens);

                g_tokens = 0;
                const auto t0 = std::chrono::steady_clock::now();
                rc = chat(handle, req.c_str(), on_event, 22, nullptr, &out);
                const auto t1 = std::chrono::steady_clock::now();
                const double ms = std::chrono::duration<double, std::milli>(t1 - t0).count();
                const double tps = ms > 0.0 ? g_tokens / (ms / 1000.0) : 0.0;
                std::printf("[smoke] chatfile rc=%d tokens=%d elapsed=%.1fms tps=%.1f\n",
                            rc, g_tokens, ms, tps);
                std::printf("[smoke] chatfile out=%s\n", out ? out : "(null)");
                if (out) { freeStr(out); out = nullptr; }
                g_quiet = 0;
            }
        } else if (mode == "bench") {
            const char * req =
                "{\"messages\":[{\"role\":\"user\",\"content\":\"请连续输出关于人工智能历史的文字\"}],"
                "\"max_tokens\":128,\"temperature\":0.2,\"thinking\":false}";
            g_quiet = 1;
            g_tokens = 0;
            rc = chat(handle, req, on_event, 11, nullptr, &out);
            if (out) { freeStr(out); out = nullptr; }
            std::printf("[smoke] warm rc=%d tokens=%d\n", rc, g_tokens);

            g_tokens = 0;
            const auto t0 = std::chrono::steady_clock::now();
            rc = chat(handle, req, on_event, 12, nullptr, &out);
            const auto t1 = std::chrono::steady_clock::now();
            const double ms = std::chrono::duration<double, std::milli>(t1 - t0).count();
            const double tps = ms > 0.0 ? g_tokens / (ms / 1000.0) : 0.0;
            std::printf("[smoke] bench rc=%d tokens=%d elapsed=%.1fms tps=%.1f\n",
                        rc, g_tokens, ms, tps);
            std::printf("[smoke] bench out=%s\n", out ? out : "(null)");
            if (out) { freeStr(out); out = nullptr; }
            g_quiet = 0;
        }

        rc = unload(handle);
        std::printf("[smoke] ht_unload_model rc=%d\n", rc);
    }

    shutdown();
    FreeLibrary(mod);
    std::printf("[smoke] OK\n");
    return 0;
}
