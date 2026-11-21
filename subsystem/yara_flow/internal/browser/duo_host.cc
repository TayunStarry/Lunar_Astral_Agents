// duo_host.cc
// 阶段4 双面板宿主（接入主程序版）：
// 一个原生 Win32 窗口，内嵌"两颗真 WebView2" —— 左面板 = 控制面板(SPA)，右面板 = 真浏览器。
// 右侧真浏览器自带一条"trae 样"顶部工具栏（地址栏 + 后退/前进/刷新/主页），便于用户手动接管
// 与日常浏览。右面板默认隐藏，仅在"浏览器代理"页面被打开时显示。
// 复用 webview_go 已链接进二进制的 webview_* 函数（见 duo_webview_api.h），
// 用 webview_create(debug, existingHWND) 把浏览器控件嵌进左右两个面板。
#include <cstdlib>
#include <cmath>
#include <string>
#include <windows.h>
#include <windowsx.h>
#include <objbase.h>

#include "duo_webview_api.h"
#include "WebView2.h"

#define PARENT_CLASS  L"yaraflow_duo_parent"
#define RIGHT_CLASS   L"yaraflow_duo_right"
#define TOOLBAR_CLASS L"yaraflow_duo_toolbar"
#define WM_DUO_SHOW_RIGHT (WM_APP + 1) // wParam=1 显示真浏览器, 0 隐藏
#define WM_DUO_AGENT_ACTIVE (WM_APP + 2) // wParam=1 智能体接入真浏览器, 0 接入结束
#define SPLIT_RIGHT_RATIO 0.60         // 显示右面板时，右面板占宽度的比例
#define TOOLBAR_H        42            // 右面板顶部工具栏高度
#define HOME_URL         L"https://cn.bing.com" // 默认主页（必应国内版，可直接访问）

// 右面板内存治理参数（配合隐藏即挂起，见 manage_right_memory）
#define RIGHT_MEM_TIMER_MS      1000ULL             // 空闲内存管理定时器周期
#define RIGHT_IDLE_REFRESH_MS   (30ULL * 60 * 1000) // 隐藏空闲满 30 分钟刷新一次
#define RIGHT_REFRESH_SETTLE_MS (15ULL * 1000)      // 刷新后等页面加载完再挂起

// 工具栏各子控件的命令 ID
enum { ID_BTN_BACK = 1001, ID_BTN_FWD, ID_BTN_REFRESH, ID_BTN_HOME, ID_BTN_DEVTOOLS, ID_URL_EDIT = 2001 };

namespace {
// 前置声明（布局函数定义在后面，先让 ParentWndProc 能调用）
void layout_panes(HWND parent);
}
namespace {
HWND g_hwnd = nullptr;
HWND g_leftPane = nullptr;
HWND g_rightPane = nullptr;
webview_t g_leftWv = nullptr;
webview_t g_rightWv = nullptr;
bool g_rightVisible = false; // 右面板默认隐藏

// 右侧真浏览器节点
HWND g_toolbar = nullptr;
HWND g_browserHost = nullptr; // 右面板里承载 webview 控件的宿主
HWND g_urlEdit = nullptr;
ICoreWebView2 *g_webview = nullptr; // 用于导航/后退/前进/刷新
bool g_urlFocused = false;          // 地址栏当前是否正在被编辑（编辑时不同步 URL，避免打字被覆盖）

// ── 右面板内存治理状态 ──
// 实测教训：右面板真浏览器若在启动时就加载重页面（必应首页），即使用户从没进过
// "浏览器代理"页，它也会在后台空转——闲置一天累积到 935 万 DOM 节点、V8 堆 3.5GB、
// 单个 renderer 工作集 7.7GB。所以改成：懒加载 + 隐藏即挂起 + 空闲定期刷新三件套。
std::string g_rightURL;        // 右面板默认页（懒加载时才导航）
bool g_rightLoaded = false;    // 右面板是否已真正加载过页面
bool g_rightSuspended = false; // 右面板渲染进程是否已挂起（ICoreWebView2_3::TrySuspend）
bool g_agentActive = false;    // 智能体是否正接入右面板真浏览器（接入期间必须保持唤醒）
bool g_refreshing = false;     // 是否正处在"空闲刷新"中（唤醒→重载→再挂起）
ULONGLONG g_refreshStart = 0;  // 本次空闲刷新的开始时刻
ULONGLONG g_lastAwake = 0;     // 最近一次"被使用或刷新"的时刻（空闲计时基准）

// 用户真实输入检测：记录用户最后一次操作右侧真浏览器的时间（GetTickCount64 毫秒）。
// 只有"真人操作"才走 Win32 消息循环（CDP 注入的输入不经过这里），因此这个时间戳
// 能准确反映"用户此刻正在手动接管"，供智能体内循环据此让位暂停。
volatile ULONGLONG g_userInputTick = 0;
} // namespace

namespace {
// TrySuspend 完成回调：只用于接收"是否成功挂起"的结果，不做任何阻塞等待
class SuspendHandler : public ICoreWebView2TrySuspendCompletedHandler {
 public:
  SuspendHandler() : ref_(1) {}
  STDMETHOD(QueryInterface)(REFIID, void **ppv) override { *ppv = this; AddRef(); return S_OK; }
  STDMETHOD_(ULONG, AddRef)(void) override { return (ULONG)InterlockedIncrement(&ref_); }
  STDMETHOD_(ULONG, Release)(void) override {
    ULONG r = (ULONG)InterlockedDecrement(&ref_);
    if (r == 0) delete this;
    return r;
  }
  STDMETHOD(Invoke)(HRESULT, BOOL) override { return S_OK; }
 private:
  LONG ref_;
};

// right_resume / right_suspend 只作用于"渲染进程是否被挂起"这一件事。
// 刻意不碰 Controller 的 IsVisible：面板显隐已由 Win32 窗口负责，
// 再叠一层 WebView2 可见性容易和 CDP 注入输入、自动恢复互相打架。

// 唤醒右面板渲染进程（页面脚本恢复运行）
void right_resume() {
  if (g_webview) {
    ICoreWebView2_3 *wv3 = nullptr;
    if (SUCCEEDED(g_webview->QueryInterface(IID_ICoreWebView2_3, (void **)&wv3)) && wv3) {
      wv3->Resume();
      wv3->Release();
    }
  }
  g_rightSuspended = false;
}

// 挂起右面板渲染进程：暂停页面脚本并释放可回收内存。
// 这是微软对"隐藏/一段时间未使用的 WebView"的官方推荐做法（ICoreWebView2_3::TrySuspend）。
void right_suspend() {
  if (!g_webview || g_rightSuspended) return;
  ICoreWebView2_3 *wv3 = nullptr;
  if (SUCCEEDED(g_webview->QueryInterface(IID_ICoreWebView2_3, (void **)&wv3)) && wv3) {
    // TrySuspend 是尽力而为：DevTools 打开等情况下可能失败，
    // 失败只是没省到内存，不影响功能，因此这里不重试也不报错。
    wv3->TrySuspend(new SuspendHandler());
    g_rightSuspended = true;
    wv3->Release();
  }
}

// 右面板懒加载：只在"用户进浏览器代理页"或"智能体要接入真浏览器"时才导航默认页。
// 没人用它就一直停在 about:blank，几乎没有内存开销。
void ensure_right_loaded() {
  if (g_rightLoaded || !g_rightWv) return;
  g_rightLoaded = true;
  webview_navigate(g_rightWv, g_rightURL.empty() ? "about:blank" : g_rightURL.c_str());
}

// 空闲内存管理（每秒一次）。只在"隐藏且智能体未接入"时动手：
// 长时间运行的页面会自然累积状态（DOM 节点、事件监听器只增不减），
// 官方对此的应对是定期刷新，把进程拉回干净基线。
// 用户在看或智能体在操作时一律不干预，只重置空闲计时。
void manage_right_memory() {
  const ULONGLONG now = GetTickCount64();

  // 正在被使用：不干预
  if (g_rightVisible || g_agentActive || !g_rightLoaded) {
    g_lastAwake = now;
    g_refreshing = false;
    return;
  }

  if (g_refreshing) {
    // 重载后等页面加载完（或等够兜底时长）再重新挂起，回到省内存状态
    if (now - g_refreshStart >= RIGHT_REFRESH_SETTLE_MS) {
      g_refreshing = false;
      g_lastAwake = now;
      right_suspend();
    }
    return;
  }

  if (now - g_lastAwake >= RIGHT_IDLE_REFRESH_MS) {
    right_resume();                     // 挂起状态下无法重载，先唤醒
    if (g_webview) g_webview->Reload(); // 刷新：丢弃累积的 DOM/监听器，回到干净基线
    g_refreshing = true;
    g_refreshStart = now;
    return;
  }

  right_suspend(); // 隐藏空闲态：保持挂起
}
} // namespace

namespace {
// 常见 WebView 控件统一字体（现代、清晰）
HFONT g_uiFont = nullptr;

void ensure_font() {
  if (g_uiFont) return;
  g_uiFont = CreateFontW(-13, 0, 0, 0, FW_NORMAL, 0, 0, 0, DEFAULT_CHARSET,
                         OUT_DEFAULT_PRECIS, CLIP_DEFAULT_PRECIS,
                         CLEARTYPE_QUALITY, DEFAULT_PITCH | FF_DONTCARE, L"Segoe UI");
}

// 百分比编码（UTF-8 字节），用于把搜索词拼进搜索 URL
std::wstring url_encode(const std::wstring &s) {
  int len = WideCharToMultiByte(CP_UTF8, 0, s.c_str(), (int)s.size(), nullptr, 0, nullptr, nullptr);
  if (len <= 0) return s;
  std::string mb(len, '\0');
  WideCharToMultiByte(CP_UTF8, 0, s.c_str(), (int)s.size(), &mb[0], len, nullptr, nullptr);
  static const wchar_t *hex = L"0123456789ABCDEF";
  std::wstring out;
  for (unsigned char c : mb) {
    if ((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
        c == '-' || c == '_' || c == '.' || c == '~') {
      out += (wchar_t)c;
    } else {
      out += L'%'; out += hex[c >> 4]; out += hex[c & 0xF];
    }
  }
  return out;
}

// 导航到用户输入的地址：无协议补 https://；不是网址(有空格/无域名/中文等)则当作搜索词跳必应
void navigate_to_url(const std::wstring &url) {
  if (!g_webview || url.empty()) return;
  std::wstring u = url;
  while (!u.empty() && (u.front() == L' ' || u.front() == L'\t')) u.erase(0, 1);
  while (!u.empty() && (u.back() == L' ' || u.back() == L'\t')) u.pop_back();
  if (u.empty()) return;
  bool hasScheme = u.find(L"://") != std::wstring::npos ||
                   u.find(L"about:") == 0 || u.find(L"data:") == 0;
  bool hasHost = u.find(L'.') != std::wstring::npos;
  bool looksLikeUrl = hasScheme || (hasHost && u.find(L' ') == std::wstring::npos);
  if (looksLikeUrl) {
    if (!hasScheme) u = L"https://" + u;
  } else {
    // 不是网址 → 当成搜索词，跳必应搜索
    u = L"https://cn.bing.com/search?q=" + url_encode(u);
  }
  g_webview->Navigate(u.c_str());
}

// 读取地址栏文本并导航
void commit_url_bar() {
  if (!g_urlEdit) return;
  g_urlFocused = false; // 已提交跳转，后续允许地址栏跟随真实地址
  int len = GetWindowTextLengthW(g_urlEdit);
  std::wstring buf(len + 1, L'\0');
  GetWindowTextW(g_urlEdit, &buf[0], len + 1);
  buf.resize(len);
  navigate_to_url(buf);
}

// 将地址栏文本与当前页同步（真实导航后地址栏跟随实际地址，避免"栏里 google、页面 example"的穿帮）。
// 注意：焦点在地址栏里(正在输入)时不同步，否则用户打的字会被定时器立刻覆盖掉。
void update_url_bar() {
  if (!g_webview || !g_urlEdit || g_urlFocused) return;
  LPWSTR src = nullptr;
  if (SUCCEEDED(g_webview->get_Source(&src)) && src) {
    SetWindowTextW(g_urlEdit, src);
    CoTaskMemFree(src);
  }
}

// 地址栏子类化：在地址栏按回车 → 导航；聚焦/失焦时记录是否正在输入
WNDPROC g_origUrlEditProc = nullptr;
LRESULT CALLBACK UrlEditSubclass(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
  switch (msg) {
  case WM_SETFOCUS:
    g_urlFocused = true;
    break;
  case WM_KILLFOCUS:
    g_urlFocused = false;
    break;
  case WM_KEYDOWN:
    if ((int)wp == VK_RETURN) {
      commit_url_bar();
      return 0;
    }
    break;
  }
  return CallWindowProcW(g_origUrlEditProc, hwnd, msg, wp, lp);
}

// 判断一条消息是否为"用户真实输入"（鼠标按下/滚轮/按键等）。
// 注意：CDP 注入的输入直接派发到渲染进程，不经过宿主消息循环，因此这些消息
// 只可能来自真人操作——这正是区分"用户在手动接管"与"智能体在操作"的关键。
bool is_user_input_msg(UINT msg) {
  switch (msg) {
  case WM_LBUTTONDOWN:
  case WM_RBUTTONDOWN:
  case WM_MBUTTONDOWN:
  case WM_MOUSEWHEEL:
  case WM_MOUSEHWHEEL:
  case WM_KEYDOWN:
  case WM_SYSKEYDOWN:
  case WM_CHAR:
    return true;
  default:
    return false;
  }
}

// 布局右面板内部：工具栏在上，浏览器宿主在下
void layout_browser_pane() {
  if (!g_rightPane) return;
  RECT rc{};
  if (!GetClientRect(g_rightPane, &rc)) return;
  int w = rc.right, h = rc.bottom;
  if (g_toolbar) MoveWindow(g_toolbar, 0, 0, w, TOOLBAR_H, TRUE);
  if (g_browserHost) MoveWindow(g_browserHost, 0, TOOLBAR_H, w, h - TOOLBAR_H, TRUE);
  // webview 控件填满浏览器宿主
  if (g_rightWv) {
    HWND wv = static_cast<HWND>(
        webview_get_native_handle(g_rightWv, YARAFLOW_HANDLE_UI_WIDGET));
    if (wv) MoveWindow(wv, 0, 0, w, h - TOOLBAR_H, TRUE);
  }
}
} // namespace

namespace {
// 创建工具栏里的一个子控件（地址栏/按钮），统一套用字体
HWND toolbar_child(LPCWSTR cls, LPCWSTR text, DWORD style, HWND parent, int id) {
  HWND c = CreateWindowExW(0, cls, text, WS_CHILD | WS_VISIBLE | style,
                           0, 0, 0, 0, parent, (HMENU)(INT_PTR)id,
                           GetModuleHandleW(nullptr), nullptr);
  if (c && g_uiFont) SendMessageW(c, WM_SETFONT, (WPARAM)g_uiFont, TRUE);
  return c;
}
} // namespace

namespace {
HWND g_btnBack = nullptr, g_btnFwd = nullptr, g_btnRefresh = nullptr, g_btnHome = nullptr, g_btnDevtools = nullptr;
int g_hotBtn = 0;        // 当前悬停的按钮 ID（0=无）
bool g_trackingLeave = false;

// 工具栏各按钮显示的图标字形
wchar_t btn_glyph(int id) {
  switch (id) {
  case ID_BTN_BACK: return L'←';
  case ID_BTN_FWD: return L'→';
  case ID_BTN_REFRESH: return L'⟳';
  case ID_BTN_HOME: return L'⌂';
  case ID_BTN_DEVTOOLS: return L'⚙';
  default: return 0;
  }
}

// 命中测试：返回鼠标位置(hwnd 客户区坐标)所在按钮的 ID
int hit_test_button(HWND hwnd, int x, int y) {
  const HWND btns[] = {g_btnBack, g_btnFwd, g_btnRefresh, g_btnHome, g_btnDevtools};
  const int ids[] = {ID_BTN_BACK, ID_BTN_FWD, ID_BTN_REFRESH, ID_BTN_HOME, ID_BTN_DEVTOOLS};
  POINT pt = {x, y};
  for (int i = 0; i < 5; i++) {
    if (!btns[i]) continue;
    RECT r; GetWindowRect(btns[i], &r);
    MapWindowPoints(nullptr, hwnd, (LPPOINT)&r, 2); // 转到工具栏客户区坐标
    if (PtInRect(&r, pt)) return ids[i];
  }
  return 0;
}

void layout_toolbar_impl() {
  if (!g_toolbar) return;
  RECT rc{};
  if (!GetClientRect(g_toolbar, &rc)) return;
  const int y = 7, hh = 28, btn = 30, gap = 6, x0 = 10;
  MoveWindow(g_btnBack, x0, y, btn, hh, TRUE);
  MoveWindow(g_btnFwd, x0 + (btn + gap), y, btn, hh, TRUE);
  MoveWindow(g_btnRefresh, x0 + (btn + gap) * 2, y, btn, hh, TRUE);
  MoveWindow(g_btnHome, x0 + (btn + gap) * 3, y, btn, hh, TRUE);
  MoveWindow(g_btnDevtools, x0 + (btn + gap) * 4, y, btn, hh, TRUE);
  int editX = x0 + (btn + gap) * 5;
  MoveWindow(g_urlEdit, editX, y, rc.right - editX - 10, hh, TRUE);
}
} // namespace

// 右面板窗口过程：负责排布"工具栏 + 浏览器宿主"
static LRESULT CALLBACK RightPaneWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
  switch (msg) {
  case WM_SIZE:
    layout_browser_pane();
    break;
  default:
    return DefWindowProcW(hwnd, msg, wp, lp);
  }
  return 0;
}

// 工具栏窗口过程：排布子控件 + 处理按钮/地址栏 + 自绘按钮
static LRESULT CALLBACK ToolbarWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
  switch (msg) {
  case WM_SIZE:
    layout_toolbar_impl();
    break;
  case WM_COMMAND:
    // 点击后立即清除悬停高亮，避免"点了就一直亮"
    g_hotBtn = 0;
    InvalidateRect(hwnd, nullptr, TRUE);
    switch (LOWORD(wp)) {
    case ID_BTN_BACK:
      if (g_webview) g_webview->GoBack();
      break;
    case ID_BTN_FWD:
      if (g_webview) g_webview->GoForward();
      break;
    case ID_BTN_REFRESH:
      if (g_webview) g_webview->Reload();
      break;
    case ID_BTN_HOME:
      if (g_webview) g_webview->Navigate(HOME_URL);
      break;
    case ID_BTN_DEVTOOLS:
      if (g_webview) g_webview->OpenDevToolsWindow();
      break;
    }
    break;
  case WM_DRAWITEM: {
    // 自绘导航按钮：永远只有图标、无任何底色/方框；悬停时仅改变图标颜色
    auto *dis = reinterpret_cast<DRAWITEMSTRUCT *>(lp);
    if (dis->CtlType != ODT_BUTTON) break;
    wchar_t g = btn_glyph(dis->CtlID);
    if (g == 0) break;
    HDC hdc = dis->hDC;
    RECT r = dis->rcItem;
    const bool hot = (dis->CtlID == g_hotBtn);
    SetTextColor(hdc, hot ? RGB(30, 30, 30) : RGB(88, 88, 88)); // 悬停仅轻微变深，不刺眼
    SetBkMode(hdc, TRANSPARENT);
    HFONT iconFont = CreateFontW(-14, 0, 0, 0, FW_NORMAL, 0, 0, 0,
                                 DEFAULT_CHARSET, OUT_DEFAULT_PRECIS,
                                 CLIP_DEFAULT_PRECIS, CLEARTYPE_QUALITY,
                                 DEFAULT_PITCH | FF_DONTCARE, L"Segoe UI Symbol");
    HFONT oldFont = (HFONT)SelectObject(hdc, iconFont);
    // 字形光学上偏高，把绘制区域中心向下挪 1~2px，视觉上真正居中
    r.bottom += 3;
    DrawTextW(hdc, &g, 1, &r, DT_CENTER | DT_VCENTER | DT_SINGLELINE);
    SelectObject(hdc, oldFont);
    DeleteObject(iconFont);
    return TRUE;
  }
  case WM_MOUSEMOVE: {
    int id = hit_test_button(hwnd, GET_X_LPARAM(lp), GET_Y_LPARAM(lp));
    if (id != g_hotBtn) {
      g_hotBtn = id;
      InvalidateRect(hwnd, nullptr, TRUE);
    }
    if (!g_trackingLeave) {
      TRACKMOUSEEVENT tme{sizeof(TRACKMOUSEEVENT), TME_LEAVE, hwnd, 0};
      TrackMouseEvent(&tme);
      g_trackingLeave = true;
    }
    break;
  }
  case WM_MOUSELEAVE:
    g_trackingLeave = false;
    if (g_hotBtn) {
      g_hotBtn = 0;
      InvalidateRect(hwnd, nullptr, TRUE);
    }
    break;
  case WM_CTLCOLOREDIT:
  case WM_CTLCOLORSTATIC: {
    // 让地址栏/按钮底色跟随工具栏背景，观感统一
    HDC hdc = (HDC)wp;
    SetBkMode(hdc, TRANSPARENT);
    SetTextColor(hdc, RGB(50, 50, 50));
    static HBRUSH bg = CreateSolidBrush(RGB(245, 246, 248));
    return (LRESULT)bg;
  }
  default:
    return DefWindowProcW(hwnd, msg, wp, lp);
  }
  return 0;
}

// ── 与左侧"执行步骤"卡片对齐：从 SPA(左面板)实测卡片矩形，据此摆右面板，
//    比写死偏移更准，避免"看着没对齐"。
ICoreWebView2 *g_leftWebview = nullptr; // 左面板 SPA 的 webview，用于测量布局
RECT g_cardRect{};                       // 左"执行步骤"卡片相对视口(≈客户区)的矩形
bool g_alignValid = false;               // 是否已测量到有效卡片矩形
bool g_measurePending = false;

// 从 ExecuteScript 返回的 JSON 里取数值字段
bool json_num(const std::wstring &s, const wchar_t *key, double &out) {
  std::wstring k = key;
  k += L"\":";
  size_t p = s.find(k);
  if (p == std::wstring::npos) return false;
  p += k.size();
  size_t e = p;
  while (e < s.size() && s[e] != L',' && s[e] != L'}' && s[e] != L']') e++;
  out = _wtof(s.substr(p, e - p).c_str());
  return true;
}

// ExecuteScript 完成回调：解析卡片矩形并据此对齐右面板
class AlignHandler : public ICoreWebView2ExecuteScriptCompletedHandler {
 public:
  AlignHandler() : ref_(1) {}
  STDMETHOD(QueryInterface)(REFIID, void **ppv) override {
    // 仅作为 WebView2 内部一次性回调使用：任意接口都返回自身即可，避免引入 IID_IUnknown 链接依赖
    *ppv = this; AddRef(); return S_OK;
  }
  STDMETHOD_(ULONG, AddRef)(void) override { return (ULONG)InterlockedIncrement(&ref_); }
  STDMETHOD_(ULONG, Release)(void) override {
    ULONG r = (ULONG)InterlockedDecrement(&ref_);
    if (r == 0) delete this;
    return r;
  }
  STDMETHOD(Invoke)(HRESULT, LPCWSTR result) override {
    g_measurePending = false;
    if (result) {
      std::wstring s(result);
      double top = 0, left = 0, right = 0, bottom = 0;
      if (json_num(s, L"top", top) && json_num(s, L"bottom", bottom) &&
          json_num(s, L"left", left) && json_num(s, L"right", right) &&
          bottom > top && right > left) {
        g_cardRect.left = (int)left;  g_cardRect.top = (int)top;
        g_cardRect.right = (int)right; g_cardRect.bottom = (int)bottom;
        g_alignValid = true;
        if (g_hwnd) layout_panes(g_hwnd);
      }
    }
    return S_OK;
  }
 private:
  LONG ref_;
};

// 请求一次异步测量：在左面板 SPA 里找 .glass 中含"执行步骤"的卡片，取 getBoundingClientRect
void request_align_measure() {
  if (!g_leftWebview || !g_rightVisible || g_measurePending) return;
  // \u6267\u884c\u6b65\u9aa4 = "执行步骤"
  std::wstring js =
      L"(()=>{const c=[...document.querySelectorAll('div.glass')]"
      L".find(e=>(e.textContent||'').indexOf('\u6267\u884c\u6b65\u9aa4')!==-1);"
      L"if(!c)return null;const r=c.getBoundingClientRect();"
      L"return{top:r.top,left:r.left,right:r.right,bottom:r.bottom};})()";
  g_measurePending = true;
  g_leftWebview->ExecuteScript(js.c_str(), new AlignHandler());
}

// ── 点击 target=_blank 等新开窗口的链接：一律改在当前面板内跳转，避免冒出独立新窗口 ──
class NewWindowHandler : public ICoreWebView2NewWindowRequestedEventHandler {
 public:
  NewWindowHandler() : ref_(1) {}
  STDMETHOD(QueryInterface)(REFIID, void **ppv) override { *ppv = this; AddRef(); return S_OK; }
  STDMETHOD_(ULONG, AddRef)(void) override { return (ULONG)InterlockedIncrement(&ref_); }
  STDMETHOD_(ULONG, Release)(void) override {
    ULONG r = (ULONG)InterlockedDecrement(&ref_);
    if (r == 0) delete this;
    return r;
  }
  STDMETHOD(Invoke)(ICoreWebView2 *, ICoreWebView2NewWindowRequestedEventArgs *args) override {
    // 可靠地让点开的链接在当前面板内跳转：取消新建窗口 → 自己把当前 webview 导航过去 → 标记已处理。
    if (!args) return S_OK;
    LPWSTR uri = nullptr;
    args->get_Uri(&uri);
    args->put_NewWindow(FALSE);
    if (uri && g_webview) {
      g_webview->Navigate(uri);
      CoTaskMemFree(uri);
      args->put_Handled(TRUE); // 已在我们自己的面板里导航，阻止默认新开窗口
    } else {
      if (uri) CoTaskMemFree(uri);
    }
    return S_OK;
  }
 private:
  LONG ref_;
};

static LRESULT CALLBACK ParentWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
  switch (msg) {
  case WM_SIZE:
    g_alignValid = false; // 窗口尺寸变了，卡片位置要重新量，先用兜底布局过渡
    layout_panes(hwnd);
    break;
  case WM_TIMER:
    if (wp == 1) {
      // 已挂起时不去读地址：避免为了同步地址栏而无谓唤醒浏览器进程
      if (!g_rightSuspended) update_url_bar(); // 定时同步地址栏到真实地址
      request_align_measure(); // 定时对齐右面板到左"执行步骤"卡片
      return 0;
    }
    if (wp == 2) {
      manage_right_memory(); // 右面板空闲内存管理（挂起 / 定期刷新）
      return 0;
    }
    break;
  case WM_GETMINMAXINFO: {
    auto *mmi = reinterpret_cast<MINMAXINFO *>(lp);
    mmi->ptMinTrackSize.x = 900;
    mmi->ptMinTrackSize.y = 560;
    break;
  }
  case WM_DUO_SHOW_RIGHT:
    if (g_rightVisible != (wp != 0)) {
      g_rightVisible = (wp != 0);
      layout_panes(hwnd);
    }
    g_lastAwake = GetTickCount64();
    g_refreshing = false;
    if (g_rightVisible) {
      ensure_right_loaded(); // 懒加载：用户真要看真浏览器时才加载页面
      right_resume();        // 唤醒渲染进程（此前离开时被挂起过）
    } else if (!g_agentActive) {
      right_suspend(); // 用户离开：立刻挂起，页面脚本停跑，不再在后台空转涨内存
    }
    break;
  case WM_DUO_AGENT_ACTIVE:
    g_agentActive = (wp != 0);
    if (g_agentActive) {
      ensure_right_loaded(); // 懒加载：智能体要操作真浏览器时才加载页面
      right_resume();        // 挂起状态下 CDP 驱动不了页面，必须先唤醒
      g_lastAwake = GetTickCount64();
      g_refreshing = false;
    } else if (!g_rightVisible) {
      right_suspend(); // 接入结束且用户没在看 → 交还给省内存状态
    }
    break;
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

namespace {
// 布局：SPA(左面板)铺满整窗，右面板真浏览器浮在右侧内容区（替换原预览）；
// 不显示时右面板隐藏，SPA 独占全窗（与原来页面一致）
void layout_panes(HWND parent) {
  RECT rc{};
  GetClientRect(parent, &rc);
  const int w = rc.right, h = rc.bottom;

  // SPA 永远铺满整窗（顶栏横跨全宽、侧边栏在原位）
  if (g_leftPane) {
    MoveWindow(g_leftPane, 0, 0, w, h, TRUE);
    if (g_leftWv) {
      HWND wv = static_cast<HWND>(
          webview_get_native_handle(g_leftWv, YARAFLOW_HANDLE_UI_WIDGET));
      if (wv) MoveWindow(wv, 0, 0, w, h, TRUE);
    }
  }

  if (g_rightVisible) {
    // 优先用实测的左侧"执行步骤"卡片矩形精确对齐；没测到或有误时退回兜底偏移
    int ox, oy, ow, oh;
    if (g_alignValid && g_cardRect.top > 0 &&
        g_cardRect.bottom > g_cardRect.top + 60) {
      ox = g_cardRect.right + 14;              // 卡右缘往右一点，不遮左侧卡片
      oy = g_cardRect.top;                      // 上缘对齐卡片上缘
      oh = g_cardRect.bottom - g_cardRect.top;  // 高度对齐卡片高度
      ow = w - ox - 14;
      if (ow < 80) ow = 80;
    } else {
      ox = (int)(w * 0.46);
      oy = 96;
      const int bottomGap = 40;
      ow = w - ox - 14;
      oh = h - oy - bottomGap;
    }
    ShowWindow(g_rightPane, SW_SHOW);
    MoveWindow(g_rightPane, ox, oy, ow, oh, TRUE);
    // 把右面板和里面的 webview 控件置顶，避免被左面板 SPA 的窗口抢走点击/输入
    SetWindowPos(g_rightPane, HWND_TOP, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE);
    if (g_rightWv) {
      HWND wv = static_cast<HWND>(
          webview_get_native_handle(g_rightWv, YARAFLOW_HANDLE_UI_WIDGET));
      if (wv) SetWindowPos(wv, HWND_TOP, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE);
    }
    // 圆角区域：四角裁剪成圆角，与左侧操作卡片(rounded-2xl=16px)观感一致
    {
      HRGN rgn = CreateRoundRectRgn(0, 0, ow + 1, oh + 1, 16, 16);
      if (rgn && !SetWindowRgn(g_rightPane, rgn, TRUE)) DeleteObject(rgn);
    }
    layout_browser_pane();
  } else {
    ShowWindow(g_rightPane, SW_HIDE);
  }
}
} // namespace

namespace {
HWND create_pane(HINSTANCE hInst, HWND parent, LPCWSTR cls) {
  return CreateWindowExW(WS_EX_CONTROLPARENT, cls, nullptr,
                         WS_CHILD | WS_VISIBLE | WS_CLIPSIBLINGS, 0, 0, 0, 0,
                         parent, nullptr, hInst, nullptr);
}
} // namespace

extern "C" {

// 跨线程安全：从任意 goroutine 调用，向父窗口投递显示/隐藏右面板的消息
void native_duo_set_browser_visible(int visible) {
  if (g_hwnd) PostMessageW(g_hwnd, WM_DUO_SHOW_RIGHT, visible ? 1 : 0, 0);
}

// 跨线程安全：智能体接入/结束右面板真浏览器时通知宿主。
// 接入期间宿主必须保持右面板唤醒（挂起状态下 CDP 驱动不了页面）；
// 接入结束且用户没在看时，宿主会重新挂起它，避免后台空转涨内存。
void native_duo_set_agent_active(int active) {
  if (g_hwnd) PostMessageW(g_hwnd, WM_DUO_AGENT_ACTIVE, active ? 1 : 0, 0);
}

// 返回距用户最后一次操作右侧真浏览器过去了多少毫秒；-1 表示从未检测到用户输入。
// 供 Go 侧判断"用户是否正在手动接管"（例如 <3000ms 视为操作中），智能体据此让位。
long long native_duo_user_idle_ms(void) {
  if (g_userInputTick == 0) return -1;
  return (long long)(GetTickCount64() - g_userInputTick);
}

int native_duo_host_run(const char *leftURL, const char *rightURL) {
  CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED);
  ensure_font();

  // 右面板默认页只记下来、启动时暂不导航：改成懒加载，
  // 避免没人用的时候一个重页面在后台空转（见 g_rightURL 附近的实测说明）
  g_rightURL = rightURL ? rightURL : "https://cn.bing.com";
  g_lastAwake = GetTickCount64();

  HINSTANCE hInst = GetModuleHandleW(nullptr);

  // 右面板（含工具栏+浏览器宿主）窗口类
  WNDCLASSEXW rightWc{};
  rightWc.cbSize = sizeof(rightWc);
  rightWc.hInstance = hInst;
  rightWc.lpszClassName = RIGHT_CLASS;
  rightWc.lpfnWndProc = RightPaneWndProc;
  rightWc.hbrBackground = (HBRUSH)COLOR_WINDOW;
  RegisterClassExW(&rightWc);

  // 工具栏窗口类（浅色底，和按钮/页面协调）
  WNDCLASSEXW tbarWc{};
  tbarWc.cbSize = sizeof(tbarWc);
  tbarWc.hInstance = hInst;
  tbarWc.lpszClassName = TOOLBAR_CLASS;
  tbarWc.lpfnWndProc = ToolbarWndProc;
  tbarWc.hbrBackground = (HBRUSH)CreateSolidBrush(RGB(241, 242, 244));
  RegisterClassExW(&tbarWc);

  WNDCLASSEXW wc{};
  wc.cbSize = sizeof(wc);
  wc.hInstance = hInst;
  wc.lpszClassName = PARENT_CLASS;
  wc.lpfnWndProc = ParentWndProc;
  wc.hCursor = LoadCursorW(nullptr, (LPCWSTR)IDC_ARROW);
  wc.hbrBackground = (HBRUSH)(COLOR_WINDOW + 1);
  // 从程序资源加载窗口图标（icon.syso 资源 ID 1），让标题栏显示程序图标而非空白
  wc.hIcon = LoadIconW(hInst, MAKEINTRESOURCEW(1));
  wc.hIconSm = LoadIconW(hInst, MAKEINTRESOURCEW(1));
  RegisterClassExW(&wc);

  g_hwnd = CreateWindowExW(0, PARENT_CLASS,
                           L"YaraFlow",
                           WS_OVERLAPPEDWINDOW, CW_USEDEFAULT, CW_USEDEFAULT,
                           1280, 800, nullptr, nullptr, hInst, nullptr);
  if (!g_hwnd) { CoUninitialize(); return 1; }
  ShowWindow(g_hwnd, SW_SHOW);
  UpdateWindow(g_hwnd);

  g_leftPane = create_pane(hInst, g_hwnd, L"STATIC");

  // 右面板：工具栏 + 浏览器宿主（不加 WS_EX_CLIENTEDGE，配合下方圆角区域，观感与左侧操作卡片一致）
  g_rightPane = CreateWindowExW(WS_EX_CONTROLPARENT,
                                RIGHT_CLASS, nullptr,
                                WS_CHILD | WS_VISIBLE | WS_CLIPSIBLINGS,
                                0, 0, 0, 0, g_hwnd, nullptr, hInst, nullptr);
  g_toolbar = CreateWindowExW(0, TOOLBAR_CLASS, nullptr,
                              WS_CHILD | WS_VISIBLE | WS_CLIPSIBLINGS,
                              0, 0, 0, 0, g_rightPane, nullptr, hInst, nullptr);
  g_browserHost = create_pane(hInst, g_rightPane, L"STATIC");

  // 工具栏子控件（地址栏 + 自绘导航按钮）
  g_btnBack = toolbar_child(L"BUTTON", L"", BS_OWNERDRAW, g_toolbar, ID_BTN_BACK);
  g_btnFwd = toolbar_child(L"BUTTON", L"", BS_OWNERDRAW, g_toolbar, ID_BTN_FWD);
  g_btnRefresh = toolbar_child(L"BUTTON", L"", BS_OWNERDRAW, g_toolbar, ID_BTN_REFRESH);
  g_btnHome = toolbar_child(L"BUTTON", L"", BS_OWNERDRAW, g_toolbar, ID_BTN_HOME);
  g_btnDevtools = toolbar_child(L"BUTTON", L"", BS_OWNERDRAW, g_toolbar, ID_BTN_DEVTOOLS);
  g_urlEdit = toolbar_child(L"EDIT", HOME_URL,
                            ES_AUTOHSCROLL | ES_LEFT, g_toolbar, ID_URL_EDIT);
  // 子类化地址栏以捕获回车导航
  if (g_urlEdit)
    g_origUrlEditProc = (WNDPROC)SetWindowLongPtrW(g_urlEdit, GWLP_WNDPROC,
                                                   (LONG_PTR)UrlEditSubclass);

  layout_panes(g_hwnd);

  g_leftWv = webview_create(0, (void *)g_leftPane);
  g_rightWv = webview_create(0, (void *)g_browserHost);
  // 拿左面板 SPA 的 ICoreWebView2，用于脚本实测卡片位置来对齐右面板
  if (g_leftWv) {
    ICoreWebView2Controller *lctrl = (ICoreWebView2Controller *)webview_get_native_handle(
        g_leftWv, YARAFLOW_HANDLE_BROWSER_CONTROLLER);
    if (lctrl) lctrl->get_CoreWebView2(&g_leftWebview);
  }
  layout_panes(g_hwnd);

  if (g_leftWv)
    webview_navigate(g_leftWv, leftURL ? leftURL : "about:blank");
  if (g_rightWv) {
    // 拿到 ICoreWebView2 用于导航/后退/前进/刷新，并拦截新窗口请求在当前面板内跳转
    ICoreWebView2Controller *controller =
        (ICoreWebView2Controller *)webview_get_native_handle(
            g_rightWv, YARAFLOW_HANDLE_BROWSER_CONTROLLER);
    if (controller) {
      controller->get_CoreWebView2(&g_webview);
      if (g_webview) {
        EventRegistrationToken tok{};
        g_webview->add_NewWindowRequested(new NewWindowHandler(), &tok);
      }
    }
    // 懒加载：这里刻意不导航右面板。原来启动就导航默认页，导致用户从没进过
    // "浏览器代理"页时，重页面也在后台空转一整天（实测单个 renderer 涨到 7.7GB）。
    // 真正的加载时机改到：用户进代理页（WM_DUO_SHOW_RIGHT）或智能体接入（WM_DUO_AGENT_ACTIVE）。
  }
  layout_panes(g_hwnd);

  // 定时让地址栏跟随真实页面地址（约 0.4s 一次）
  SetTimer(g_hwnd, 1, 400, nullptr);
  // 右面板空闲内存管理：隐藏即挂起、空闲满 30 分钟刷新一次（回到干净基线）
  SetTimer(g_hwnd, 2, (UINT_PTR)RIGHT_MEM_TIMER_MS, nullptr);

  MSG msg{};
  while (GetMessageW(&msg, nullptr, 0, 0) > 0) {
    // 用户真实输入检测：若消息落在右侧真浏览器面板（或其 webview 子窗口）内，
    // 记录"用户此刻正在手动接管"的时间戳。CDP 注入的输入不经过消息循环，
    // 因此这里只统计真人操作，智能体据此让位暂停。
    if (is_user_input_msg(msg.message) && g_rightPane &&
        (msg.hwnd == g_rightPane || IsChild(g_rightPane, msg.hwnd))) {
      g_userInputTick = GetTickCount64();
    }
    TranslateMessage(&msg);
    DispatchMessageW(&msg);
  }

  if (g_webview) { g_webview->Release(); g_webview = nullptr; }
  if (g_leftWebview) { g_leftWebview->Release(); g_leftWebview = nullptr; }
  if (g_leftWv) webview_destroy(g_leftWv);
  if (g_rightWv) webview_destroy(g_rightWv);
  g_leftWv = g_rightWv = nullptr;
  // 复位内存治理状态：万一宿主被再次拉起（新窗口），不能继承上一轮的挂起/刷新标记
  g_rightLoaded = false;
  g_rightSuspended = false;
  g_agentActive = false;
  g_refreshing = false;
  if (g_uiFont) { DeleteObject(g_uiFont); g_uiFont = nullptr; }
  CoUninitialize();
  return 0;
}

} // extern "C"