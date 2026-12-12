// include/operator/host/serve_api.h - run the qwen4 engine inside the caller's process.
//
// The engine was written as a program: arguments from the command line, request lines from standard
// input, answers on standard output.  This header replaces those two streams with callbacks the host
// supplies, so the engine runs on one of the host's threads - no child process, no pipe, no second
// CUDA context, and no separate engine DLL (the engine is linked into the runtime library).
//
// Host side:
//   strata_serve_callbacks cb{...};
//   call strata_serve_run(argc, argv, &cb) on a thread of your own: it loads the weights, prints
//   READY and serves until the input callback returns 0 or a QUIT line arrives.  0 = clean exit.
//
// Threading: read_line is called on the engine's stdin thread and must block until a line or the end
// of input is available; write_text is called from any engine thread (answers and diagnostics both),
// so the implementation locks.
#pragma once

#ifdef __cplusplus
extern "C" {
#endif

typedef struct strata_serve_callbacks {
    void* user;   ///< handed back to both callbacks unchanged
    /// Next request line (no newline).  1 = a line, 0 = end of input.
    int (*read_line)(void* user, char* out, int cap);
    /// Engine output (a partial line, or several lines; the bytes the engine wrote).
    void (*write_text)(void* user, const char* text, int len);
    /// A GENI request's image embeddings, by the name its line carries: the bytes (SVE1 records) and their
    /// size in *bytes, or null when the name is a file path instead.  May be null (files only).  The bytes
    /// must stay valid until that request's DONE.
    const void* (*fetch_embedding)(void* user, const char* name, int* bytes);
} strata_serve_callbacks;

/// Runs the whole engine lifetime on the calling thread.  cb and both callbacks must be non-null.
int strata_serve_run(int argc, const char* const* argv, const strata_serve_callbacks* cb);

/// The same contract for the Qwen3.6 (GGUF arch qwen35moe) engine: its own request loop, its own
/// conversation cache inside the engine (there is no SAVE / RESTORE here).  The line protocol is
/// identical (GEN / GENI / T / DONE / PP / STOP / ERR), so a host that speaks one speaks the other.
int strata_q36_serve_run(int argc, const char* const* argv, const strata_serve_callbacks* cb);

#ifdef __cplusplus
}
#endif
