//go:build !darwin || !cgo

package brokervault

// LogProviderFailure needs the macOS system log.
func LogProviderFailure(string) {}
