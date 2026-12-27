package main

// ==== 版本管理器自身路径 ====

import "os"

func selfPath() string {
	if exe, err := os.Executable(); err == nil {
		return exe
	}
	return ""
}
