//go:build !darwin && !linux

package github

func nativeExecutableMagic([4]byte) bool { return false }
