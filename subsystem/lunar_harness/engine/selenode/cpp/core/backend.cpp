// 推理后端探测：CUDA → Vulkan → CPU。
//
// ggml 同时注册了 CUDA 与 Vulkan 两个 GPU 后端，但模型只能落在其中一个上：
// 跨后端切层会按显存重复分配，且不同后端对算子的支持并不一致。这里在进程启动时
// 枚举设备并各自尝试创建一次后端实例，确定唯一可用后端；模型装载只使用该后端的设备。
#include "selenode_internal.h"

#include <algorithm>
#include <cctype>
#include <cstdio>
#include <string>
#include <vector>

namespace ht {
namespace {

std::mutex  g_plan_mu;
BackendPlan g_plan;
bool        g_plan_ready = false;

std::string lower_copy(std::string s) {
    std::transform(s.begin(), s.end(), s.begin(),
                   [](unsigned char c) { return static_cast<char>(std::tolower(c)); });
    return s;
}

bool dev_belongs_to(ggml_backend_dev_t dev, const char * api) {
    ggml_backend_reg_t reg = ggml_backend_dev_backend_reg(dev);
    if (reg == nullptr) {
        return false;
    }
    const char * name = ggml_backend_reg_name(reg);
    return name != nullptr && lower_copy(name) == lower_copy(api);
}

// 同一后端内优先离散 GPU；只有没有独显时才用集成显卡（与 llama.cpp 默认选择一致）。
std::vector<ggml_backend_dev_t> collect_devices(const char * api) {
    std::vector<ggml_backend_dev_t> gpu;
    std::vector<ggml_backend_dev_t> igpu;
    const size_t n = ggml_backend_dev_count();
    for (size_t i = 0; i < n; ++i) {
        ggml_backend_dev_t dev = ggml_backend_dev_get(i);
        if (!dev_belongs_to(dev, api)) {
            continue;
        }
        switch (ggml_backend_dev_type(dev)) {
            case GGML_BACKEND_DEVICE_TYPE_GPU:  gpu.push_back(dev);  break;
            case GGML_BACKEND_DEVICE_TYPE_IGPU: igpu.push_back(dev); break;
            default: break;
        }
    }
    return gpu.empty() ? igpu : gpu;
}

// 设备注册成功不代表可用（例如驱动缺失、后端初始化失败）：
// 真正创建一次后端实例，失败即判定该 API 不可用。
bool devices_usable(const std::vector<ggml_backend_dev_t> & devs) {
    if (devs.empty()) {
        return false;
    }
    ggml_backend_t be = ggml_backend_dev_init(devs.front(), nullptr);
    if (be == nullptr) {
        return false;
    }
    ggml_backend_free(be);
    return true;
}

std::string first_device_label(const std::vector<ggml_backend_dev_t> & devs) {
    if (devs.empty()) {
        return std::string();
    }
    ggml_backend_dev_props props{};
    ggml_backend_dev_get_props(devs.front(), &props);
    std::string label = ggml_backend_dev_name(devs.front());
    if (props.description != nullptr && props.description[0] != '\0') {
        label += " / ";
        label += props.description;
    }
    if (props.memory_free > 0) {
        label += "（空闲 " + std::to_string(props.memory_free / 1024 / 1024) + " MiB）";
    }
    return label;
}

nlohmann::json devices_json(const std::vector<ggml_backend_dev_t> & devs, bool available) {
    nlohmann::json out;
    out["available"] = available;
    out["count"]     = devs.size();
    out["devices"]   = nlohmann::json::array();
    for (ggml_backend_dev_t dev : devs) {
        ggml_backend_dev_props props{};
        ggml_backend_dev_get_props(dev, &props);
        nlohmann::json d;
        d["name"]        = ggml_backend_dev_name(dev);
        d["description"] = props.description ? props.description : "";
        d["memory_free_mib"] = props.memory_free / 1024 / 1024;
        d["memory_total_mib"] = props.memory_total / 1024 / 1024;
        out["devices"].push_back(std::move(d));
    }
    return out;
}

void build_plan() {
    g_plan = BackendPlan{};

    g_plan.cuda_devices   = collect_devices("CUDA");
    g_plan.vulkan_devices = collect_devices("Vulkan");
    g_plan.cuda_available   = devices_usable(g_plan.cuda_devices);
    g_plan.vulkan_available = devices_usable(g_plan.vulkan_devices);
    g_plan.cpu = ggml_backend_dev_by_type(GGML_BACKEND_DEVICE_TYPE_CPU);

    if (g_plan.cuda_available) {
        g_plan.api      = GpuApi::Cuda;
        g_plan.selected = "cuda";
    } else if (g_plan.vulkan_available) {
        g_plan.api      = GpuApi::Vulkan;
        g_plan.selected = "vulkan";
    } else {
        g_plan.api      = GpuApi::None;
        g_plan.selected = "cpu";
    }

    const std::string cuda_label = first_device_label(g_plan.cuda_devices);
    const std::string vk_label   = first_device_label(g_plan.vulkan_devices);
    char line[1024];
    std::snprintf(line, sizeof(line),
                  "后端探测: CUDA %s（%zu 设备%s%s）；Vulkan %s（%zu 设备%s%s）；选择后端 %s\n",
                  g_plan.cuda_available ? "可用" : "不可用", g_plan.cuda_devices.size(),
                  cuda_label.empty() ? "" : "，", cuda_label.c_str(),
                  g_plan.vulkan_available ? "可用" : "不可用", g_plan.vulkan_devices.size(),
                  vk_label.empty() ? "" : "，", vk_label.c_str(),
                  g_plan.selected.c_str());
    log_message(GGML_LOG_LEVEL_INFO, "%s", line);

    if (g_plan.api == GpuApi::None) {
        log_message(GGML_LOG_LEVEL_WARN,
                    "后端探测: CUDA 与 Vulkan 均不可用，本次运行不使用 GPU 加速（CPU 推理）\n");
    }
}

} // namespace

void init_backend_plan() {
    std::lock_guard<std::mutex> lk(g_plan_mu);
    if (g_plan_ready) {
        return;
    }
    ensure_backend();
    build_plan();
    g_plan_ready = true;
}

const BackendPlan & backend_plan() {
    init_backend_plan();
    return g_plan;
}

std::string backend_plan_json() {
    const BackendPlan & plan = backend_plan();
    nlohmann::json j;
    j["selected"] = plan.selected;
    j["gpu"]      = plan.api != GpuApi::None;
    j["cuda"]     = devices_json(plan.cuda_devices, plan.cuda_available);
    j["vulkan"]   = devices_json(plan.vulkan_devices, plan.vulkan_available);
    return j.dump(2);
}

bool resolve_backend(const std::string & requested, std::string & actual, std::string & note) {
    const BackendPlan & plan = backend_plan();
    const std::string req = lower_copy(requested);
    note.clear();

    auto pick_cpu = [&]() {
        actual = "cpu";
        note   = "CUDA 与 Vulkan 均不可用，改用 CPU 推理";
        return true;
    };

    if (req == "cpu") {
        actual = "cpu";
        return true;
    }
    if (req == "auto" || req.empty()) {
        if (plan.cuda_available) {
            actual = "cuda";
        } else if (plan.vulkan_available) {
            actual = "vulkan";
            note   = "CUDA 不可用，自动改用 Vulkan";
        } else {
            return pick_cpu();
        }
        return true;
    }
    if (req == "cuda") {
        if (plan.cuda_available) {
            actual = "cuda";
        } else if (plan.vulkan_available) {
            actual = "vulkan";
            note   = "CUDA 不可用，回退 Vulkan";
        } else {
            return pick_cpu();
        }
        return true;
    }
    if (req == "vulkan") {
        if (plan.vulkan_available) {
            actual = "vulkan";
        } else if (plan.cuda_available) {
            actual = "cuda";
            note   = "Vulkan 不可用，回退 CUDA";
        } else {
            return pick_cpu();
        }
        return true;
    }

    set_error("未知 backend: %s", requested.c_str());
    return false;
}

} // namespace ht
