#include "selenode/model/sampling.h"

#include <algorithm>
#include <cmath>
#include <utility>

namespace selenode::model {
namespace {

int32_t argmax(const std::vector<float>& values) {
    int32_t best = 0;
    for (int32_t i = 1; i < static_cast<int32_t>(values.size()); ++i) {
        if (values[static_cast<size_t>(i)] > values[static_cast<size_t>(best)]) {
            best = i;
        }
    }
    return best;
}

} // namespace

int32_t sample_logits(const std::vector<float>& logits,
                      const channel::SamplingConfig& sampling,
                      const std::vector<int32_t>& generated, std::mt19937* rng) {
    const int32_t n = static_cast<int32_t>(logits.size());
    if (n <= 0 || rng == nullptr) {
        return -1;
    }

    // 重复惩罚只作用于最近生成的窗口；按值复制一份，避免改动调用方的 logits。
    std::vector<float> scores = logits;
    if (sampling.repeat_penalty != 1.0f) {
        const size_t window = std::min<size_t>(generated.size(), 64);
        for (size_t i = 0; i < window; ++i) {
            const int32_t id = generated[generated.size() - 1 - i];
            if (id >= 0 && id < n && scores[static_cast<size_t>(id)] > 0.0f) {
                scores[static_cast<size_t>(id)] /= sampling.repeat_penalty;
            }
        }
    }
    if (sampling.temperature <= 0.0f || sampling.top_k == 1) {
        return argmax(scores);
    }

    // 候选按值选取：小顶堆维护 top-k，顺序扫描，全程不按 id 随机访问 logits。
    const size_t keep_k = sampling.top_k > 0
                              ? std::min<size_t>(static_cast<size_t>(sampling.top_k),
                                                 static_cast<size_t>(n))
                              : static_cast<size_t>(n);
    // 值越小越靠堆顶（小顶堆）；比较只读 pair.first，内存访问是顺序的。
    const auto worse = [](const std::pair<float, int32_t>& a,
                          const std::pair<float, int32_t>& b) { return a.first > b.first; };
    std::vector<std::pair<float, int32_t>> candidates;
    candidates.reserve(keep_k);
    for (int32_t i = 0; i < n; ++i) {
        const std::pair<float, int32_t> item{scores[static_cast<size_t>(i)], i};
        if (candidates.size() < keep_k) {
            candidates.push_back(item);
            std::push_heap(candidates.begin(), candidates.end(), worse);
            continue;
        }
        if (item.first > candidates.front().first) {
            std::pop_heap(candidates.begin(), candidates.end(), worse);
            candidates.back() = item;
            std::push_heap(candidates.begin(), candidates.end(), worse);
        }
    }
    std::sort_heap(candidates.begin(), candidates.end(), worse);

    const float max_logit = candidates.front().first;
    std::vector<float> probs(candidates.size());
    double sum = 0.0;
    for (size_t i = 0; i < candidates.size(); ++i) {
        probs[i] = std::exp((candidates[i].first - max_logit) / sampling.temperature);
        sum += probs[i];
    }
    if (sum <= 0.0) {
        return candidates.front().second;
    }
    for (float& p : probs) {
        p = static_cast<float>(p / sum);
    }

    size_t keep = probs.size();
    if (sampling.top_p > 0.0f && sampling.top_p < 1.0f) {
        double acc = 0.0;
        keep = 0;
        while (keep < probs.size() && acc < sampling.top_p) {
            acc += probs[keep];
            ++keep;
        }
        keep = std::max<size_t>(keep, 1);
    }
    if (sampling.min_p > 0.0f) {
        const float threshold = probs.front() * sampling.min_p;
        size_t m = 0;
        while (m < keep && probs[m] >= threshold) {
            ++m;
        }
        keep = std::max<size_t>(m, 1);
    }
    probs.resize(keep);
    std::discrete_distribution<size_t> dist(probs.begin(), probs.end());
    return candidates[dist(*rng)].second;
}

} // namespace selenode::model
