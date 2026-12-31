//go:build !linux

package daemon

func LegacyMemoryMaxMB(PIDRecord) int64 { return 0 }
