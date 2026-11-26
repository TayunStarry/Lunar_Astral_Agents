package lyricsync

// variable.go 装配层注入的模型出口。
//
// engine 不直接发起模型推理：强制对齐与人声分离都由 agents/AudioAligner
// 经 protocol/agentbase 调用原生引擎，装配层把这两个入口挂到这里。

var (
	// AlignFunc 强制对齐出口
	AlignFunc AlignHook
	// SeparateFunc 人声分离出口
	SeparateFunc SeparateHook
)
