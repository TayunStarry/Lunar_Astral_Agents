// src/host/io.cpp - the standard-stream implementation of strata/host/io.hpp.
//
// Only the process form of the engine reaches this file's defaults: the in-process host installs
// callbacks before it starts the engine, and then nothing here is called.
#include "operator/host/io.hpp"

#if defined(_WIN32)
#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#include <io.h>
#else
#include <unistd.h>
#endif

#include <cstdarg>
#include <cstring>
#include <mutex>
#include <vector>

namespace selenode::kernel::host {
namespace {

std::mutex g_mu;
LineSink g_sink;
LineSource g_source;
EmbeddingSource g_embedding;

}  // namespace

void set_output(LineSink sink) {
    std::lock_guard<std::mutex> lk(g_mu);
    g_sink = std::move(sink);
}

void set_input(LineSource source) {
    std::lock_guard<std::mutex> lk(g_mu);
    g_source = std::move(source);
}

void set_embedding_source(EmbeddingSource source) {
    std::lock_guard<std::mutex> lk(g_mu);
    g_embedding = std::move(source);
}

const void* fetch_embedding(const char* name, int* bytes) {
    EmbeddingSource source;
    {
        std::lock_guard<std::mutex> lk(g_mu);
        source = g_embedding;
    }
    if (!source || name == nullptr || bytes == nullptr) return nullptr;
    return source(name, bytes);
}

void out(const char* fmt, ...) {
    char stack[4096];
    va_list ap;
    va_start(ap, fmt);
    const int need = std::vsnprintf(stack, sizeof stack, fmt, ap);
    va_end(ap);
    std::string text;
    if (need < 0) {
        return;
    } else if ((size_t) need < sizeof stack) {
        text.assign(stack, (size_t) need);
    } else {
        text.resize((size_t) need);
        va_start(ap, fmt);
        std::vsnprintf(&text[0], text.size() + 1, fmt, ap);
        va_end(ap);
    }
    LineSink sink;
    {
        std::lock_guard<std::mutex> lk(g_mu);
        sink = g_sink;
    }
    if (sink) {
        sink(text);
        return;
    }
    std::fwrite(text.data(), 1, text.size(), stdout);
}

void flush() {
    LineSink sink;
    {
        std::lock_guard<std::mutex> lk(g_mu);
        sink = g_sink;
    }
    if (!sink) std::fflush(stdout);
}

bool read_line(std::string* line) {
    LineSource source;
    {
        std::lock_guard<std::mutex> lk(g_mu);
        source = g_source;
    }
    if (source) return source(line);
    // The process form: a byte at a time off descriptor 0, so a STOP line reaches a request that is
    // still running (the serve loop reads on its own thread) and glibc's exit() never waits on a
    // stdio lock the reader holds.
    std::string l;
    char ch = 0;
    for (;;) {
#if defined(_WIN32)
        const int n = _read(0, &ch, 1);
#else
        const ssize_t n = ::read(0, &ch, 1);
#endif
        if (n <= 0) {
            if (l.empty()) return false;
            line->swap(l);
            return true;
        }
        if (ch == '\n') {
            line->swap(l);
            return true;
        }
        if (ch != '\r') l.push_back(ch);
    }
}

}  // namespace selenode::kernel::host
