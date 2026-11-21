// duo_webview_api.h
// 我的双面板宿主需要调用的 webview_* 函数，只做 extern 声明（不包含 webview.h 实现），
// 定义复用 webview_go 依赖里已经编译并链接进二进制的 webview.cc，
// 避免"同一份 w头文件在两个编译单元里重复定义 webview_* 强符号"的链接错误。
#ifndef YARAFLOW_DUO_WEBVIEW_API_H
#define YARAFLOW_DUO_WEBVIEW_API_H

#include <windows.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef void *webview_t;

// 与 webview.h 中 webview_native_handle_kind_t 保持一致
enum {
  YARAFLOW_HANDLE_UI_WINDOW = 0,
  YARAFLOW_HANDLE_UI_WIDGET = 1,
  YARAFLOW_HANDLE_BROWSER_CONTROLLER = 2
};

webview_t webview_create(int debug, void *window);
void webview_destroy(webview_t w);
void webview_navigate(webview_t w, const char *url);
void webview_set_title(webview_t w, const char *title);
void *webview_get_native_handle(webview_t w, int kind);

#ifdef __cplusplus
}
#endif

#endif // YARAFLOW_DUO_WEBVIEW_API_H