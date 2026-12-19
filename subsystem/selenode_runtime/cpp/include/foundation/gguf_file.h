// GgufFile：GGUF 只读装载器。
//
// 元数据用 sn 自带的 gguf 解析器读取，权重数据有两条通道：
//   - 默认走内存映射：tensor_data() 返回映射内的只读指针，按需拷贝到后端/上下文；
//   - 无页缓存模式（no_page_cache）：不建映射，张量数据用 FILE_FLAG_NO_BUFFERING 的
//     句柄直接读进目标缓冲，读过的字节不留在系统页缓存里；需要按行随机读取的张量
//     用 read_tensor_range() 分块取。
// 多分片（split.count > 1）时按主分片的元数据合并所有分片的张量表，
// 每个张量记住自己所在分片，数据从对应分片取。
// 本类不解释模型结构，只提供键值、张量描述与数据读取。
#pragma once

#include <selenode_backend.h>
#include <selenode_kernel.h>
#include <selenode_gguf.h>

#include <cstddef>
#include <cstdint>
#include <memory>
#include <string>
#include <unordered_map>
#include <vector>

namespace selenode {

class GgufFile {
public:
    struct TensorInfo {
        std::string name;
        sn_type type = SN_TYPE_COUNT;
        int n_dims = 0;
        int64_t ne[SN_MAX_DIMS] = {1, 1, 1, 1};
        size_t offset = 0;  // 相对所在分片数据区起点
        size_t size = 0;
        int shard = 0;  // 所在分片序号（多分片 GGUF）
    };

    static std::unique_ptr<GgufFile> open(const std::string& path, std::string* error,
                                          bool no_page_cache = false);
    // 打开特制 Priori-Routing 单文件（general.architecture=priori_routing）中的逻辑分区。
    // 返回的视图与根文件共享同一份内存映射：元数据键与张量名自动加/去 `<part>.` 前缀，
    // 张量偏移仍指向根数据区，不复制任何权重。part 为空时返回根文件视图。
    static std::shared_ptr<GgufFile> open_part(const std::string& path, const std::string& part,
                                               std::string* error,
                                               bool no_page_cache = false);
    // 从已打开的根文件直接派生分区视图，多个分区共用同一份 root 内存映射与文件句柄。
    static std::shared_ptr<GgufFile> open_part_view(std::shared_ptr<GgufFile> root,
                                                    const std::string& part, std::string* error);
    // 追加一个只提供张量的 GGUF（拆分出去的 Engram / MTP 等）：它作为额外分片并入
    // 张量表，数据读取自动按张量所在文件路由。必须在 open 之后、绑定权重之前调用。
    bool attach_source(const std::string& path, std::string* error);
    ~GgufFile();

    GgufFile(const GgufFile&) = delete;
    GgufFile& operator=(const GgufFile&) = delete;

    bool has_key(const char* key) const;
    uint32_t kv_u32(const char* key, uint32_t fallback) const;
    bool kv_bool(const char* key, bool fallback) const;
    float kv_f32(const char* key, float fallback) const;
    std::string kv_str(const char* key, const std::string& fallback = "") const;

    size_t arr_n(const char* key) const;
    gguf_type arr_type(const char* key) const;
    // 键自身的值类型（标量 / GGUF_TYPE_ARRAY），键不存在时返回 GGUF_TYPE_COUNT。
    gguf_type kv_type(const char* key) const;
    const void* arr_data(const char* key) const;
    const char* arr_str(const char* key, size_t index) const;

    const std::vector<TensorInfo>& tensors() const { return tensors_; }
    const TensorInfo* find_tensor(const std::string& name) const;

    // 普通权重可用的映射指针；no_page_cache 开启时始终返回 nullptr，强制流式读取。
    const void* tensor_data(const TensorInfo& info) const;
    // 查询分片中已建立的映射，不受 no_page_cache 限制；仅供显式按需映射的大表使用。
    const void* mapped_tensor_data(const TensorInfo& info) const;
    // 是否允许普通权重使用全文件映射（false 表示普通权重走缓冲/无缓冲读）。
    bool mapped() const { return !no_page_cache_; }
    // 确保指定张量所在分片有只读映射，返回张量起始地址。
    // 用于 Engram/PLE 这类不复制进权重池、按行随机访问的大表；
    // 映射失败时返回 nullptr，调用方仍可走 read_tensor_range 兜底。
    const void* map_tensor_data(const TensorInfo& info);
    // 批量预取随机访问的张量行。rows 是张量内的行号，row_bytes 是一行字节数。
    // 只提示操作系统把对应页读入内存，不复制行内容；调用前应先成功映射该张量。
    void prefetch_tensor_rows(const TensorInfo& info, const int64_t* rows, size_t row_count,
                              size_t row_bytes) const;
    // 批量预取多个张量在映射中的数据页：只对已建立映射的分片生效，不复制权重。
    // 绑定完主机侧权重后调用一次，把首次前向的缺页 I/O 挪到装载阶段；
    // 不同张量落在同一页时会合并成一个区间。
    void prefetch_tensors(const std::vector<const TensorInfo*>& tensors) const;
    // 从张量数据区起始偏移 offset 处读出 size 字节到 dst。
    // 无页缓存模式下走无缓冲读；有映射时也从文件读（同一份数据，仅少一次拷贝来源）。
    bool read_tensor_range(const TensorInfo& info, size_t offset, size_t size, void* dst) const;
    size_t data_offset() const { return data_offset_; }
    size_t file_size() const { return file_size_; }
    // 分片数（单文件为 1）。
    int shard_count() const { return static_cast<int>(shards_.size()); }

    // 为 ctx 中已创建的张量分配一个后端缓冲，再把文件里同名张量的数据拷入。
    // 张量字节数取目标张量的大小：调用方可能按模型配置重建了形状。
    // ctx 中找不到同名张量的条目直接跳过（调用方只创建自己需要的子集）。
    bool load_tensor_data(sn_context* ctx, sn_backend_t backend,
                          sn_backend_buffer_t* buffer, std::string* error) const;

private:
    // 一个分片的映射（可选）与数据区起点。
    struct Shard {
        void* view = nullptr;
        void* mapping = nullptr;
        void* file = nullptr;     // 缓冲读句柄：元数据、尾部不足一个扇区的兜底读
        void* nc_file = nullptr;  // 无缓冲读句柄（FILE_FLAG_NO_BUFFERING）
        size_t size = 0;
        size_t data_offset = 0;
    };

    GgufFile() = default;
    bool open_impl(const std::string& path, std::string* error);
    // 打开一个分片并把它的张量表并入 tensors_（重名只认第一次出现的）。
    bool open_shard(const std::string& path, int shard_index, std::string* error);
    // 从分片读一段数据：优先无缓冲读，跨界或失败时回落到缓冲句柄。
    bool read_span(const Shard& shard, uint64_t abs_offset, size_t size, void* dst) const;

    gguf_context* meta_ = nullptr;
    // 第一个分片的映射信息保留在 shards_[0]，data_offset_/file_size_ 与它一致。
    std::vector<Shard> shards_;
    size_t file_size_ = 0;
    size_t data_offset_ = 0;
    std::vector<TensorInfo> tensors_;
    std::unordered_map<std::string, size_t> index_;
    // 无页缓存模式：不建映射，只留读句柄。读缓冲按扇区对齐，模型内复用。
    bool no_page_cache_ = false;
    mutable void* staging_ = nullptr;
    mutable size_t staging_size_ = 0;

    // 非空表示这是 Priori-Routing 单文件的逻辑分区视图：元数据/数据访问转发给 parent_，
    // 键与张量名带 view_prefix_（"<part>."）；tensors_ 保存去掉前缀后的本地视图。
    std::shared_ptr<GgufFile> parent_;
    std::string view_prefix_;
    std::string scoped_key(const char* key) const;
};

} // namespace selenode
