// convert_spleeter.cpp —— Spleeter 2stems（vocals / accompaniment）ONNX → GGUF(F16)
//
// 转换语义只在权重上，图结构由运行时 cpp/model/separate/spleeter.cpp 固定实现：
//   enc.i: Conv 5x5/2 原样导出；i<5 的 BatchNorm 存成 scale/shift 两向量
//          （跳连取的是 BN 之前的卷积输出，所以不能把 BN 折进卷积）
//   dec.j: ConvTranspose 5x5/2 + bias + BN 仿射（BN 在 ReLU 之后，不能折叠）
//   out  : Conv 4x4 dilation 2 pad 3 + bias
//
// 布局：ONNX 的 [OC, IC, KH, KW] 与 ggml 的 ne=[KW, KH, IC, OC] 元素顺序一致，
// 因此卷积权重不做逐元素搬移，只改维度声明；ConvTranspose 同理（[IC, OC, KH, KW]
// ↔ ne=[KW, KH, OC, IC]）。
//
// GGUF 为手工直写（v3），不依赖 protobuf / onnx / gguf 库。
//
// 用法：convert_spleeter <vocals.onnx> <accompaniment.onnx> <out.gguf>
#include <cmath>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <map>
#include <string>
#include <vector>

namespace {

using Bytes = std::vector<uint8_t>;

// ---------------------------------------------------------------- 十六进制浮点

float half_to_float(uint16_t h) {
    const uint32_t sign = (uint32_t) (h & 0x8000) << 16;
    const uint32_t exp  = (h >> 10) & 0x1F;
    const uint32_t mant = h & 0x3FF;
    uint32_t       bits;
    if (exp == 0) {
        if (mant == 0) {
            bits = sign;
        } else {
            // 次正规数：规格化
            int e = -1;
            uint32_t m = mant;
            do {
                e++;
                m <<= 1;
            } while ((m & 0x400) == 0);
            bits = sign | ((uint32_t) (127 - 15 - e) << 23) | ((m & 0x3FF) << 13);
        }
    } else if (exp == 0x1F) {
        bits = sign | 0x7F800000u | (mant << 13);
    } else {
        bits = sign | ((exp + 127 - 15) << 23) | (mant << 13);
    }
    float f;
    std::memcpy(&f, &bits, 4);
    return f;
}

uint16_t float_to_half(float f) {
    uint32_t x;
    std::memcpy(&x, &f, 4);
    const uint32_t sign = (x >> 16) & 0x8000;
    int32_t        exp  = (int32_t) ((x >> 23) & 0xFF) - 127;
    uint32_t       mant = x & 0x7FFFFF;
    if (((x >> 23) & 0xFF) == 0xFF) {
        return (uint16_t) (sign | 0x7C00 | (mant ? 0x200 : 0));
    }
    if (exp > 15) {
        return (uint16_t) (sign | 0x7C00);  // 溢出为 inf
    }
    if (exp < -24) {
        return (uint16_t) sign;
    }
    if (exp < -14) {
        // 次正规：右移到 -14 的指数
        mant |= 0x800000;
        const int shift = -14 - exp;
        uint32_t  m     = mant >> (shift + 13);
        const uint32_t round_bit = 1u << (shift + 12);
        if ((mant & round_bit) && ((mant & (round_bit - 1)) || (m & 1))) {
            m++;
        }
        return (uint16_t) (sign | m);
    }
    uint32_t m = mant >> 13;
    const uint32_t round_bit = 1u << 12;
    if ((mant & round_bit) && ((mant & (round_bit - 1)) || (m & 1))) {
        m++;
        if (m == 0x400) {
            m = 0;
            exp++;
            if (exp > 15) {
                return (uint16_t) (sign | 0x7C00);
            }
        }
    }
    return (uint16_t) (sign | ((uint32_t) (exp + 15) << 10) | m);
}

// ---------------------------------------------------------------- protobuf

struct Reader {
    const uint8_t * b;
    size_t          p;
    size_t          end;

    Reader(const uint8_t * buf, size_t off, size_t len) : b(buf), p(off), end(off + len) {}

    bool done() const { return p >= end; }

    uint64_t varint() {
        uint64_t v = 0;
        int      s = 0;
        while (p < end) {
            const uint8_t c = b[p++];
            v |= (uint64_t) (c & 0x7F) << s;
            if ((c & 0x80) == 0) {
                break;
            }
            s += 7;
        }
        return v;
    }

    void skip(int wire) {
        switch (wire) {
            case 0: varint(); break;
            case 1: p += 8; break;
            case 2: p += (size_t) varint(); break;
            case 5: p += 4; break;
            default: throw std::string("bad protobuf wire type");
        }
    }

    std::string str() {
        const size_t n = (size_t) varint();
        std::string  s((const char *) b + p, n);
        p += n;
        return s;
    }
};

struct OnnxTensor {
    std::string           name;
    std::vector<int64_t>  dims;
    int                   dtype = 0;   // 1 = float32, 10 = float16
    const uint8_t *       raw   = nullptr;
    size_t                nbytes = 0;
    std::vector<float>    values;      // 解析后的 f32
};

std::vector<float> decode_values(const OnnxTensor & t) {
    const size_t n = (size_t) t.nbytes / (t.dtype == 10 ? 2 : 4);
    std::vector<float> out(n);
    if (t.dtype == 10) {
        const uint16_t * src = (const uint16_t *) t.raw;
        for (size_t i = 0; i < n; i++) {
            out[i] = half_to_float(src[i]);
        }
    } else if (t.dtype == 1) {
        std::memcpy(out.data(), t.raw, n * sizeof(float));
    } else {
        throw std::string("unsupported tensor dtype ") + std::to_string(t.dtype) + " for " + t.name;
    }
    return out;
}

void parse_tensor_proto(Reader & r, size_t len, OnnxTensor * out) {
    Reader sub(r.b, r.p, len);
    r.p += len;
    std::vector<int64_t> dims;
    while (!sub.done()) {
        const uint64_t key  = sub.varint();
        const int      f    = (int) (key >> 3);
        const int      wire = (int) (key & 7);
        if (f == 1) {  // dims，可能是 packed
            if (wire == 2) {
                const size_t n = (size_t) sub.varint();
                Reader       packed(sub.b, sub.p, n);
                sub.p += n;
                while (!packed.done()) {
                    dims.push_back((int64_t) packed.varint());
                }
            } else {
                dims.push_back((int64_t) sub.varint());
            }
        } else if (f == 2) {
            out->dtype = (int) sub.varint();
        } else if (f == 8) {
            out->name = sub.str();
        } else if (f == 9) {
            const size_t n = (size_t) sub.varint();
            out->raw       = sub.b + sub.p;
            out->nbytes    = n;
            sub.p += n;
        } else if (f == 4) {  // float_data（本模型不用，但保留兼容）
            if (wire == 2) {
                const size_t n = (size_t) sub.varint();
                Reader       packed(sub.b, sub.p, n);
                sub.p += n;
                while (!packed.done()) {
                    const uint32_t v = (uint32_t) packed.varint();
                    float          fv;
                    std::memcpy(&fv, &v, 4);
                    out->values.push_back(fv);
                }
            }
        } else {
            sub.skip(wire);
        }
    }
    out->dims = dims;
}

struct OnnxFile {
    Bytes                              buf;  // 张量数据都指向这里，必须与 tensors 同寿命
    std::map<std::string, OnnxTensor>  tensors;
};

OnnxFile parse_onnx(const char * path) {
    FILE * f = fopen(path, "rb");
    if (!f) {
        throw std::string("cannot open ") + path;
    }
    fseek(f, 0, SEEK_END);
    const long size = ftell(f);
    fseek(f, 0, SEEK_SET);
    Bytes buf((size_t) size);
    if (fread(buf.data(), 1, buf.size(), f) != buf.size()) {
        fclose(f);
        throw std::string("short read ") + path;
    }
    fclose(f);

    OnnxFile file;
    file.buf = std::move(buf);
    std::map<std::string, OnnxTensor> & tensors = file.tensors;
    Reader top(file.buf.data(), 0, file.buf.size());
    while (!top.done()) {
        const uint64_t key  = top.varint();
        const int      f    = (int) (key >> 3);
        const int      wire = (int) (key & 7);
        if (f == 7 && wire == 2) {  // graph
            const size_t glen = (size_t) top.varint();
            Reader       g(top.b, top.p, glen);
            top.p += glen;
            while (!g.done()) {
                const uint64_t gk = g.varint();
                const int      gf = (int) (gk >> 3);
                const int      gw = (int) (gk & 7);
                if (gf == 5 && gw == 2) {  // initializer
                    const size_t tlen = (size_t) g.varint();
                    OnnxTensor   t;
                    parse_tensor_proto(g, tlen, &t);
                    if (!t.name.empty() && t.raw != nullptr) {
                        tensors.emplace(t.name, std::move(t));
                    }
                } else {
                    g.skip(gw);
                }
            }
        } else {
            top.skip(wire);
        }
    }
    return file;
}

// ---------------------------------------------------------------- GGUF 输出

struct OutTensor {
    std::string          name;
    std::vector<int64_t> ne;    // ne[0] 起
    uint32_t             type;  // 0 = F32, 1 = F16
    Bytes                data;
};

void put_u32(Bytes & b, uint32_t v) {
    const uint8_t * p = (const uint8_t *) &v;
    b.insert(b.end(), p, p + 4);
}

void put_u64(Bytes & b, uint64_t v) {
    const uint8_t * p = (const uint8_t *) &v;
    b.insert(b.end(), p, p + 8);
}

void put_str(Bytes & b, const std::string & s) {
    put_u64(b, (uint64_t) s.size());
    b.insert(b.end(), s.begin(), s.end());
}

void put_kv_str(Bytes & b, const char * key, const std::string & v) {
    put_str(b, key);
    put_u32(b, 8);  // GGUF_TYPE_STRING
    put_str(b, v);
}

void put_kv_u32(Bytes & b, const char * key, uint32_t v) {
    put_str(b, key);
    put_u32(b, 4);  // GGUF_TYPE_UINT32
    put_u32(b, v);
}

void put_kv_str_array(Bytes & b, const char * key, const std::vector<std::string> & v) {
    put_str(b, key);
    put_u32(b, 9);  // GGUF_TYPE_ARRAY
    put_u32(b, 8);  // 元素类型 STRING
    put_u64(b, (uint64_t) v.size());
    for (const auto & s : v) {
        put_str(b, s);
    }
}

void write_gguf(const char * path, const std::vector<OutTensor> & tensors) {
    const size_t align = 32;
    Bytes        header;
    put_u32(header, 0x46554747);  // "GGUF"
    put_u32(header, 3);           // version
    put_u64(header, (uint64_t) tensors.size());
    put_u64(header, 9);           // kv 数量

    put_kv_u32(header, "general.alignment", (uint32_t) align);
    put_kv_str(header, "general.architecture", "spleeter");
    put_kv_str(header, "general.name", "Spleeter 2stems");
    put_kv_u32(header, "spleeter.version", 1);
    put_kv_u32(header, "spleeter.chunk_frames", 512);
    put_kv_u32(header, "spleeter.bins", 1024);
    put_kv_u32(header, "spleeter.n_fft", 4096);
    put_kv_u32(header, "spleeter.hop", 1024);
    std::vector<std::string> stems;
    stems.emplace_back("vocals");
    stems.emplace_back("accompaniment");
    put_kv_str_array(header, "spleeter.stems", stems);

    // tensor info：先写占位 offset，之后回填
    std::vector<size_t> offset_fields;
    for (const auto & t : tensors) {
        put_str(header, t.name);
        put_u32(header, (uint32_t) t.ne.size());
        for (int64_t d : t.ne) {
            put_u64(header, (uint64_t) d);
        }
        put_u32(header, t.type);
        offset_fields.push_back(header.size());
        put_u64(header, 0);
    }
    while (header.size() % align != 0) {
        header.push_back(0);
    }

    const size_t data_start = header.size();
    size_t       cursor     = 0;
    std::vector<size_t> offsets;
    for (const auto & t : tensors) {
        while (cursor % align != 0) {
            cursor++;
        }
        offsets.push_back(cursor);
        cursor += t.data.size();
    }
    for (size_t i = 0; i < offsets.size(); i++) {
        std::memcpy(header.data() + offset_fields[i], &offsets[i], 8);
    }

    FILE * f = fopen(path, "wb");
    if (!f) {
        throw std::string("cannot write ") + path;
    }
    fwrite(header.data(), 1, header.size(), f);
    Bytes pad;
    for (size_t i = 0; i < tensors.size(); i++) {
        fwrite(tensors[i].data.data(), 1, tensors[i].data.size(), f);
        size_t next = (i + 1 < tensors.size()) ? offsets[i + 1] : cursor;
        const size_t here = offsets[i] + tensors[i].data.size();
        pad.assign(next > here ? next - here : 0, 0);
        if (!pad.empty()) {
            fwrite(pad.data(), 1, pad.size(), f);
        }
    }
    fclose(f);
    (void) data_start;
}

// ---------------------------------------------------------------- 权重搬运

Bytes f16_bytes(const std::vector<float> & v) {
    Bytes out(v.size() * 2);
    uint16_t * dst = (uint16_t *) out.data();
    for (size_t i = 0; i < v.size(); i++) {
        dst[i] = float_to_half(v[i]);
    }
    return out;
}

Bytes f32_bytes(const std::vector<float> & v) {
    Bytes out(v.size() * 4);
    std::memcpy(out.data(), v.data(), out.size());
    return out;
}

struct Source {
    OnnxFile file;

    const OnnxTensor & get(const std::string & name) const {
        auto it = file.tensors.find(name);
        if (it == file.tensors.end()) {
            throw std::string("缺少张量: ") + name;
        }
        return it->second;
    }

    std::vector<float> values(const std::string & name) const {
        const OnnxTensor & t = get(name);
        if (!t.values.empty()) {
            return t.values;
        }
        return decode_values(t);
    }
};

const int kEncCh[7]    = { 2, 16, 32, 64, 128, 256, 512 };
// dec.j 的输入通道是跳连拼接后的通道数：up2 起每层 = 上一层输出 + 编码器同层输出
const int kDecCh[6]    = { 512, 512, 256, 128, 64, 32 };
const int kDecOutCh[6] = { 256, 128, 64, 32, 16, 1 };
const float kBnEps     = 1e-3f;

void convert_stem(const Source & src, const std::string & prefix, std::vector<OutTensor> * out) {
    // 编码器：conv / conv1..conv5，前 5 层带 BN。BN 不折叠：解码器跳连直接取
    // 卷积原始输出，因此这里导出未缩放的权重，BN 以 scale/shift 另存。
    static const char * kConvName[6] = { "conv", "conv1", "conv2", "conv3", "conv4", "conv5" };
    static const char * kBnName[5]   = { "bn", "bn1", "bn2", "bn3", "bn4" };
    for (int i = 0; i < 6; i++) {
        const int ic = kEncCh[i], oc = kEncCh[i + 1];
        std::vector<float> w = src.values(std::string(kConvName[i]) + ".weight");
        std::vector<float> b = src.values(std::string(kConvName[i]) + ".bias");
        if ((int) w.size() != oc * ic * 25) {
            throw std::string("卷积尺寸不符: ") + kConvName[i];
        }
        if ((int) b.size() != oc) {
            throw std::string("卷积偏置尺寸不符: ") + kConvName[i];
        }
        OutTensor tw;
        tw.name = prefix + ".enc." + std::to_string(i) + ".w";
        tw.ne   = { 5, 5, ic, oc };
        tw.type = 1;
        tw.data = f16_bytes(w);
        out->push_back(std::move(tw));

        OutTensor tb;
        tb.name = prefix + ".enc." + std::to_string(i) + ".b";
        tb.ne   = { oc };
        tb.type = 0;
        tb.data = f32_bytes(b);
        out->push_back(std::move(tb));

        if (i < 5) {
            const std::string        bn    = kBnName[i];
            const std::vector<float> gamma = src.values(bn + ".weight");
            const std::vector<float> beta  = src.values(bn + ".bias");
            const std::vector<float> mean  = src.values(bn + ".running_mean");
            const std::vector<float> var   = src.values(bn + ".running_var");
            if ((int) gamma.size() != oc || (int) beta.size() != oc || (int) mean.size() != oc ||
                (int) var.size() != oc) {
                throw std::string("BN 尺寸不符: ") + bn;
            }
            std::vector<float> scale(oc), shift(oc);
            for (int c = 0; c < oc; c++) {
                scale[c] = gamma[c] / std::sqrt(var[c] + kBnEps);
                shift[c] = beta[c] - mean[c] * scale[c];
            }
            OutTensor ts;
            ts.name = prefix + ".enc." + std::to_string(i) + ".s";
            ts.ne   = { oc };
            ts.type = 0;
            ts.data = f32_bytes(scale);
            out->push_back(std::move(ts));

            OutTensor tt;
            tt.name = prefix + ".enc." + std::to_string(i) + ".t";
            tt.ne   = { oc };
            tt.type = 0;
            tt.data = f32_bytes(shift);
            out->push_back(std::move(tt));
        }
    }

    // 解码器：up1..up6 转置卷积 + BN 仿射（BN 位于 ReLU 之后）
    // 解码器的 BN 只带 gamma/beta；running_mean/var 在图里通过 Identity 复用编码器
    // 同一通道数的统计量（bn5←bn4、bn6←bn3、bn7←bn2、bn8←bn1、bn9←bn），bn10 自带。
    static const char * kUpName[6]  = { "up1", "up2", "up3", "up4", "up5", "up6" };
    static const char * kDecBn[6]   = { "bn5", "bn6", "bn7", "bn8", "bn9", "bn10" };
    static const char * kDecStat[6] = { "bn4", "bn3", "bn2", "bn1", "bn", "bn10" };
    for (int j = 0; j < 6; j++) {
        const int ic = kDecCh[j], oc = kDecOutCh[j];
        std::vector<float> w = src.values(std::string(kUpName[j]) + ".weight");
        std::vector<float> b = src.values(std::string(kUpName[j]) + ".bias");
        if ((int) w.size() != ic * oc * 25) {
            throw std::string("转置卷积尺寸不符: ") + kUpName[j];
        }
        if ((int) b.size() != oc) {
            throw std::string("转置卷积偏置尺寸不符: ") + kUpName[j];
        }
        const std::string        bn     = kDecBn[j];
        const std::string        stat   = kDecStat[j];
        const std::vector<float> gamma  = src.values(bn + ".weight");
        const std::vector<float> beta   = src.values(bn + ".bias");
        const std::vector<float> mean   = src.values(stat + ".running_mean");
        const std::vector<float> var    = src.values(stat + ".running_var");
        if ((int) gamma.size() != oc || (int) beta.size() != oc || (int) mean.size() != oc ||
            (int) var.size() != oc) {
            throw std::string("BN 尺寸不符: ") + bn;
        }
        std::vector<float> scale(oc), shift(oc);
        for (int c = 0; c < oc; c++) {
            scale[c] = gamma[c] / std::sqrt(var[c] + kBnEps);
            shift[c] = beta[c] - mean[c] * scale[c];
        }

        OutTensor tw;
        tw.name = prefix + ".dec." + std::to_string(j) + ".w";
        tw.ne   = { 5, 5, oc, ic };
        tw.type = 1;
        tw.data = f16_bytes(w);
        out->push_back(std::move(tw));

        OutTensor tb;
        tb.name = prefix + ".dec." + std::to_string(j) + ".b";
        tb.ne   = { oc };
        tb.type = 0;
        tb.data = f32_bytes(b);
        out->push_back(std::move(tb));

        OutTensor ts;
        ts.name = prefix + ".dec." + std::to_string(j) + ".s";
        ts.ne   = { oc };
        ts.type = 0;
        ts.data = f32_bytes(scale);
        out->push_back(std::move(ts));

        OutTensor tt;
        tt.name = prefix + ".dec." + std::to_string(j) + ".t";
        tt.ne   = { oc };
        tt.type = 0;
        tt.data = f32_bytes(shift);
        out->push_back(std::move(tt));
    }

    // 输出层：1 -> 2，4x4，dilation 2
    std::vector<float> w = src.values("up7.weight");
    std::vector<float> b = src.values("up7.bias");
    if (w.size() != 32 || b.size() != 2) {
        throw std::string("输出层尺寸不符");
    }
    OutTensor tw;
    tw.name = prefix + ".out.w";
    tw.ne   = { 4, 4, 1, 2 };
    tw.type = 1;
    tw.data = f16_bytes(w);
    out->push_back(std::move(tw));

    OutTensor tb;
    tb.name = prefix + ".out.b";
    tb.ne   = { 2 };
    tb.type = 0;
    tb.data = f32_bytes(b);
    out->push_back(std::move(tb));
}

}  // namespace

int main(int argc, char ** argv) {
    if (argc != 4) {
        fprintf(stderr, "用法: %s <vocals.onnx> <accompaniment.onnx> <out.gguf>\n", argv[0]);
        return 2;
    }
    try {
        Source vocals;
        Source accomp;
        vocals.file = parse_onnx(argv[1]);
        accomp.file = parse_onnx(argv[2]);
        fprintf(stderr, "[convert] vocals 张量 %zu 个，accompaniment 张量 %zu 个\n",
                vocals.file.tensors.size(), accomp.file.tensors.size());

        std::vector<OutTensor> out;
        convert_stem(vocals, "vocals", &out);
        convert_stem(accomp, "accompaniment", &out);

        size_t total = 0;
        for (const auto & t : out) {
            total += t.data.size();
        }
        write_gguf(argv[3], out);
        fprintf(stderr, "[convert] 写出 %zu 个张量，权重 %.1f MB -> %s\n", out.size(),
                (double) total / (1024.0 * 1024.0), argv[3]);
    } catch (const std::string & e) {
        fprintf(stderr, "[convert] 失败: %s\n", e.c_str());
        return 1;
    }
    return 0;
}
