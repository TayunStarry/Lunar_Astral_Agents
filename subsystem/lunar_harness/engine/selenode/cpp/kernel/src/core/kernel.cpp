#include "impl.h"

#include <cstdlib>
#include <exception>
#include <unordered_map>
#include <unordered_set>
#include <utility>
#include <vector>

#include "selenode_graph_tools.h"

static std::terminate_handler previous_terminate_handler;

SN_NORETURN static void sn_uncaught_exception() {
    sn_print_backtrace();
    if (previous_terminate_handler) {
        previous_terminate_handler();
    }
    abort(); // unreachable unless previous_terminate_handler was nullptr
}

static bool sn_uncaught_exception_init = []{
    const char * SN_NO_BACKTRACE = getenv("SN_NO_BACKTRACE");
    if (SN_NO_BACKTRACE) {
        return false;
    }
    const auto prev{std::get_terminate()};
    SN_ASSERT(prev != sn_uncaught_exception);
    previous_terminate_handler = prev;
    std::set_terminate(sn_uncaught_exception);
    return true;
}();

// ---------------------------------------------------------------- 图内省工具

extern "C" {

int sn_graph_n_leafs(struct sn_cgraph * cgraph) {
    return cgraph->n_leafs;
}

struct sn_tensor * sn_graph_leaf(struct sn_cgraph * cgraph, int i) {
    if (i < 0) {
        i += cgraph->n_leafs;
    }
    SN_ASSERT(i >= 0 && i < cgraph->n_leafs);
    return cgraph->leafs[i];
}

void sn_graph_add_leaf(struct sn_cgraph * cgraph, struct sn_tensor * tensor) {
    SN_ASSERT(tensor != nullptr && cgraph->n_leafs < cgraph->size);
    cgraph->leafs[cgraph->n_leafs++] = tensor;
}

int32_t sn_graph_use_count(const struct sn_cgraph * cgraph, const struct sn_tensor * tensor) {
    if (cgraph == nullptr || tensor == nullptr || cgraph->visited_hash_set.size == 0) {
        return 0;
    }
    const size_t index = sn_hash_find(&cgraph->visited_hash_set, tensor);
    return index != SN_HASHSET_FULL && sn_bitset_get(cgraph->visited_hash_set.used, index)
               ? cgraph->use_counts[index]
               : 0;
}

bool sn_graph_cpy_mapped(const struct sn_cgraph * src,
                         struct sn_cgraph * dst,
                         sn_graph_tensor_map_fn map,
                         void * user_data) {
    if (src == nullptr || dst == nullptr || src == dst || map == nullptr || dst->grads != nullptr ||
        dst->grad_accs != nullptr || src->n_nodes > dst->size || src->n_leafs > dst->size) {
        return false;
    }
    std::unordered_map<const sn_tensor *, sn_tensor *> mapping;
    std::unordered_set<sn_tensor *> mapped;
    std::vector<const sn_tensor *> sources;
    bool valid = true;
    auto remap = [&](const sn_tensor * source) -> sn_tensor * {
        const auto found = mapping.find(source);
        if (found != mapping.end()) {
            return found->second;
        }
        auto * tensor = map(source, user_data);
        if (tensor != nullptr && !mapped.insert(tensor).second) {
            valid = false;
        }
        mapping.emplace(source, tensor);
        sources.push_back(source);
        return tensor;
    };
    std::vector<sn_tensor *> nodes(static_cast<size_t>(src->n_nodes));
    std::vector<sn_tensor *> leafs(static_cast<size_t>(src->n_leafs));
    for (int i = 0; i < src->n_nodes; ++i) {
        nodes[static_cast<size_t>(i)] = remap(src->nodes[i]);
        if (nodes[static_cast<size_t>(i)] == nullptr || !valid) {
            return false;
        }
    }
    for (int i = 0; i < src->n_leafs; ++i) {
        leafs[static_cast<size_t>(i)] = remap(src->leafs[i]);
        if (leafs[static_cast<size_t>(i)] == nullptr || !valid) {
            return false;
        }
    }
    std::vector<std::pair<sn_tensor *, int32_t>> counts;
    for (size_t i = 0; i < sources.size(); ++i) {
        const auto * source = sources[i];
        if (source->view_src != nullptr) {
            remap(source->view_src);
        }
        for (const auto * input : source->src) {
            if (input != nullptr) {
                remap(input);
            }
        }
        if (!valid) {
            return false;
        }
        auto * tensor = mapping.at(source);
        if (tensor == nullptr || src->visited_hash_set.size == 0) {
            continue;
        }
        const size_t index = sn_hash_find(&src->visited_hash_set, source);
        if (index == SN_HASHSET_FULL || !sn_bitset_get(src->visited_hash_set.used, index)) {
            continue;
        }
        if (counts.size() >= dst->visited_hash_set.size) {
            return false;
        }
        counts.emplace_back(tensor, src->use_counts[index]);
    }
    sn_graph_clear(dst);
    dst->order = src->order;
    dst->uid   = 0;
    for (auto * tensor : nodes) {
        sn_graph_add_node(dst, tensor);
    }
    for (auto * tensor : leafs) {
        sn_graph_add_leaf(dst, tensor);
    }
    for (const auto & entry : counts) {
        const size_t index     = sn_hash_find_or_insert(&dst->visited_hash_set, entry.first);
        dst->use_counts[index] = entry.second;
    }
    return true;
}

bool sn_graph_cpy_use_counts(const struct sn_cgraph * src, struct sn_cgraph * dst) {
    if (src == nullptr || dst == nullptr || src->visited_hash_set.size == 0 ||
        dst->visited_hash_set.size == 0) {
        return false;
    }
    std::unordered_set<sn_tensor *> represented;
    for (int i = 0; i < dst->n_nodes; ++i) {
        represented.insert(dst->nodes[i]);
    }
    for (int i = 0; i < dst->n_leafs; ++i) {
        represented.insert(dst->leafs[i]);
    }
    size_t occupied = 0;
    for (size_t i = 0; i < dst->visited_hash_set.size; ++i) {
        occupied += sn_bitset_get(dst->visited_hash_set.used, i);
    }
    std::vector<std::pair<sn_tensor *, int32_t>> counts;
    for (auto * tensor : represented) {
        if (tensor == nullptr) {
            return false;
        }
        const size_t source_index = sn_hash_find(&src->visited_hash_set, tensor);
        if (source_index == SN_HASHSET_FULL ||
            !sn_bitset_get(src->visited_hash_set.used, source_index)) {
            continue;
        }
        const size_t index = sn_hash_find(&dst->visited_hash_set, tensor);
        if (index == SN_HASHSET_FULL || !sn_bitset_get(dst->visited_hash_set.used, index)) {
            if (++occupied > dst->visited_hash_set.size) {
                return false;
            }
        }
        counts.emplace_back(tensor, src->use_counts[source_index]);
    }
    for (const auto & entry : counts) {
        const size_t index     = sn_hash_find_or_insert(&dst->visited_hash_set, entry.first);
        dst->use_counts[index] = entry.second;
    }
    return true;
}

} // extern "C"

