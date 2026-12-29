//go:build !linux

package daemon

func memoryBaseline(string) MemoryBaseline   { return MemoryBaseline{} }
func InspectOOM(PIDRecord) (OOMRecord, bool) { return OOMRecord{}, false }
