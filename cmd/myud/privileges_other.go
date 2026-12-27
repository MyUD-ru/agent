//go:build !linux

package main

func isRoot() bool {
	return false
}
