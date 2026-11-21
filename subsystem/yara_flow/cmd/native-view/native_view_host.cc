// native_view_host.cc
// 阶段4 底层原型：一个原生 Win32 宿主窗口，内嵌"两颗真 WebView2"，
// 左面板 = 控制台网页，右面板 = 可交互真浏览器（CDP 开启，供智能体+用户控制同一实例）。
// 复用 webview_go 打包的 webview.h（纯 C++ 头、内置 WebView2 loader），用
// webview_create(debug, existingHWND) 把浏览器控件嵌进两个子面板。
#include <String>
#include <Windows.h>

#include "webview.h"

// 父窗口类名
#define PARENT_CLASS L"yaraflow_duo_parent"

namespace {
HWND g_hwnd = nullptr;
HWND g_leftPane = nullptr;
HWND g_rightPane = nullptr;
webview_t g_leftWv = nullptr;
webview_t g_rightWv = nullptr;
} // namespace

// 把两个面板按 左:40% / 右:60% 铺满父窗口客户区；内嵌的 webview 控件随面板尺寸同步
static void layout_panes(HWND parent) {
  RECT rc{};
  GetClientRect(parent, &rc);
  const int split = static_cast<int>(rc.right * 0.40);
  if (g_leftPane)
    MoveWindow(g_leftPane, 0, 0, split, rc.bottom, TRUE);
  if (g_rightPane)
    MoveWindow(g_rightPane, split, 0, rc.right - split, rc.bottom, TRUE);
  if (g_leftWv) {
    HWND w = static_cast<HWND>(
        webview_get_native_handle(g_leftWv, WEBVIEW_NATIVE_HANDLE_KIND_UI_WIDGET));
    if (w) MoveWindow(w, 0, 0, split, rc.bottom, TRUE);
  }
  if (g_rightWv) {
    HWND w = static_cast<HWND>(
        webview_get_native_handle(g_rightWv, WEBVIEW_NATIVE_HANDLE_KIND_UI_WIDGET));
    if (w) MoveWindow(w, 0, 0, rc.right - split, rc.bottom, TRUE);
  }
}

static LRESULT CALLBACK ParentWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
  switch (msg) {
  case WM_SIZE:
    layout_panes(hwnd);
    break;
  case WM_GETMINMAXINFO: {
    auto *mmi = reinterpret_cast<MINMAXINFO *>(lp);
    mmi->ptMinTrackSize.x = 900;
    mmi->ptMinTrackSize.y = 560;
    break;
  }
  case WM_CLOSE:
    DestroyWindow(hwnd);
    break;
  case WM_DESTROY:
    PostQuitMessage(0);
    break;
  default:
    return DefWindowProcW(hwnd, msg, wp, lp);
  }
  return 0;
}

// 创建一个子面板窗口（作为某颗 WebView2 的宿主 HWND）
static HWND create_pane(HINSTANCE hInst, HWND parent) {
  return CreateWindowExW(WS_EX_CONTROLPARENT, L"STATIC", nullptr,
                         WS_CHILD | WS_VISIBLE | WS_CLIPSIBLINGS, 0, 0, 0, 0,
                         parent, nullptr, hInst, nullptr);
}

extern "C" __declspec(dllexport) int native_view_host_run(const char *leftURL,
                                                          const char *rightURL) {
  // 用现有 HWND 方式创建 WebView2 前必须已初始化 COM（APARTMENTTHREADED）
  CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED);

  HINSTANCE hInst = GetModuleHandleW(nullptr);

  WNDCLASSEXW wc{};
  wc.cbSize = sizeof(wc);
  wc.hInstance = hInst;
  wc.lpszClassName = PARENT_CLASS;
  wc.lpfnWndProc = ParentWndProc;
  wc.hCursor = LoadCursorW(nullptr, (LPCWSTR)IDC_ARROW);
  wc.hbrBackground = reinterpret_cast<HBRUSH>(COLOR_WINDOW + 1);
  RegisterClassExW(&wc);

  g_hwnd = CreateWindowExW(0, PARENT_CLASS,
                           L"YaraFlow · 控制面板 + 真浏览器（阶段4 原型）",
                           WS_OVERLAPPEDWINDOW, CW_USEDEFAULT, CW_USEDEFAULT,
                           1280, 800, nullptr, nullptr, hInst, nullptr);
  if (!g_hwnd) {
    CoUninitialize();
    return 1;
  }
  ShowWindow(g_hwnd, SW_SHOW);
  UpdateWindow(g_hwnd);

  g_leftPane = create_pane(hInst, g_hwnd);
  g_rightPane = create_pane(hInst, g_hwnd);
  layout_panes(g_hwnd);

  // 左面板：控制台；右面板：真浏览器
  g_leftWv = webview_create(0, static_cast<void *>(g_leftPane));
  g_rightWv = webview_create(0, static_cast<void *>(g_rightPane));
  layout_panes(g_hwnd);

  if (g_leftWv) {
    webview_set_title(g_leftWv, "控制台");
    webview_navigate(g_leftWv, leftURL ? leftURL : "about:blank");
  }
  if (g_rightWv) {
    webview_set_title(g_rightWv, "真浏览器");
    webview_navigate(g_rightWv, rightURL ? rightURL : "about:blank");
  }
  layout_panes(g_hwnd);

  MSG msg{};
  while (GetMessageW(&msg, nullptr, 0, 0) > 0) {
    TranslateMessage(&msg);
    DispatchMessageW(&msg);
  }

  if (g_leftWv) webview_destroy(g_leftWv);
  if (g_rightWv) webview_destroy(g_rightWv);
  g_leftWv = g_rightWv = nullptr;

  CoUninitialize();
  return 0;
}