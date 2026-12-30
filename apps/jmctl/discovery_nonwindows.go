//go:build !windows

package main

import "runtime"

func platformDeploymentEvidence() []jmctlExternalEvidence {
	if runtime.GOOS != "linux" {
		return nil
	}
	return append(jmctlSystemdEvidence(), jmctlLinuxProcessEvidence()...)
}
