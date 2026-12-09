//go:build !windows

package main

// enableVT: Unix terminals understand ANSI escape codes already.
func enableVT() bool { return true }
