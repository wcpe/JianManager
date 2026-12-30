//go:build !linux && !windows

package main

func validateServicePathPolicy(ServiceRegistrationPlan, servicePathPolicy) error {
	return ErrServiceUnsupported
}
