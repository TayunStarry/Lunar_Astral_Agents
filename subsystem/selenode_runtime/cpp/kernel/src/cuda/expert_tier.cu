#include "selenode_expert_tier.h"
#include "backend_impl.h"

#include <cuda_runtime.h>

#include <algorithm>
#include <cstring>
#include <fstream>
#include <utility>
#include <vector>

namespace {

constexpr size_t kExpertAlignment = 256;

struct ExpertKey {
    int layer = 0;
    int expert = 0;
};

struct Projection {
    sn_tensor * tensor = nullptr;
    size_t expert_bytes = 0;
};

struct LayerExperts {
    int n_experts = 0;
    std::vector<Projection> projections;
};

static const char * expert_host_name(sn_backend_buffer_type_t) {
    return "CUDA_ExpertHost";
}

static void expert_host_free(sn_backend_buffer_t buffer) {
    cudaFreeHost(buffer->context);
}

static sn_backend_buffer_t expert_host_alloc(sn_backend_buffer_type_t buft, size_t size) {
    void * ptr = nullptr;
    const cudaError_t rc = cudaHostAlloc(&ptr, size, cudaHostAllocPortable | cudaHostAllocMapped);
    if (rc != cudaSuccess) {
        (void) cudaGetLastError();
        return nullptr;
    }
    sn_backend_buffer_t buffer = sn_backend_cpu_buffer_from_ptr(ptr, size);
    if (buffer == nullptr) {
        cudaFreeHost(ptr);
        return nullptr;
    }
    buffer->buft = buft;
    buffer->context = ptr;
    buffer->iface.free_buffer = expert_host_free;
    return buffer;
}

static bool expert_host_is_host(sn_backend_buffer_type_t) {
    return true;
}

} // namespace

struct sn_expert_tier {
    int device = 0;
    int expert_cache = -1;
    int profile_slots = -1;
    int profile_layers = 0;
    int n_layers = 0;
    int n_experts = 0;
    std::vector<LayerExperts> layers;
    std::vector<ExpertKey> order;
    bool profile_loaded = false;

    void * vram_arena = nullptr;
    size_t vram_bytes = 0;
    size_t host_bytes = 0;
    size_t vram_budget = 0;
    int vram_experts = 0;
    int host_experts = 0;

    struct Table {
        void * device = nullptr;
    };
    std::vector<Table> tables;

    // 均匀槽位布局：同一模型里每个 pair 的字节数相同，槽位可以直接互换，
    // 于是重排热集时只需拷动变化的那几对，不用整池重建。
    bool uniform = false;
    size_t slot_bytes = 0;
    int n_slots = 0;
    std::vector<std::vector<size_t>> proj_off;   // [layer][projection] 槽内偏移
    std::vector<int32_t> slot_of;                // pair -> slot（-1 表示冷）
    std::vector<int32_t> pair_of_slot;           // slot -> pair
};

extern "C" {

static void release_device_resources(struct sn_expert_tier * tier);

sn_backend_buffer_type_t sn_cuda_expert_host_buffer_type(void) {
    static sn_backend_buffer_type type = [] {
        sn_backend_buffer_type value{};
        value.iface.get_name = expert_host_name;
        value.iface.alloc_buffer = expert_host_alloc;
        value.iface.get_alignment = sn_backend_cpu_buffer_type()->iface.get_alignment;
        value.iface.get_max_size = nullptr;
        value.iface.get_alloc_size = sn_backend_cpu_buffer_type()->iface.get_alloc_size;
        value.iface.is_host = expert_host_is_host;
        return value;
    }();
    return &type;
}

struct sn_expert_tier * sn_expert_tier_init(int device, int expert_cache) {
    auto * tier = new sn_expert_tier();
    tier->device = device;
    tier->expert_cache = expert_cache;
    return tier;
}

void sn_expert_tier_free(struct sn_expert_tier * tier) {
    if (tier == nullptr) {
        return;
    }
    cudaSetDevice(tier->device);
    release_device_resources(tier);
    delete tier;
}

bool sn_expert_tier_load_profile(struct sn_expert_tier * tier, const char * path,
                                 int n_layers, int n_experts) {
    if (tier == nullptr || path == nullptr || n_layers <= 0 || n_experts <= 0) {
        return false;
    }

    std::ifstream in(path, std::ios::binary);
    if (!in) {
        return false;
    }

    char magic[4] = {};
    uint32_t header[5] = {};
    in.read(magic, sizeof(magic));
    in.read(reinterpret_cast<char *>(header), sizeof(header));
    if (!in || std::memcmp(magic, "STRP", 4) != 0) {
        return false;
    }
    constexpr uint32_t kVersion = 1;
    if (header[0] != kVersion || header[1] != static_cast<uint32_t>(n_layers) ||
        header[2] != static_cast<uint32_t>(n_experts)) {
        return false;
    }

    const uint32_t slots = header[3];
    const uint32_t count = header[4];
    if (count > slots) {
        return false;
    }

    std::vector<ExpertKey> ranked;
    ranked.reserve(count);
    std::vector<bool> seen(static_cast<size_t>(n_layers) * n_experts, false);
    for (uint32_t i = 0; i < count; ++i) {
        uint16_t pair[2] = {};
        in.read(reinterpret_cast<char *>(pair), sizeof(pair));
        if (!in) {
            return false;
        }
        const int layer = pair[0];
        const int expert = pair[1];
        if (layer >= n_layers || expert >= n_experts) {
            return false;
        }
        const size_t index = static_cast<size_t>(layer) * n_experts + expert;
        if (seen[index]) {
            return false;
        }
        seen[index] = true;
        ranked.push_back({layer, expert});
    }

    tier->profile_layers = n_layers;
    tier->n_layers = n_layers;
    tier->n_experts = n_experts;
    tier->profile_slots = static_cast<int>(slots);
    tier->order = std::move(ranked);
    tier->profile_loaded = true;
    return true;
}

bool sn_expert_tier_register(struct sn_expert_tier * tier, int layer, sn_tensor * tensor) {
    if (tier == nullptr || tensor == nullptr || tensor->data == nullptr || layer < 0 ||
        tensor->ne[2] <= 0 || tensor->nb[2] == 0) {
        return false;
    }

    if (static_cast<int>(tier->layers.size()) <= layer) {
        tier->layers.resize(layer + 1);
    }
    LayerExperts & layer_state = tier->layers[layer];
    const int n_experts = static_cast<int>(tensor->ne[2]);
    if (layer_state.n_experts == 0) {
        layer_state.n_experts = n_experts;
    } else if (layer_state.n_experts != n_experts) {
        return false;
    }

    const size_t expert_bytes = tensor->nb[2];
    if (sn_nbytes(tensor) > expert_bytes * static_cast<size_t>(n_experts)) {
        return false;
    }

    layer_state.projections.push_back({tensor, expert_bytes});
    return true;
}

static void release_device_resources(struct sn_expert_tier * tier) {
    cudaSetDevice(tier->device);
    for (auto & table : tier->tables) {
        if (table.device != nullptr) {
            cudaFree(table.device);
        }
    }
    tier->tables.clear();
    if (tier->vram_arena != nullptr) {
        cudaFree(tier->vram_arena);
        tier->vram_arena = nullptr;
    }
    tier->vram_bytes = 0;
    tier->vram_experts = 0;
    tier->host_experts = 0;
    tier->host_bytes = 0;
    tier->uniform = false;
    tier->slot_bytes = 0;
    tier->n_slots = 0;
    tier->proj_off.clear();
    tier->slot_of.clear();
    tier->pair_of_slot.clear();
    // 表已经释放：先把张量上的指针清掉，避免内核读到悬空表。
    for (auto & layer : tier->layers) {
        for (auto & projection : layer.projections) {
            projection.tensor->expert_table = nullptr;
        }
    }
}

// 按 tier->order 选出驻留显存的 pair：分配 arena、把热专家从 mapped-host 主拷贝复制进来，
// 再为每个张量建立设备指针表（热→arena 槽位，冷→mapped-host 设备指针）。
static bool load_hot_set(struct sn_expert_tier * tier) {
    const int managed_layers = static_cast<int>(tier->layers.size());
    const size_t pair_count = static_cast<size_t>(managed_layers) * tier->n_experts;
    std::vector<size_t> pair_bytes(pair_count, 0);
    for (int layer = 0; layer < managed_layers; ++layer) {
        const LayerExperts & layer_state = tier->layers[layer];
        if (layer_state.n_experts != tier->n_experts || layer_state.projections.empty()) {
            return false;
        }
        for (const Projection & projection : layer_state.projections) {
            if (projection.tensor->ne[2] != tier->n_experts) {
                return false;
            }
            for (int expert = 0; expert < tier->n_experts; ++expert) {
                pair_bytes[static_cast<size_t>(layer) * tier->n_experts + expert] +=
                    SN_PAD(projection.expert_bytes, kExpertAlignment);
            }
        }
    }

    if (!tier->profile_loaded) {
        tier->order.clear();
        tier->order.reserve(pair_count);
        for (int layer = 0; layer < managed_layers; ++layer) {
            for (int expert = 0; expert < tier->n_experts; ++expert) {
                tier->order.push_back({layer, expert});
            }
        }
    }

    int slot_limit = tier->expert_cache;
    if (slot_limit < 0) {
        slot_limit = tier->profile_slots > 0 ? tier->profile_slots : -1;
    }

    std::vector<bool> hot(pair_count, false);
    size_t used = 0;
    int selected = 0;
    for (const ExpertKey & key : tier->order) {
        if (slot_limit >= 0 && selected >= slot_limit) {
            break;
        }
        if (key.layer < 0 || key.layer >= tier->n_layers ||
            key.expert < 0 || key.expert >= tier->n_experts) {
            return false;
        }
        if (key.layer >= managed_layers) {
            continue;
        }
        const size_t index = static_cast<size_t>(key.layer) * tier->n_experts + key.expert;
        if (hot[index]) {
            continue;
        }
        const size_t bytes = pair_bytes[index];
        if (used + bytes > tier->vram_budget) {
            break;
        }
        hot[index] = true;
        used += bytes;
        ++selected;
    }

    tier->vram_bytes = used;
    tier->vram_experts = selected;
    tier->host_experts = static_cast<int>(pair_count) - selected;

    cudaSetDevice(tier->device);
    if (used > 0 && cudaMalloc(&tier->vram_arena, used) != cudaSuccess) {
        (void) cudaGetLastError();
        return false;
    }

    std::vector<size_t> vram_offsets(pair_count, 0);
    bool uniform = selected > 0;
    for (size_t index = 1; index < pair_count; ++index) {
        if (pair_bytes[index] != pair_bytes[0]) {
            uniform = false;
            break;
        }
    }
    tier->uniform = uniform;
    tier->slot_bytes = uniform ? pair_bytes[0] : 0;
    tier->n_slots = uniform ? selected : 0;
    tier->slot_of.assign(pair_count, -1);
    tier->pair_of_slot.assign(static_cast<size_t>(std::max(selected, 0)), -1);
    tier->proj_off.assign(tier->layers.size(), {});
    for (size_t layer = 0; layer < tier->layers.size(); ++layer) {
        size_t off = 0;
        for (const Projection & projection : tier->layers[layer].projections) {
            tier->proj_off[layer].push_back(off);
            off += SN_PAD(projection.expert_bytes, kExpertAlignment);
        }
    }

    int slot_cursor = 0;
    size_t cursor = 0;
    for (size_t index = 0; index < pair_count; ++index) {
        if (hot[index]) {
            vram_offsets[index] = cursor;
            cursor += pair_bytes[index];
            if (uniform) {
                tier->slot_of[index] = slot_cursor;
                tier->pair_of_slot[static_cast<size_t>(slot_cursor)] = static_cast<int32_t>(index);
                ++slot_cursor;
            }
        }
    }

    for (int layer = 0; layer < managed_layers; ++layer) {
        for (const Projection & projection : tier->layers[layer].projections) {
            sn_tensor * tensor = projection.tensor;
            std::vector<const void *> host_ptrs(tier->n_experts, nullptr);

            for (int expert = 0; expert < tier->n_experts; ++expert) {
                const size_t index = static_cast<size_t>(layer) * tier->n_experts + expert;
                const char * host_expert = static_cast<const char *>(tensor->data) +
                                           static_cast<size_t>(expert) * projection.expert_bytes;
                if (hot[index]) {
                    char * device_expert = static_cast<char *>(tier->vram_arena) + vram_offsets[index];
                    host_ptrs[expert] = device_expert;
                    const size_t copy_bytes = std::min(
                        projection.expert_bytes,
                        sn_nbytes(tensor) - static_cast<size_t>(expert) * projection.expert_bytes);
                    if (cudaMemcpy(device_expert, host_expert, copy_bytes,
                                   cudaMemcpyHostToDevice) != cudaSuccess) {
                        return false;
                    }
                    vram_offsets[index] += SN_PAD(projection.expert_bytes, kExpertAlignment);
                } else {
                    void * device_ptr = nullptr;
                    if (cudaHostGetDevicePointer(&device_ptr, const_cast<char *>(host_expert), 0) != cudaSuccess) {
                        return false;
                    }
                    host_ptrs[expert] = device_ptr;
                }
            }

            void * device_table = nullptr;
            const size_t table_bytes = host_ptrs.size() * sizeof(void *);
            if (cudaMalloc(&device_table, table_bytes) != cudaSuccess) {
                return false;
            }
            if (cudaMemcpy(device_table, host_ptrs.data(), table_bytes,
                           cudaMemcpyHostToDevice) != cudaSuccess) {
                cudaFree(device_table);
                return false;
            }
            tensor->expert_table = device_table;
            tier->tables.push_back({device_table});
            tier->host_bytes += sn_nbytes(tensor);
        }
    }

    return true;
}

bool sn_expert_tier_finalize(struct sn_expert_tier * tier, size_t vram_budget) {
    if (tier == nullptr || tier->layers.empty()) {
        return false;
    }
    if (tier->n_experts == 0) {
        for (const LayerExperts & layer : tier->layers) {
            if (layer.n_experts > 0) {
                tier->n_experts = layer.n_experts;
                break;
            }
        }
    }
    if (tier->n_experts <= 0) {
        return false;
    }
    // profile_layers 描述完整模型；n_layers 是实际纳入 n_cpu_moe 的前缀层数。
    // 未注册层仍留在 CUDA 权重池，不参与这里的热/冷计划。
    const int managed_layers = static_cast<int>(tier->layers.size());
    if (tier->n_layers <= 0) {
        tier->n_layers = managed_layers;
    }
    tier->vram_budget = vram_budget;
    release_device_resources(tier);
    return load_hot_set(tier);
}

bool sn_expert_tier_set_order(struct sn_expert_tier * tier, const uint32_t * ranked, int n_ranked) {
    if (tier == nullptr || ranked == nullptr || n_ranked <= 0 || tier->layers.empty() ||
        tier->n_experts <= 0) {
        return false;
    }
    const int managed_layers = static_cast<int>(tier->layers.size());
    std::vector<ExpertKey> order;
    order.reserve(static_cast<size_t>(n_ranked));
    for (int i = 0; i < n_ranked; ++i) {
        const uint32_t flat = ranked[i];
        const int layer = static_cast<int>(flat / static_cast<uint32_t>(tier->n_experts));
        const int expert = static_cast<int>(flat % static_cast<uint32_t>(tier->n_experts));
        // 未纳入 tier 的层（n_cpu_moe 之外的槽位）仍然在 CUDA 权重池里，忽略即可。
        if (layer < 0 || layer >= managed_layers || expert < 0 || expert >= tier->n_experts) {
            continue;
        }
        order.push_back({layer, expert});
    }
    if (order.empty()) {
        return false;
    }
    release_device_resources(tier);
    tier->order = std::move(order);
    tier->profile_loaded = true;
    return load_hot_set(tier);
}

int sn_expert_tier_vram_experts(struct sn_expert_tier * tier) {
    return tier ? tier->vram_experts : 0;
}

int sn_expert_tier_host_experts(struct sn_expert_tier * tier) {
    return tier ? tier->host_experts : 0;
}

size_t sn_expert_tier_vram_bytes(struct sn_expert_tier * tier) {
    return tier ? tier->vram_bytes : 0;
}

size_t sn_expert_tier_host_bytes(struct sn_expert_tier * tier) {
    return tier ? tier->host_bytes : 0;
}

bool sn_expert_tier_rerank(struct sn_expert_tier * tier, const uint32_t * ranked, int n_ranked,
                           int max_swap) {
    if (tier == nullptr || ranked == nullptr || n_ranked <= 0 || !tier->uniform ||
        tier->n_slots <= 0 || tier->vram_arena == nullptr || max_swap <= 0) {
        return false;
    }
    const int managed_layers = static_cast<int>(tier->layers.size());
    const size_t pair_count = static_cast<size_t>(managed_layers) * tier->n_experts;

    std::vector<uint8_t> want(pair_count, 0);
    std::vector<int32_t> admit;
    admit.reserve(static_cast<size_t>(tier->n_slots));
    for (int i = 0; i < n_ranked && static_cast<int>(admit.size()) < tier->n_slots; ++i) {
        const uint32_t flat = ranked[i];
        const int layer = static_cast<int>(flat / static_cast<uint32_t>(tier->n_experts));
        const int expert = static_cast<int>(flat % static_cast<uint32_t>(tier->n_experts));
        if (layer < 0 || layer >= managed_layers || expert < 0 || expert >= tier->n_experts) {
            continue;
        }
        const size_t index = static_cast<size_t>(layer) * tier->n_experts + expert;
        if (want[index]) {
            continue;
        }
        want[index] = 1;
        if (tier->slot_of[index] < 0) {
            admit.push_back(static_cast<int32_t>(index));
        }
    }

    std::vector<int32_t> evict;
    evict.reserve(admit.size());
    for (int slot = 0; slot < tier->n_slots && evict.size() < admit.size(); ++slot) {
        const int32_t pair = tier->pair_of_slot[static_cast<size_t>(slot)];
        if (pair < 0 || !want[static_cast<size_t>(pair)]) {
            evict.push_back(slot);
        }
    }

    const int swaps = std::min(static_cast<int>(admit.size()),
                               std::min(static_cast<int>(evict.size()), max_swap));
    if (swaps <= 0) {
        return true;
    }

    cudaSetDevice(tier->device);
    for (int i = 0; i < swaps; ++i) {
        const int slot = evict[static_cast<size_t>(i)];
        const int32_t pair = admit[static_cast<size_t>(i)];
        const int layer = static_cast<int>(pair) / tier->n_experts;
        const int expert = static_cast<int>(pair) % tier->n_experts;
        char * slot_base = static_cast<char *>(tier->vram_arena) +
                           static_cast<size_t>(slot) * tier->slot_bytes;
        const std::vector<Projection> & projections = tier->layers[layer].projections;
        for (size_t p = 0; p < projections.size(); ++p) {
            const Projection & projection = projections[p];
            const char * host_expert = static_cast<const char *>(projection.tensor->data) +
                                       static_cast<size_t>(expert) * projection.expert_bytes;
            const size_t copy_bytes = std::min(
                projection.expert_bytes,
                sn_nbytes(projection.tensor) - static_cast<size_t>(expert) * projection.expert_bytes);
            char * dst = slot_base + tier->proj_off[layer][p];
            if (cudaMemcpy(dst, host_expert, copy_bytes, cudaMemcpyHostToDevice) != cudaSuccess) {
                (void) cudaGetLastError();
                return false;
            }
            void * entry = dst;
            if (projection.tensor->expert_table == nullptr ||
                cudaMemcpy(static_cast<char *>(projection.tensor->expert_table) +
                               static_cast<size_t>(expert) * sizeof(void *),
                           &entry, sizeof(void *), cudaMemcpyHostToDevice) != cudaSuccess) {
                (void) cudaGetLastError();
                return false;
            }
        }

        const int32_t old = tier->pair_of_slot[static_cast<size_t>(slot)];
        if (old >= 0) {
            const int old_layer = static_cast<int>(old) / tier->n_experts;
            const int old_expert = static_cast<int>(old) % tier->n_experts;
            const std::vector<Projection> & old_proj = tier->layers[old_layer].projections;
            for (const Projection & projection : old_proj) {
                const char * host_expert = static_cast<const char *>(projection.tensor->data) +
                                           static_cast<size_t>(old_expert) * projection.expert_bytes;
                void * dev_ptr = nullptr;
                if (cudaHostGetDevicePointer(&dev_ptr, const_cast<char *>(host_expert), 0) !=
                        cudaSuccess ||
                    cudaMemcpy(static_cast<char *>(projection.tensor->expert_table) +
                                   static_cast<size_t>(old_expert) * sizeof(void *),
                               &dev_ptr, sizeof(void *), cudaMemcpyHostToDevice) != cudaSuccess) {
                    (void) cudaGetLastError();
                    return false;
                }
            }
            tier->slot_of[static_cast<size_t>(old)] = -1;
        }
        tier->slot_of[static_cast<size_t>(pair)] = slot;
        tier->pair_of_slot[static_cast<size_t>(slot)] = pair;
    }
    return true;
}

int sn_expert_tier_hot_list(struct sn_expert_tier * tier, uint32_t * out, int cap) {
    if (tier == nullptr || out == nullptr || cap <= 0 || tier->slot_of.empty()) {
        return 0;
    }
    int n = 0;
    for (size_t pair = 0; pair < tier->slot_of.size() && n < cap; ++pair) {
        if (tier->slot_of[pair] >= 0) {
            out[n++] = static_cast<uint32_t>(pair);
        }
    }
    return n;
}
} // extern "C"
