//go:build !windows

package main

import (
	"os"
	"time"
)

func runningProgramProcesses(targets []string) ([]procInfo, error) { return nil, nil }
func terminateProcessTree(roots []int, grace time.Duration) []int  { return roots }
func pidAlive(pid int) bool                                        { return false }
func consoleHandles() (in *os.File, out *os.File)                  { return nil, nil }
