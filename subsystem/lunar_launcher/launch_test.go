package main

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestBuildLaunchCommand(t *testing.T) {
	cases := []struct {
		name   string
		target string
		want   []string
	}{
		{
			name:   "exe 直接创建进程",
			target: `C:\Program Files\Demo\app.exe`,
			want:   []string{`C:\Program Files\Demo\app.exe`},
		},
		{
			name:   "bat 走 cmd /c call",
			target: `D:\scripts\init_env.bat`,
			want:   []string{"cmd", "/c", "call", `D:\scripts\init_env.bat`},
		},
		{
			name:   "cmd 大写扩展名",
			target: `D:\scripts\init_env.CMD`,
			want:   []string{"cmd", "/c", "call", `D:\scripts\init_env.CMD`},
		},
		{
			name:   "ps1 走 powershell -File",
			target: `D:\scripts\tray.ps1`,
			want: []string{"powershell", "-NoProfile", "-ExecutionPolicy", "Bypass",
				"-File", `D:\scripts\tray.ps1`},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cmd := buildLaunchCommand(c.target)
			if !reflect.DeepEqual(cmd.Args, c.want) {
				t.Errorf("参数构造错误:\n got %v\nwant %v", cmd.Args, c.want)
			}
			if wantDir := filepath.Dir(c.target); cmd.Dir != wantDir {
				t.Errorf("工作目录错误: got %s want %s", cmd.Dir, wantDir)
			}
		})
	}
}
