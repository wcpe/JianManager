//go:build !windows

package main

func inspectSCMRegistration(string) (scmRegistration, error) {
	return scmRegistration{}, ErrServiceUnsupported
}
func setSCMRecovery(ServiceRegistrationPlan) error { return ErrServiceUnsupported }
