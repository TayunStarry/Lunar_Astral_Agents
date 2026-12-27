#include "foundation/gguf_file.h"

#include <windows.h>

#include <algorithm>
#include <cstdio>
#include <cstring>
#include <malloc.h>

namespace selenode {
namespace {

// 无缓冲读要求偏移、长度、缓冲三者都按扇区对齐。固定按 4096 对齐，
// 兼容 512 / 4096 逻辑扇区的设备。
constexpr size_t kSector = 4096;
constexpr size_t kChunk = 4u << 20;

// 合并同页/相邻页后一次性下发预取，避免为同一物理页重复请求。
void prefetch_ranges(std::vector<WIN32_MEMORY_RANGE_ENTRY>& ranges) {
    if (ranges.empty()) {
        return;
    }
    using PrefetchVirtualMemoryFn =
        BOOL(WINAPI*)(HANDLE, ULONG_PTR, PWIN32_MEMORY_RANGE_ENTRY, ULONG);
    static const auto prefetch = reinterpret_cast<PrefetchVirtualMemoryFn>(
        reinterpret_cast<void*>(GetProcAddress(GetModuleHandleW(L"kernel32.dll"),
                                               "PrefetchVirtualMemory")));
    if (prefetch == nullptr) {
        return;
    }
    std::sort(ranges.begin(), ranges.end(), [](const auto& a, const auto& b) {
        return reinterpret_cast<uintptr_t>(a.VirtualAddress) <
               reinterpret_cast<uintptr_t>(b.VirtualAddress);
    });
    size_t n = 0;
    for (const auto& range : ranges) {
        if (n > 0) {
            auto& prev = ranges[n - 1];
            auto* prev_end = static_cast<uint8_t*>(prev.VirtualAddress) + prev.NumberOfBytes;
            auto* next_begin = static_cast<uint8_t*>(range.VirtualAddress);
            if (next_begin <= prev_end) {
                auto* next_end = next_begin + range.NumberOfBytes;
                if (next_end > prev_end) {
                    prev.NumberOfBytes = static_cast<SIZE_T>(next_end -
                        static_cast<uint8_t*>(prev.VirtualAddress));
                }
                continue;
            }
        }
        ranges[n++] = range;
    }
    ranges.resize(n);
    prefetch(GetCurrentProcess(), static_cast<ULONG_PTR>(ranges.size()), ranges.data(), 0);
}

std::wstring widen(const std::string& s) {
    if (s.empty()) {
        return std::wstring();
    }
    const int n = MultiByteToWideChar(CP_UTF8, 0, s.c_str(), static_cast<int>(s.size()), nullptr, 0);
    std::wstring w(static_cast<size_t>(n), L'\0');
    MultiByteToWideChar(CP_UTF8, 0, s.c_str(), static_cast<int>(s.size()), w.data(), n);
    return w;
}

// 分片文件的命名约定：名字里带 -NNNNN-of-MMMMM。按给定的分片序号换掉前一个数字。
std::string shard_path(const std::string& path, int index) {
    size_t dot = path.rfind('.');
    if (dot == std::string::npos) {
        return std::string();
    }
    const std::string stem = path.substr(0, dot);
    const size_t of = stem.rfind("-of-");
    if (of == std::string::npos) {
        return std::string();
    }
    const size_t last_dash = stem.rfind('-', of - 1);
    if (last_dash == std::string::npos) {
        return std::string();
    }
    const std::string digits = stem.substr(last_dash + 1, of - last_dash - 1);
    if (digits.empty()) {
        return std::string();
    }
    // 文件名里的编号是 1 基的（00001-of-00002），所以 0 基的分片序号要 +1。
    // 保持原来的零填充宽度，例如 00001 → 00002。
    std::string next = std::to_string(index + 1);
    while (next.size() < digits.size()) {
        next.insert(next.begin(), '0');
    }
    return stem.substr(0, last_dash + 1) + next + stem.substr(of) + path.substr(dot);
}

// 打开分片：file 是普通缓冲句柄（读元数据、兜底读尾部），nc_file 是无缓冲句柄。
// 无页缓存模式下设备不支持 FILE_FLAG_NO_BUFFERING 时留空，读路径自动回落。
bool open_handles(const std::string& path, bool no_page_cache, void** out_file, void** out_nc,
                  size_t* out_size, std::string* error) {
    const std::wstring wpath = widen(path);
    HANDLE file = CreateFileW(wpath.c_str(), GENERIC_READ, FILE_SHARE_READ, nullptr, OPEN_EXISTING,
                              FILE_ATTRIBUTE_NORMAL, nullptr);
    if (file == INVALID_HANDLE_VALUE) {
        *error = "打开模型失败: " + path;
        return false;
    }
    LARGE_INTEGER size{};
    if (!GetFileSizeEx(file, &size) || size.QuadPart <= 0) {
        CloseHandle(file);
        *error = "读取模型大小失败: " + path;
        return false;
    }
    HANDLE nc = INVALID_HANDLE_VALUE;
    if (no_page_cache) {
        nc = CreateFileW(wpath.c_str(), GENERIC_READ, FILE_SHARE_READ, nullptr, OPEN_EXISTING,
                         FILE_ATTRIBUTE_NORMAL | FILE_FLAG_NO_BUFFERING, nullptr);
    }
    *out_file = file;
    *out_nc = nc == INVALID_HANDLE_VALUE ? nullptr : nc;
    *out_size = static_cast<size_t>(size.QuadPart);
    return true;
}

gguf_context* parse_meta(const std::string& path, std::string* error) {
    const std::wstring wpath = widen(path);
    FILE* fp = _wfopen(wpath.c_str(), L"rb");
    if (fp == nullptr) {
        *error = "以文件句柄打开模型失败: " + path;
        return nullptr;
    }
    gguf_init_params params = {
        /*.no_alloc =*/true,
        /*.ctx      =*/nullptr,
    };
    gguf_context* meta = gguf_init_from_file_ptr(fp, params);
    std::fclose(fp);
    if (meta == nullptr) {
        *error = "解析 GGUF 头失败: " + path;
    }
    return meta;
}

// 定位到 offset 读满 size 字节。
bool read_at(HANDLE h, uint64_t offset, void* buf, size_t size) {
    LARGE_INTEGER pos{};
    pos.QuadPart = static_cast<LONGLONG>(offset);
    if (!SetFilePointerEx(h, pos, nullptr, FILE_BEGIN)) {
        return false;
    }
    auto* p = static_cast<uint8_t*>(buf);
    size_t done = 0;
    while (done < size) {
        const DWORD want = static_cast<DWORD>(std::min<size_t>(size - done, 1u << 20));
        DWORD got = 0;
        if (!ReadFile(h, p + done, want, &got, nullptr)) {
            return false;
        }
        if (got == 0) {
            return false;
        }
        done += got;
    }
    return true;
}

void close_shard(void*& file, void*& nc_file, void*& mapping, void*& view) {
    if (view != nullptr) {
        UnmapViewOfFile(view);
        view = nullptr;
    }
    if (mapping != nullptr) {
        CloseHandle(static_cast<HANDLE>(mapping));
        mapping = nullptr;
    }
    if (nc_file != nullptr) {
        CloseHandle(static_cast<HANDLE>(nc_file));
        nc_file = nullptr;
    }
    if (file != nullptr) {
        CloseHandle(static_cast<HANDLE>(file));
        file = nullptr;
    }
}

} // namespace

GgufFile::~GgufFile() {
    if (meta_ != nullptr) {
        gguf_free(meta_);
        meta_ = nullptr;
    }
    for (Shard& shard : shards_) {
        close_shard(shard.file, shard.nc_file, shard.mapping, shard.view);
    }
    shards_.clear();
    if (staging_ != nullptr) {
        _aligned_free(staging_);
        staging_ = nullptr;
        staging_size_ = 0;
    }
}

std::unique_ptr<GgufFile> GgufFile::open(const std::string& path, std::string* error,
                                         bool no_page_cache) {
    auto file = std::unique_ptr<GgufFile>(new GgufFile());
    file->no_page_cache_ = no_page_cache;
    if (!file->open_impl(path, error)) {
        return nullptr;
    }
    return file;
}

std::shared_ptr<GgufFile> GgufFile::open_part(const std::string& path, const std::string& part,
                                              std::string* error, bool no_page_cache) {
    auto root = std::shared_ptr<GgufFile>(new GgufFile());
    root->no_page_cache_ = no_page_cache;
    if (!root->open_impl(path, error)) {
        return nullptr;
    }
    if (part.empty()) {
        return root;
    }
    return open_part_view(root, part, error);
}

std::shared_ptr<GgufFile> GgufFile::open_part_view(std::shared_ptr<GgufFile> root,
                                                   const std::string& part,
                                                   std::string* error) {
    if (!root) {
        if (error != nullptr) {
            *error = "GGUF 根文件句柄为空";
        }
        return nullptr;
    }
    if (root->parent_) {
        return open_part_view(root->parent_, part, error);
    }
    if (part.empty()) {
        return root;
    }
    // 只接受根元数据 priori.modules 登记过的 Lunar-UniTool PR09 标准模块，避免拼错模块名时读成空视图。
    bool listed = false;
    const size_t n_modules = root->arr_n("priori.modules");
    for (size_t i = 0; i < n_modules; ++i) {
        const char* name = root->arr_str("priori.modules", i);
        if (name != nullptr && part == name) {
            listed = true;
            break;
        }
    }
    if (!listed) {
        if (error != nullptr) {
            *error = "GGUF 模块未登记: " + part;
        }
        return nullptr;
    }
    const std::string prefix = part + ".";
    if (!root->has_key((prefix + "general.architecture").c_str())) {
        if (error != nullptr) {
            *error = "GGUF 模块缺少元数据: " + part;
        }
        return nullptr;
    }
    auto view = std::shared_ptr<GgufFile>(new GgufFile());
    view->parent_ = root;
    view->view_prefix_ = prefix;
    view->no_page_cache_ = root->no_page_cache_;
    view->file_size_ = root->file_size_;
    view->data_offset_ = root->data_offset_;
    view->tensors_.reserve(root->tensors_.size());
    for (const TensorInfo& info : root->tensors_) {
        if (info.name.size() <= prefix.size() ||
            info.name.compare(0, prefix.size(), prefix) != 0) {
            continue;
        }
        TensorInfo local = info;
        local.name = info.name.substr(prefix.size());
        if (view->index_.emplace(local.name, view->tensors_.size()).second) {
            view->tensors_.push_back(std::move(local));
        }
    }
    return view;
}

bool GgufFile::open_shard(const std::string& path, int shard_index, std::string* error) {
    Shard shard;
    if (!open_handles(path, no_page_cache_, &shard.file, &shard.nc_file, &shard.size, error)) {
        return false;
    }
    gguf_context* meta = parse_meta(path, error);
    if (meta == nullptr) {
        close_shard(shard.file, shard.nc_file, shard.mapping, shard.view);
        return false;
    }
    if (!no_page_cache_) {
        HANDLE mapping = CreateFileMappingW(static_cast<HANDLE>(shard.file), nullptr, PAGE_READONLY,
                                            0, 0, nullptr);
        if (mapping == nullptr) {
            gguf_free(meta);
            close_shard(shard.file, shard.nc_file, shard.mapping, shard.view);
            *error = "创建模型内存映射失败: " + path;
            return false;
        }
        void* view = MapViewOfFile(mapping, FILE_MAP_READ, 0, 0, 0);
        if (view == nullptr) {
            CloseHandle(mapping);
            gguf_free(meta);
            close_shard(shard.file, shard.nc_file, shard.mapping, shard.view);
            *error = "映射模型失败: " + path;
            return false;
        }
        shard.mapping = mapping;
        shard.view = view;
    }
    shard.data_offset = gguf_get_data_offset(meta);
    shards_.push_back(shard);

    if (shard_index == 0) {
        file_size_ = shard.size;
        data_offset_ = shard.data_offset;
        meta_ = meta;
    }

    const int64_t count = gguf_get_n_tensors(meta);
    tensors_.reserve(tensors_.size() + static_cast<size_t>(count));
    for (int64_t i = 0; i < count; ++i) {
        TensorInfo info;
        const char* name = gguf_get_tensor_name(meta, i);
        info.name = name != nullptr ? name : "";
        info.type = gguf_get_tensor_type(meta, i);
        const int64_t* ne = gguf_get_tensor_ne(meta, i);
        std::memcpy(info.ne, ne, sizeof(info.ne));
        info.n_dims = SN_MAX_DIMS;
        while (info.n_dims > 1 && info.ne[info.n_dims - 1] == 1) {
            --info.n_dims;
        }
        info.offset = gguf_get_tensor_offset(meta, i);
        info.size = gguf_get_tensor_size(meta, i);
        info.shard = shard_index;
        // 分片之间不会重名；真重名时保留先出现的那一份。
        if (index_.emplace(info.name, tensors_.size()).second) {
            tensors_.push_back(std::move(info));
        }
    }
    // 第 0 片要留作元数据来源，其余分片只需要释放解析结果：读句柄由 shards_ 持有，
    // 分片里的张量数据（例如 PLE 表）随时可能被按行读取。
    if (shard_index != 0 && meta != nullptr) {
        gguf_free(meta);
    }
    return true;
}

bool GgufFile::open_impl(const std::string& path, std::string* error) {
    if (!open_shard(path, 0, error)) {
        return false;
    }
    const uint32_t total = kv_u32("split.count", 1);
    for (uint32_t i = 1; i < total; ++i) {
        const std::string sibling = shard_path(path, static_cast<int>(i));
        if (sibling.empty()) {
            *error = "模型声明了 " + std::to_string(total) + " 个分片，但文件名里没有分片编号: " + path;
            return false;
        }
        if (!open_shard(sibling, static_cast<int>(i), error)) {
            return false;
        }
    }
    return true;
}

bool GgufFile::attach_source(const std::string& path, std::string* error) {
    if (path.empty()) {
        return true;
    }
    // 追加文件与分片走同一套路由：张量表里记住它来自哪个文件，数据按张量取。
    return open_shard(path, static_cast<int>(shards_.size()), error);
}

std::string GgufFile::scoped_key(const char* key) const {
    return parent_ ? view_prefix_ + key : std::string(key);
}

bool GgufFile::has_key(const char* key) const {
    if (parent_) return parent_->has_key(scoped_key(key).c_str());
    return gguf_find_key(meta_, key) >= 0;
}

uint32_t GgufFile::kv_u32(const char* key, uint32_t fallback) const {
    if (parent_) return parent_->kv_u32(scoped_key(key).c_str(), fallback);
    const int64_t id = gguf_find_key(meta_, key);
    if (id < 0) {
        return fallback;
    }
    // split.count / split.no 这类键常写成 uint16，标量宽度要按实际类型取。
    switch (gguf_get_kv_type(meta_, id)) {
        case GGUF_TYPE_UINT8:  return gguf_get_val_u8(meta_, id);
        case GGUF_TYPE_INT8:   return static_cast<uint32_t>(gguf_get_val_i8(meta_, id));
        case GGUF_TYPE_UINT16: return gguf_get_val_u16(meta_, id);
        case GGUF_TYPE_INT16:  return static_cast<uint32_t>(gguf_get_val_i16(meta_, id));
        case GGUF_TYPE_UINT32: return gguf_get_val_u32(meta_, id);
        case GGUF_TYPE_INT32:  return static_cast<uint32_t>(gguf_get_val_i32(meta_, id));
        case GGUF_TYPE_UINT64: return static_cast<uint32_t>(gguf_get_val_u64(meta_, id));
        case GGUF_TYPE_INT64:  return static_cast<uint32_t>(gguf_get_val_i64(meta_, id));
        default:               return fallback;
    }
}

bool GgufFile::kv_bool(const char* key, bool fallback) const {
    if (parent_) return parent_->kv_bool(scoped_key(key).c_str(), fallback);
    const int64_t id = gguf_find_key(meta_, key);
    if (id < 0) {
        return fallback;
    }
    switch (gguf_get_kv_type(meta_, id)) {
        case GGUF_TYPE_BOOL:   return gguf_get_val_bool(meta_, id);
        case GGUF_TYPE_UINT32: return gguf_get_val_u32(meta_, id) != 0;
        case GGUF_TYPE_INT32:  return gguf_get_val_i32(meta_, id) != 0;
        default:               return fallback;
    }
}

float GgufFile::kv_f32(const char* key, float fallback) const {
    if (parent_) return parent_->kv_f32(scoped_key(key).c_str(), fallback);
    const int64_t id = gguf_find_key(meta_, key);
    if (id < 0) {
        return fallback;
    }
    switch (gguf_get_kv_type(meta_, id)) {
        case GGUF_TYPE_FLOAT32: return gguf_get_val_f32(meta_, id);
        case GGUF_TYPE_FLOAT64: return static_cast<float>(gguf_get_val_f64(meta_, id));
        default:                return fallback;
    }
}

std::string GgufFile::kv_str(const char* key, const std::string& fallback) const {
    if (parent_) return parent_->kv_str(scoped_key(key).c_str(), fallback);
    const int64_t id = gguf_find_key(meta_, key);
    if (id < 0 || gguf_get_kv_type(meta_, id) != GGUF_TYPE_STRING) {
        return fallback;
    }
    const char* s = gguf_get_val_str(meta_, id);
    return s != nullptr ? s : fallback;
}

size_t GgufFile::arr_n(const char* key) const {
    if (parent_) return parent_->arr_n(scoped_key(key).c_str());
    const int64_t id = gguf_find_key(meta_, key);
    return id < 0 ? 0 : gguf_get_arr_n(meta_, id);
}

gguf_type GgufFile::arr_type(const char* key) const {
    if (parent_) return parent_->arr_type(scoped_key(key).c_str());
    const int64_t id = gguf_find_key(meta_, key);
    return id < 0 ? GGUF_TYPE_COUNT : gguf_get_arr_type(meta_, id);
}

gguf_type GgufFile::kv_type(const char* key) const {
    if (parent_) return parent_->kv_type(scoped_key(key).c_str());
    const int64_t id = gguf_find_key(meta_, key);
    return id < 0 ? GGUF_TYPE_COUNT : gguf_get_kv_type(meta_, id);
}

const void* GgufFile::arr_data(const char* key) const {
    if (parent_) return parent_->arr_data(scoped_key(key).c_str());
    const int64_t id = gguf_find_key(meta_, key);
    return id < 0 ? nullptr : gguf_get_arr_data(meta_, id);
}

const char* GgufFile::arr_str(const char* key, size_t index) const {
    if (parent_) return parent_->arr_str(scoped_key(key).c_str(), index);
    const int64_t id = gguf_find_key(meta_, key);
    return id < 0 ? nullptr : gguf_get_arr_str(meta_, id, index);
}

const GgufFile::TensorInfo* GgufFile::find_tensor(const std::string& name) const {
    const auto it = index_.find(name);
    return it == index_.end() ? nullptr : &tensors_[it->second];
}

const void* GgufFile::tensor_data(const TensorInfo& info) const {
    if (parent_) {
        return parent_->tensor_data(info);
    }
    if (no_page_cache_) {
        return nullptr;
    }
    return mapped_tensor_data(info);
}

const void* GgufFile::mapped_tensor_data(const TensorInfo& info) const {
    if (parent_) {
        return parent_->mapped_tensor_data(info);
    }
    if (info.shard < 0 || static_cast<size_t>(info.shard) >= shards_.size()) {
        return nullptr;
    }
    const Shard& shard = shards_[static_cast<size_t>(info.shard)];
    if (shard.view == nullptr) {
        return nullptr;
    }
    return static_cast<const uint8_t*>(shard.view) + shard.data_offset + info.offset;
}

const void* GgufFile::map_tensor_data(const TensorInfo& info) {
    if (parent_) {
        return parent_->map_tensor_data(info);
    }
    if (info.shard < 0 || static_cast<size_t>(info.shard) >= shards_.size()) {
        return nullptr;
    }
    Shard& shard = shards_[static_cast<size_t>(info.shard)];
    if (shard.view == nullptr && shard.file != nullptr) {
        HANDLE mapping = CreateFileMappingW(static_cast<HANDLE>(shard.file), nullptr, PAGE_READONLY,
                                            0, 0, nullptr);
        if (mapping != nullptr) {
            void* view = MapViewOfFile(mapping, FILE_MAP_READ, 0, 0, 0);
            if (view == nullptr) {
                CloseHandle(mapping);
            } else {
                shard.mapping = mapping;
                shard.view = view;
            }
        }
    }
    return mapped_tensor_data(info);
}

void GgufFile::prefetch_tensor_rows(const TensorInfo& info, const int64_t* rows,
                                    size_t row_count, size_t row_bytes) const {
    if (parent_) {
        parent_->prefetch_tensor_rows(info, rows, row_count, row_bytes);
        return;
    }
    const auto* base = static_cast<const uint8_t*>(mapped_tensor_data(info));
    if (base == nullptr || rows == nullptr || row_count == 0 || row_bytes == 0) {
        return;
    }

    SYSTEM_INFO sys_info{};
    GetSystemInfo(&sys_info);
    const size_t page = sys_info.dwPageSize > 0 ? sys_info.dwPageSize : 4096;
    std::vector<WIN32_MEMORY_RANGE_ENTRY> ranges;
    ranges.reserve(row_count);
    for (size_t i = 0; i < row_count; ++i) {
        const uint8_t* addr = base + static_cast<size_t>(rows[i]) * row_bytes;
        auto* begin = reinterpret_cast<void*>(
            reinterpret_cast<uintptr_t>(addr) & ~static_cast<uintptr_t>(page - 1));
        auto* end = reinterpret_cast<void*>(
            (reinterpret_cast<uintptr_t>(addr) + row_bytes + page - 1) &
            ~static_cast<uintptr_t>(page - 1));
        ranges.push_back({begin, static_cast<SIZE_T>(reinterpret_cast<uintptr_t>(end) -
                                                     reinterpret_cast<uintptr_t>(begin))});
    }
    prefetch_ranges(ranges);
}

void GgufFile::prefetch_tensors(const std::vector<const TensorInfo*>& tensors) const {
    if (parent_) {
        parent_->prefetch_tensors(tensors);
        return;
    }
    if (tensors.empty()) {
        return;
    }
    SYSTEM_INFO sys_info{};
    GetSystemInfo(&sys_info);
    const size_t page = sys_info.dwPageSize > 0 ? sys_info.dwPageSize : 4096;
    std::vector<WIN32_MEMORY_RANGE_ENTRY> ranges;
    ranges.reserve(tensors.size());
    for (const TensorInfo* info : tensors) {
        if (info == nullptr || info->size == 0) {
            continue;
        }
        const auto* addr = static_cast<const uint8_t*>(mapped_tensor_data(*info));
        if (addr == nullptr) {
            continue;
        }
        auto* begin = reinterpret_cast<void*>(
            reinterpret_cast<uintptr_t>(addr) & ~static_cast<uintptr_t>(page - 1));
        auto* end = reinterpret_cast<void*>(
            (reinterpret_cast<uintptr_t>(addr) + info->size + page - 1) &
            ~static_cast<uintptr_t>(page - 1));
        ranges.push_back({begin, static_cast<SIZE_T>(reinterpret_cast<uintptr_t>(end) -
                                                     reinterpret_cast<uintptr_t>(begin))});
    }
    prefetch_ranges(ranges);
}

bool GgufFile::read_span(const Shard& shard, uint64_t abs_offset, size_t size, void* dst) const {
    HANDLE nc = static_cast<HANDLE>(shard.nc_file);
    if (nc != nullptr) {
        // 无缓冲读：把 [abs_offset, abs_offset+size) 扩到扇区边界，
        // 读进对齐缓冲后再截取需要的部分。
        const uint64_t start = abs_offset - abs_offset % kSector;
        const size_t head = static_cast<size_t>(abs_offset - start);
        const size_t need = head + size;
        const size_t span = (need + kSector - 1) / kSector * kSector;
        if (start + span <= shard.size) {
            if (staging_ == nullptr || staging_size_ < span) {
                if (staging_ != nullptr) {
                    _aligned_free(staging_);
                }
                staging_ = _aligned_malloc(span, kSector);
                staging_size_ = staging_ != nullptr ? span : 0;
            }
            if (staging_ != nullptr) {
                const bool ok = read_at(nc, start, staging_, span);
                if (ok) {
                    std::memcpy(dst, static_cast<uint8_t*>(staging_) + head, size);
                    return true;
                }
            }
        }
    }
    // 兜底：普通缓冲句柄（文件尾部不足一个扇区、或设备不支持无缓冲读）。
    return read_at(static_cast<HANDLE>(shard.file), abs_offset, dst, size);
}

bool GgufFile::read_tensor_range(const TensorInfo& info, size_t offset, size_t size,
                                 void* dst) const {
    if (parent_) {
        return parent_->read_tensor_range(info, offset, size, dst);
    }
    if (info.shard < 0 || static_cast<size_t>(info.shard) >= shards_.size()) {
        return false;
    }
    if (offset > info.size || size > info.size - offset) {
        return false;
    }
    const Shard& shard = shards_[static_cast<size_t>(info.shard)];
    const uint64_t abs_offset = shard.data_offset + info.offset + offset;
    auto* out = static_cast<uint8_t*>(dst);
    size_t done = 0;
    while (done < size) {
        const size_t n = std::min(kChunk, size - done);
        if (!read_span(shard, abs_offset + done, n, out + done)) {
            return false;
        }
        done += n;
    }
    return true;
}

bool GgufFile::load_tensor_data(sn_context* ctx, sn_backend_t backend,
                                sn_backend_buffer_t* buffer, std::string* error) const {
    *buffer = nullptr;
    if (ctx == nullptr || backend == nullptr) {
        *error = "load_tensor_data: 空上下文或后端";
        return false;
    }
    sn_backend_buffer_t allocated = sn_backend_alloc_ctx_tensors(ctx, backend);
    if (allocated == nullptr) {
        *error = "分配张量缓冲失败";
        return false;
    }
    // 视图张量的 shard/offset 指向根数据区，数据访问与越界检查都按根文件算。
    const GgufFile& source = parent_ ? *parent_ : *this;
    std::vector<uint8_t> scratch;
    for (const TensorInfo& info : tensors_) {
        sn_tensor* dst = sn_get_tensor(ctx, info.name.c_str());
        if (dst == nullptr) {
            continue;
        }
        const size_t nbytes = sn_nbytes(dst);
        const Shard& shard = source.shards_[static_cast<size_t>(info.shard)];
        const size_t data_size = shard.size - shard.data_offset;
        if (info.offset > data_size || nbytes > data_size - info.offset) {
            *error = "张量数据越界: " + info.name;
            sn_backend_buffer_free(allocated);
            return false;
        }
        if (const void* src = source.tensor_data(info)) {
            sn_backend_tensor_set(dst, src, 0, nbytes);
            continue;
        }
        // 无页缓存模式：分块读入临时缓冲再上传，读完即丢。
        if (scratch.size() < std::min(nbytes, kChunk)) {
            scratch.resize(std::min(nbytes, kChunk));
        }
        for (size_t off = 0; off < nbytes; off += scratch.size()) {
            const size_t n = std::min(scratch.size(), nbytes - off);
            if (!source.read_tensor_range(info, off, n, scratch.data())) {
                *error = "读取张量数据失败: " + info.name;
                sn_backend_buffer_free(allocated);
                return false;
            }
            sn_backend_tensor_set(dst, scratch.data(), off, n);
        }
    }
    *buffer = allocated;
    return true;
}

} // namespace selenode

