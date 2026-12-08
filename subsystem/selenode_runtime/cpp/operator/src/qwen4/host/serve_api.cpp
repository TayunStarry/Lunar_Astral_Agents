// src/host/serve_api.cpp - strata/host/serve_api.h: wire the host's two callbacks to the engine ports.
#include "operator/qwen4/host/serve_api.h"

#include "operator/qwen4/host/io.hpp"

#include <exception>
#include <string>
#include <vector>

int strata_engine_main(int argc, char** argv);

extern "C" int strata_serve_run(int argc, const char* const* argv, const strata_serve_callbacks* cb) {
    if (cb == nullptr || cb->read_line == nullptr || cb->write_text == nullptr) return -1;

    // The engine takes a writable char* array: keep one copy of the arguments.
    std::vector<std::string> owned;
    if (argc > 0) owned.assign(argv, argv + argc);
    std::vector<char*> av;
    av.reserve(owned.size());
    for (std::string& s : owned) av.push_back(&s[0]);

    // A request line is the whole GEN prompt: a full context (32768 ids) is a few hundred KiB, so the
    // buffer is generous on purpose (a short one would truncate the request, not split it).
    std::vector<char> line_buf(8u << 20);

    strata::host::set_input([cb, &line_buf](std::string* line) {
        const int n = cb->read_line(cb->user, line_buf.data(), (int) line_buf.size());
        if (n <= 0) return false;
        line->assign(line_buf.data(), (size_t) n);
        return true;
    });
    strata::host::set_output([cb](const std::string& text) {
        if (!text.empty()) cb->write_text(cb->user, text.data(), (int) text.size());
    });
    strata::host::set_embedding_source([cb](const char* name, int* bytes) -> const void* {
        if (cb->fetch_embedding == nullptr) return nullptr;
        return cb->fetch_embedding(cb->user, name, bytes);
    });

    int rc = 0;
    try {
        rc = strata_engine_main((int) av.size(), av.data());
    } catch (const std::exception& e) {
        const std::string msg = std::string("ERR engine: ") + e.what() + "\n";
        cb->write_text(cb->user, msg.data(), (int) msg.size());
        rc = 1;
    } catch (...) {
        const char msg[] = "ERR engine: unknown failure\n";
        cb->write_text(cb->user, msg, (int) sizeof msg - 1);
        rc = 1;
    }

    strata::host::set_input(nullptr);
    strata::host::set_output(nullptr);
    strata::host::set_embedding_source(nullptr);
    return rc;
}
