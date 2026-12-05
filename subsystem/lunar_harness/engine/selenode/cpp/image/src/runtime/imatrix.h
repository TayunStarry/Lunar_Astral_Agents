#ifndef __SD_RUNTIME_IMATRIX_H__
#define __SD_RUNTIME_IMATRIX_H__

#include <fstream>
#include <mutex>
#include <string>
#include <unordered_map>
#include <vector>

/* 导入矩阵统计（Kawrakow 的 imatrix 方法）。 */

struct sn_tensor;

struct IMatrixStats {
    std::vector<float> values{};
    std::vector<int> counts{};
    int ncall = 0;
};

class IMatrixCollector {
private:
    std::unordered_map<std::string, IMatrixStats> stats_ = {};
    std::mutex mutex_;
    int last_call_ = 0;
    std::vector<float> src1_data_;
    std::vector<char> ids_;  // the expert ids from sn_mul_mat_id

public:
    IMatrixCollector() = default;
    bool collect_imatrix(struct sn_tensor* t, bool ask, void* user_data);
    void save_imatrix(std::string fname, int ncall = -1) const;
    bool load_imatrix(const char* fname);
    std::vector<float> get_values(const std::string& key) const {
        auto it = stats_.find(key);
        if (it != stats_.end()) {
            return it->second.values;
        } else {
            return {};
        }
    }
};

IMatrixCollector& get_imatrix_collector();

#endif  // __SD_RUNTIME_IMATRIX_H__
