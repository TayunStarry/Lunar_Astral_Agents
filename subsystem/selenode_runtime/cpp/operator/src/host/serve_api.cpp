// src/host/serve_api.cpp - strata/host/serve_api.h: wire the host's two callbacks to the engine ports.
#include "operator/host/serve_api.h"

#include "operator/host/io.hpp"

#include "operator/qwen35/engine.hpp"

#include <exception>
#include <string>
#include <vector>

int snk_engine_main(int argc, char** argv);

namespace {

/// Both engines share the wiring: the host's callbacks become the engine's input/output/embedding ports for the
/// lifetime of `entry`, and the ports go back to the standard streams on the way out.  `entry` is the family's own
/// run(): qwen4's program entry, or qwen35moe's (which reads the same lines and answers the same protocol).
int run_engine(int argc, const char* const* argv, const snk_serve_callbacks* cb, int (*entry)(int, char**)) {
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

    selenode::kernel::host::set_input([cb, &line_buf](std::string* line) {
        const int n = cb->read_line(cb->user, line_buf.data(), (int) line_buf.size());
        if (n <= 0) return false;
        line->assign(line_buf.data(), (size_t) n);
        return true;
    });
    selenode::kernel::host::set_output([cb](const std::string& text) {
        if (!text.empty()) cb->write_text(cb->user, text.data(), (int) text.size());
    });
    selenode::kernel::host::set_embedding_source([cb](const char* name, int* bytes) -> const void* {
        if (cb->fetch_embedding == nullptr) return nullptr;
        return cb->fetch_embedding(cb->user, name, bytes);
    });

    int rc = 0;
    try {
        rc = entry((int) av.size(), av.data());
    } catch (const std::exception& e) {
        const std::string msg = std::string("ERR engine: ") + e.what() + "\n";
        cb->write_text(cb->user, msg.data(), (int) msg.size());
        rc = 1;
    } catch (...) {
        const char msg[] = "ERR engine: unknown failure\n";
        cb->write_text(cb->user, msg, (int) sizeof msg - 1);
        rc = 1;
    }

    selenode::kernel::host::set_input(nullptr);
    selenode::kernel::host::set_output(nullptr);
    selenode::kernel::host::set_embedding_source(nullptr);
    return rc;
}

} // namespace

extern "C" int snk_serve_run(int argc, const char* const* argv, const snk_serve_callbacks* cb) {
    return run_engine(argc, argv, cb, &snk_engine_main);
}

extern "C" int snk_q36_serve_run(int argc, const char* const* argv, const snk_serve_callbacks* cb) {
    return run_engine(argc, argv, cb, &selenode::kernel::qwen35::run);
}
