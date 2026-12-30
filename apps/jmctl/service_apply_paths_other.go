//go:build !linux && !windows

package main

func validateServicePathPolicy(ServiceRegistrationPlan, bool) error { return ErrServiceUnsupported }
