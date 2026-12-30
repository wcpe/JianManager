//go:build !windows

package main

import (
	"os"
	"runtime"
	"strconv"
)

func platformDeploymentEvidence() []jmctlExternalEvidence {
	if runtime.GOOS != "linux" {
		return nil
	}
	return append(jmctlSystemdEvidence(), jmctlLinuxProcessEvidence()...)
}

func deploymentIndexOwner() string {
	return strconv.Itoa(os.Geteuid())
}
