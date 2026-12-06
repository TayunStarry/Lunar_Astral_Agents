#pragma once

#ifndef __cplusplus
#error "This header is for C++ only"
#endif

#include "selenode_kernel.h"
#include "selenode_alloc.h"
#include "selenode_backend.h"
#include "selenode_gguf.h"
#include <memory>

// Smart pointers for sn types

// sn

struct sn_context_deleter { void operator()(sn_context * ctx) { sn_free(ctx); } };
struct gguf_context_deleter { void operator()(gguf_context * ctx) { gguf_free(ctx); } };

typedef std::unique_ptr<sn_context, sn_context_deleter> sn_context_ptr;
typedef std::unique_ptr<gguf_context, gguf_context_deleter> gguf_context_ptr;

// sn-alloc

struct sn_gallocr_deleter { void operator()(sn_gallocr_t galloc) { sn_gallocr_free(galloc); } };

typedef std::unique_ptr<sn_gallocr, sn_gallocr_deleter> sn_gallocr_ptr;

// sn-backend

struct sn_backend_deleter        { void operator()(sn_backend_t backend)       { sn_backend_free(backend); } };
struct sn_backend_buffer_deleter { void operator()(sn_backend_buffer_t buffer) { sn_backend_buffer_free(buffer); } };
struct sn_backend_event_deleter  { void operator()(sn_backend_event_t event)   { sn_backend_event_free(event); } };
struct sn_backend_sched_deleter  { void operator()(sn_backend_sched_t sched)   { sn_backend_sched_free(sched); } };

typedef std::unique_ptr<sn_backend,        sn_backend_deleter>        sn_backend_ptr;
typedef std::unique_ptr<sn_backend_buffer, sn_backend_buffer_deleter> sn_backend_buffer_ptr;
typedef std::unique_ptr<sn_backend_event,  sn_backend_event_deleter>  sn_backend_event_ptr;
typedef std::unique_ptr<sn_backend_sched,  sn_backend_sched_deleter>  sn_backend_sched_ptr;
