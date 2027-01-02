//go:build jmctl_logs && jmctl_full

package main

import _ "embed"

//go:embed approved-log-package
var guidedArchive []byte

func init() { embeddedLogs = guidedArchive }
