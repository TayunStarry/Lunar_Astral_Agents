// include/strata/host/io.hpp - the engine's boundary to whoever runs it.
//
// The engine is written as a program: it reads serve requests from standard input and answers on
// standard output.  When it runs as its own process those two streams ARE the boundary; when it is
// loaded into a host (the Selenode runtime links it in-process) the host hands it a pair of
// callbacks instead, so no pipe, no child process and no second CUDA context are involved.
//
// Nothing below this header knows which of the two it is: every request line comes from
// `read_line`, every answer and diagnostic goes to `out`/`flush`.
//
// (Comments stay ASCII on purpose: this project compiles without /utf-8, and a non-ASCII comment
// can swallow the line break on MSVC's default code page.)
#pragma once

#include <cstdarg>
#include <cstdio>
#include <functional>
#include <string>

namespace selenode::kernel::host {

/// One answer or diagnostic line (the engine's writes end with '\n' as before).
using LineSink = std::function<void(const std::string&)>;
/// One request line, without the newline.  Returns false at end of input.
using LineSource = std::function<bool(std::string*)>;
/// One GENI request's image embeddings, by the name its line carries: the bytes and their size, or
/// null when the name is a file path.  The bytes stay valid until that request ends.
using EmbeddingSource = std::function<const void*(const char* name, int* bytes)>;

/// Install the host's ports.  An empty sink/source means the standard streams.
void set_output(LineSink sink);
void set_input(LineSource source);
void set_embedding_source(EmbeddingSource source);

/// The named embedding blob; null when no host source is installed or it does not know the name.
const void* fetch_embedding(const char* name, int* bytes);

/// `std::printf` for the engine: the formatted text goes to the installed sink.
void out(const char* fmt, ...);
/// `std::fflush(stdout)` for the engine: the sink is handed the flush (a no-op on the standard path).
void flush();

/// The next request line.  Returns false at end of input (the serve loop stops there).
bool read_line(std::string* line);

}  // namespace selenode::kernel::host
