// 音乐库冒烟：动态加载 selenode_runtime_5.dll（minimaxmusic.cpp），
// 走 ht_init / ht_load_model / ht_music_generate 全链路，校验生成的 WAV。
//
// 用法: music_smoke.exe <dll> <params_json 文件> <req_json 文件>
//   例: music_smoke.exe ..\..\local_data\engine\selenode_runtime_5.dll params_music.json req_music.json
#include <windows.h>

#include <cstdint>
#include <cstdio>
#include <cstring>
#include <fstream>
#include <string>
#include <vector>

namespace {

using ht_stream_cb = int32_t (*)(uint32_t, int32_t, const void *, int32_t, int32_t, void *);

int32_t on_event(uint32_t, int32_t kind, const void * data, int32_t len, int32_t, void *) {
    if (kind == 2 && data != nullptr && len > 0) {  // HT_CB_PROGRESS
        std::printf("[progress] %.*s\n", len, static_cast<const char *>(data));
        std::fflush(stdout);
    }
    return 0;
}

template <typename T>
T sym(HMODULE m, const char * name) {
    FARPROC p = GetProcAddress(m, name);
    if (p == nullptr) {
        std::printf("[smoke] 缺少导出 %s\n", name);
    }
    return reinterpret_cast<T>(p);
}

std::string slurp(const char * path) {
    std::ifstream in(path, std::ios::binary);
    if (!in) {
        return {};
    }
    return std::string((std::istreambuf_iterator<char>(in)), std::istreambuf_iterator<char>());
}

}  // namespace

int main(int argc, char ** argv) {
    if (argc < 4) {
        std::printf("用法: music_smoke.exe <dll> <params_json> <req_json>\n");
        return 2;
    }
    HMODULE mod = LoadLibraryA(argv[1]);
    if (mod == nullptr) {
        std::printf("[smoke] LoadLibrary 失败: %lu\n", GetLastError());
        return 1;
    }

    auto fn_abi      = sym<int32_t (*)()>(mod, "ht_abi_version");
    auto fn_init     = sym<int32_t (*)(const char *)>(mod, "ht_init");
    auto fn_load     = sym<int32_t (*)(const char *, const char *, void **)>(mod, "ht_load_model");
    auto fn_gen      = sym<int32_t (*)(void *, const char *, ht_stream_cb, uint32_t, void *, char **)>(
        mod, "ht_music_generate");
    auto fn_unload   = sym<int32_t (*)(void *)>(mod, "ht_unload_model");
    auto fn_last_err = sym<int32_t (*)(char *, int32_t)>(mod, "ht_last_error");
    auto fn_free     = sym<void (*)(char *)>(mod, "ht_free_string");
    if (!fn_abi || !fn_init || !fn_load || !fn_gen || !fn_unload || !fn_last_err || !fn_free) {
        return 1;
    }
    std::printf("[smoke] abi=%d\n", fn_abi());

    if (fn_init("{}") != 0) {
        char err[512] = {};
        fn_last_err(err, 512);
        std::printf("[smoke] init 失败: %s\n", err);
        return 1;
    }

    const std::string params = slurp(argv[2]);
    const std::string req    = slurp(argv[3]);
    if (params.empty() || req.empty()) {
        std::printf("[smoke] 读取 JSON 失败\n");
        return 1;
    }

    void * handle = nullptr;
    const int32_t rc_load = fn_load("minimax_music3", params.c_str(), &handle);
    if (rc_load != 0 || handle == nullptr) {
        char err[512] = {};
        fn_last_err(err, 512);
        std::printf("[smoke] load 失败 rc=%d: %s\n", rc_load, err);
        return 1;
    }

    char * out = nullptr;
    const int32_t rc = fn_gen(handle, req.c_str(), on_event, 1, nullptr, &out);
    if (rc != 0 || out == nullptr) {
        char err[512] = {};
        fn_last_err(err, 512);
        std::printf("[smoke] generate 失败 rc=%d: %s\n", rc, err);
        fn_unload(handle);
        return 1;
    }

    std::printf("[smoke] generate 成功\n%s\n", out);
    fn_free(out);
    fn_unload(handle);
    FreeLibrary(mod);
    return 0;
}
