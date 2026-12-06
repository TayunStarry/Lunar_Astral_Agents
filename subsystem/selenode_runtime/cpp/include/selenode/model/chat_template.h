// GGUF 聊天模板：用 Jinja 渲染 tokenizer.chat_template。
//
// 模板来源只有 GGUF 元数据；渲染变量由调用方组装成 JSON 对象传入
// （messages / tools / add_generation_prompt / enable_thinking 等），
// bos_token / eos_token 由模型侧补充。
#pragma once

#include "jinja/runtime.h"

#include <memory>
#include <string>

// 模板变量类型由 common/json.h 定义；这里只用到引用，前置声明即可，避免
// 让 jinja 的头把 JSON 实现暴露给所有模型头。
class common_json;

namespace selenode::model {

class ChatTemplate {
public:
    // 解析模板源码；失败时返回 nullptr 并写入 error。
    static std::unique_ptr<ChatTemplate> parse(const std::string& source, std::string* error);

    // vars_json 必须是 JSON 对象；返回渲染后的提示词。
    bool render(const std::string& vars_json, const std::string& bos_token,
                const std::string& eos_token, std::string* out, std::string* error) const;

    const std::string& source() const { return source_; }

private:
    ChatTemplate() = default;

    // 用给定变量渲染一次（render 内部会按需渲染第二次以适配 tools 形状）。
    bool render_once(const common_json& vars, std::string* out) const;

    std::string source_;
    jinja::program prog_;
    mutable std::string render_error_;
};

} // namespace selenode::model
