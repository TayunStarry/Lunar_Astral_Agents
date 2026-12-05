#pragma once
#include "selenode_alloc.h"
#include "selenode_backend.h"
#include "selenode_kernel.h"

struct StaticGraph {
    sn_gallocr_t galloc          = nullptr;
    bool           direct          = false;
    bool           sched_allocated = false;
};

static bool static_graph_backend_supports(sn_backend_t backend, struct sn_cgraph * gf) {
    for (int i = 0; i < sn_graph_n_nodes(gf); i++) {
        if (!sn_backend_supports_op(backend, sn_graph_node(gf, i))) {
            return false;
        }
    }
    return true;
}

static void static_graph_release(StaticGraph * sg, sn_backend_sched_t sched) {
    if (sg->galloc) {
        sn_gallocr_free(sg->galloc);
    }
    if (sg->sched_allocated && sched) {
        sn_backend_sched_reset(sched);
    }
    *sg = {};
}

static bool static_graph_alloc(StaticGraph *        sg,
                               sn_backend_t       backend,
                               sn_backend_sched_t sched,
                               struct sn_cgraph * gf) {
    if (static_graph_backend_supports(backend, gf)) {
        sg->galloc = sn_gallocr_new(sn_backend_get_default_buffer_type(backend));
        if (sg->galloc && sn_gallocr_alloc_graph(sg->galloc, gf)) {
            sg->direct = true;
            return true;
        }
        if (sg->galloc) {
            sn_gallocr_free(sg->galloc);
            sg->galloc = nullptr;
        }
    }
    sn_backend_sched_reset(sched);
    if (!sn_backend_sched_alloc_graph(sched, gf)) {
        return false;
    }
    sg->sched_allocated = true;
    return true;
}

static enum sn_status static_graph_compute(const StaticGraph *  sg,
                                             sn_backend_t       backend,
                                             sn_backend_sched_t sched,
                                             struct sn_cgraph * gf) {
    return sg->direct ? sn_backend_graph_compute(backend, gf) : sn_backend_sched_graph_compute(sched, gf);
}
