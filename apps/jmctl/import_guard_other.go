//go:build !linux && !windows

package main

func checkLegacyServices(string) error { return ErrServiceUnsupported }
