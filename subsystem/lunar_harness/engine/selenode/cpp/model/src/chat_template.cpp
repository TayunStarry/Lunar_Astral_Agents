#include "selenode/model/chat_template.h"

#include "json.h"

#include "jinja/lexer.h"
#include "jinja/parser.h"

#include <exception>

namespace selenode::model {

std::unique_ptr<ChatTemplate> ChatTemplate::parse(const std::string& source, std::string* error) {
    if (source.empty()) {
        if (error != nullptr) {
            *error = "聊天模板为空";
        }
        return nullptr;
    }
    try {
        jinja::lexer lexer;
        const jinja::lexer_result tokens = lexer.tokenize(source);
        auto tmpl = std::unique_ptr<ChatTemplate>(new ChatTemplate());
        tmpl->source_ = tokens.source;
        tmpl->prog_ = jinja::parse_from_tokens(tokens);
        return tmpl;
    } catch (const std::exception& e) {
        if (error != nullptr) {
            *error = e.what();
        }
        return nullptr;
    }
}

bool ChatTemplate::render(const std::string& vars_json, const std::string& bos_token,
                          const std::string& eos_token, std::string* out,
                          std::string* error) const {
    if (out == nullptr) {
        if (error != nullptr) {
            *error = "输出指针为空";
        }
        return false;
    }
    try {
        common_json vars = common_json::parse(vars_json);
        if (!vars.is_object()) {
            if (error != nullptr) {
                *error = "模板变量必须是 JSON 对象";
            }
            return false;
        }
        if (!bos_token.empty()) {
            vars["bos_token"] = bos_token;
        }
        if (!eos_token.empty()) {
            vars["eos_token"] = eos_token;
        }

        std::string text;
        if (!render_once(vars, &text)) {
            if (error != nullptr) {
                *error = render_error_;
            }
            return false;
        }
        // 工具声明的形状随模型族不同：Qwen 系取扁平函数对象（tools[i].name），
        // Gemma 系取 OpenAI 包装（tools[i].function.name）。用一个空对话单独渲染
        // 探测：消息为空时工具名只可能来自声明，不会与正文里提到的工具名混淆。
        if (vars.contains("tools") && vars["tools"].is_array() && !vars["tools"].empty()) {
            const common_json& first_tool = vars["tools"][0];
            if (first_tool.is_object() && first_tool.contains("name") &&
                first_tool["name"].is_string()) {
                const std::string probe = first_tool["name"].get<std::string>();
                common_json probe_vars = vars;
                probe_vars["messages"] = common_json::array();
                std::string flat;
                const bool flat_visible =
                    render_once(probe_vars, &flat) && flat.find(probe) != std::string::npos;
                if (!flat_visible) {
                    common_json wrapped = vars;
                    common_json tools = common_json::array();
                    for (auto& tool : vars["tools"]) {
                        if (tool.is_object() && !tool.contains("function")) {
                            tools.push_back({{"type", "function"}, {"function", tool}});
                        } else {
                            tools.push_back(tool);
                        }
                    }
                    wrapped["tools"] = std::move(tools);
                    std::string second;
                    if (render_once(wrapped, &second) && second.find(probe) != std::string::npos) {
                        text = std::move(second);
                    }
                }
            }
        }
        *out = std::move(text);
        return true;
    } catch (const std::exception& e) {
        if (error != nullptr) {
            *error = e.what();
        }
        return false;
    }
}

bool ChatTemplate::render_once(const common_json& vars, std::string* out) const {
    try {
        jinja::context ctx(source_);
        jinja::global_from_json(ctx, vars, false);
        jinja::runtime runtime(ctx);
        const jinja::value results = runtime.execute(prog_);
        *out = jinja::runtime::gather_string_parts(results)->as_string().str();
        return true;
    } catch (const std::exception& e) {
        render_error_ = e.what();
        if (render_error_.empty()) {
            render_error_ = "聊天模板渲染失败";
        }
        return false;
    }
}

} // namespace selenode::model
