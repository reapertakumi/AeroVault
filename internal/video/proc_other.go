//go:build !linux

package video

import "os/exec"

func stepAside(*exec.Cmd) {}
func started(int)         {}
func killed(error) bool   { return false }

func hold(int, float64, <-chan struct{}) {}
