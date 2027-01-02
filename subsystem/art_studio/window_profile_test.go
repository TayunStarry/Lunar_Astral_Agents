package main

import "testing"

func TestCommandLineSwitchValue(t *testing.T) {
	cases := []struct {
		name    string
		cmdline string
		flag    string
		want    string
		wantOK  bool
	}{
		{
			name:    "带引号的值",
			cmdline: `msedge.exe --user-data-dir="D:\a b\profile" --no-first-run`,
			flag:    "--user-data-dir=",
			want:    `D:\a b\profile`,
			wantOK:  true,
		},
		{
			name:    "不带引号的值",
			cmdline: `msedge.exe --user-data-dir=D:\profile --no-first-run`,
			flag:    "--user-data-dir=",
			want:    `D:\profile`,
			wantOK:  true,
		},
		{
			name:    "位于行首",
			cmdline: `--type=renderer --lang=zh-CN`,
			flag:    "--type=",
			want:    "renderer",
			wantOK:  true,
		},
		{
			name:    "不匹配其它参数值内的子串",
			cmdline: `msedge.exe --app=http://x/?q=--user-data-dir=D:\fake --user-data-dir=D:\real`,
			flag:    "--user-data-dir=",
			want:    `D:\real`,
			wantOK:  true,
		},
		{
			name:    "命中第一个真实开关",
			cmdline: `msedge.exe --user-data-dir="D:\one" --x=1 --user-data-dir="D:\two"`,
			flag:    "--user-data-dir=",
			want:    `D:\one`,
			wantOK:  true,
		},
		{
			name:    "大小写不敏感",
			cmdline: `msedge.exe --USER-DATA-DIR="D:\one"`,
			flag:    "--user-data-dir=",
			want:    `D:\one`,
			wantOK:  true,
		},
		{
			name:    "缺失返回 false",
			cmdline: `msedge.exe --no-startup-window --win-session-start`,
			flag:    "--user-data-dir=",
			wantOK:  false,
		},
		{
			name:    "值带空格的引号边界",
			cmdline: `msedge.exe --user-data-dir="D:\My Profile\art studio" --disable-background-mode`,
			flag:    "--user-data-dir=",
			want:    `D:\My Profile\art studio`,
			wantOK:  true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := commandLineSwitchValue(tc.cmdline, tc.flag)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("commandLineSwitchValue(%q, %q) = (%q, %v)，期望 (%q, %v)", tc.cmdline, tc.flag, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestIsProfileBrowserMainProcess(t *testing.T) {
	profile := `D:\Lunar_Astral_Agents\local_data\cache\art_studio\browser-profile`
	cases := []struct {
		name    string
		cmdline string
		want    bool
	}{
		{
			name:    "Edge compat relaunch 后的主进程（引号路径）",
			cmdline: `"C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe" --app=http://127.0.0.1:37890/ --window-size=1480,940 --user-data-dir="D:\Lunar_Astral_Agents\local_data\cache\art_studio\browser-profile" --no-first-run --no-default-browser-check --disable-features=Translate,msEdgeTranslate --disable-background-mode --edge-skip-compat-layer-relaunch`,
			want:    true,
		},
		{
			name:    "初始启动器（无引号路径）",
			cmdline: `msedge.exe --app=http://127.0.0.1:37890/ --window-size=1480,940 --user-data-dir=D:\Lunar_Astral_Agents\local_data\cache\art_studio\browser-profile --no-first-run`,
			want:    true,
		},
		{
			name:    "渲染器子进程不算主进程",
			cmdline: `msedge.exe --type=renderer --user-data-dir="D:\Lunar_Astral_Agents\local_data\cache\art_studio\browser-profile" --lang=zh-CN --app=http://127.0.0.1:37890/`,
			want:    false,
		},
		{
			name:    "crashpad 子进程不算主进程",
			cmdline: `msedge.exe --type=crashpad-handler --user-data-dir=D:\Lunar_Astral_Agents\local_data\cache\art_studio\browser-profile /prefetch:4`,
			want:    false,
		},
		{
			name:    "用户默认 profile 的 Edge 进程不算",
			cmdline: `"C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe" --no-startup-window --win-session-start`,
			want:    false,
		},
		{
			name:    "同前缀的其它目录不算",
			cmdline: `msedge.exe --user-data-dir="D:\Lunar_Astral_Agents\local_data\cache\art_studio\browser-profile-old"`,
			want:    false,
		},
		{
			name:    "用户个人资料目录不算",
			cmdline: `msedge.exe --user-data-dir="C:\Users\someone\AppData\Local\Microsoft\Edge\User Data"`,
			want:    false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isProfileBrowserMainProcess(tc.cmdline, profile); got != tc.want {
				t.Fatalf("isProfileBrowserMainProcess = %v，期望 %v（cmdline=%s）", got, tc.want, tc.cmdline)
			}
		})
	}
}

func TestSameProfileDir(t *testing.T) {
	profile := `D:\Lunar_Astral_Agents\local_data\cache\art_studio\browser-profile`
	if !sameProfileDir(profile, profile) {
		t.Fatal("同一路径应相等")
	}
	if isWindowsPathMode() {
		if !sameProfileDir(`D:\Lunar_Astral_Agents\local_data\cache\art_studio\browser-profile\`, profile) {
			t.Fatal("末尾多余分隔符应视为同一路径")
		}
		if !sameProfileDir(`d:\lunar_astral_agents\LOCAL_DATA\cache\art_studio\browser-profile`, profile) {
			t.Fatal("大小写不同的同一路径应相等")
		}
		if !sameProfileDir(`D:/Lunar_Astral_Agents/local_data/cache/art_studio/browser-profile`, profile) {
			t.Fatal("斜杠方向不同的同一路径应相等")
		}
	}
	if sameProfileDir(`D:\Lunar_Astral_Agents\local_data\cache\art_studio`, profile) {
		t.Fatal("父目录不应视为同一路径")
	}
}
