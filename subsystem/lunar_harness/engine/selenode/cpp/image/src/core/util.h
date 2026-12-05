#ifndef __SD_CORE_UTIL_H__
#define __SD_CORE_UTIL_H__

#include "core/media.h"

#include <cstdint>
#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "core/option_types.h"
#include "core/progress.h"
#include "core/tensor.hpp"
#include "selenode_backend.h"
#include "selenode_image.h"

#ifndef __STATIC_INLINE__
#define __STATIC_INLINE__ static inline
#endif

#ifndef SNI_UNUSED
#define SNI_UNUSED(x) (void)(x)
#endif

#define SAFE_STR(s) ((s) ? (s) : "")
#define BOOL_STR(b) ((b) ? "true" : "false")

bool ends_with(const std::string& str, const std::string& ending);
bool starts_with(const std::string& str, const std::string& start);
bool contains(const std::string& str, const std::string& substr);

std::string sni_format(const char* fmt, ...);

void replace_all_chars(std::string& str, char target, char replacement);
std::string escape_newlines(const std::string& text);

int round_up_to(int value, int base);

bool file_exists(const std::string& filename);
bool is_directory(const std::string& path);

std::u32string utf8_to_utf32(const std::string& utf8_str);
std::string utf32_to_utf8(const std::u32string& utf32_str);
std::u32string unicode_value_to_utf32(int unicode_value);
// std::string sni_basename(const std::string& path);

sd::Image tensor_to_sd_image(const sd::Tensor<float>& tensor, int frame_index = 0);

sd::Tensor<float> sni_image_to_tensor(sd::Image image,
                                     int target_width  = -1,
                                     int target_height = -1,
                                     bool scale        = true);

sd::Tensor<float> clip_preprocess(const sd::Tensor<float>& image, int target_width, int target_height);

class MmapWrapper {
public:
    static std::unique_ptr<MmapWrapper> create(const std::string& filename, bool writable = false);

    virtual ~MmapWrapper() = default;

    MmapWrapper(const MmapWrapper&)            = delete;
    MmapWrapper& operator=(const MmapWrapper&) = delete;
    MmapWrapper(MmapWrapper&&)                 = delete;
    MmapWrapper& operator=(MmapWrapper&&)      = delete;

    const uint8_t* data() const { return static_cast<uint8_t*>(data_); }
    uint8_t* writable_data() { return static_cast<uint8_t*>(data_); }
    size_t size() const { return size_; }
    bool copy_data(void* buf, size_t n, size_t offset) const;

protected:
    MmapWrapper(void* data, size_t size)
        : data_(data), size_(size) {}
    void* data_  = nullptr;
    size_t size_ = 0;
};

std::string path_join(const std::string& p1, const std::string& p2);
std::vector<std::string> split_string(const std::string& str, char delimiter);

using KeyValueArgs = std::vector<std::pair<std::string, std::string>>;

KeyValueArgs parse_key_value_args(const char* args, const char* context = "key=value arg");
KeyValueArgs parse_key_value_args(const std::string& args, const char* context = "key=value arg");
bool parse_strict_float(const std::string& text, float& value);
bool parse_strict_int(const std::string& text, int& value);
bool parse_strict_bool(const std::string& text, bool& value);

void log_printf(sni_log_level_t level, const char* file, int line, const char* format, ...);
void sni_log_callback(sn_log_level level, const char* text, void*);

sn_type sni_type_to_sn_type(sni_type_t sdtype);
bool validate_tensor_types(sni_type_t type, const char* tensor_type_rules);

std::string trim(const std::string& s);

std::vector<std::pair<std::string, float>> parse_prompt_attention(const std::string& text);
std::vector<std::pair<std::string, float>> split_quotation_attention(
    const std::vector<std::pair<std::string, float>>& parsed_attention);

sni_progress_cb_t sni_get_progress_callback();
void* sni_get_progress_callback_data();

void sni_begin_preview_pass(int total_steps);
sni_preview_cb_t sni_get_preview_callback();
void* sni_get_preview_callback_data();
void sni_set_preview_callback_impl(sni_preview_cb_t cb, preview_t mode, int interval, bool denoised, bool noisy, void* data);
preview_t sni_get_preview_mode();
int sni_get_preview_interval();
bool sni_should_preview_denoised();
bool sni_should_preview_noisy();

sni_graph_eval_callback_t sni_get_backend_eval_callback();
void* sni_get_backend_eval_callback_data();

// test if the backend is a specific one, e.g. "CUDA", "ROCm", "Vulkan" etc.
bool sni_backend_is(sn_backend_t backend, const std::string& name);

#define LOG_DEBUG(format, ...) log_printf(SNI_LOG_DEBUG, __FILE__, __LINE__, format, ##__VA_ARGS__)
#define LOG_VERBOSE(format, ...) log_printf(SNI_LOG_VERBOSE, __FILE__, __LINE__, format, ##__VA_ARGS__)
#define LOG_INFO(format, ...) log_printf(SNI_LOG_INFO, __FILE__, __LINE__, format, ##__VA_ARGS__)
#define LOG_WARN(format, ...) log_printf(SNI_LOG_WARN, __FILE__, __LINE__, format, ##__VA_ARGS__)
#define LOG_ERROR(format, ...) log_printf(SNI_LOG_ERROR, __FILE__, __LINE__, format, ##__VA_ARGS__)
#endif  // __SD_CORE_UTIL_H__
