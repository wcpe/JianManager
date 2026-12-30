package main

import "github.com/wcpe/JianManager/internal/platform/mcbotimage"

var errMcbotPlatform = mcbotimage.ErrPlatform

func validateMcbotImage(path string) error {
	return mcbotimage.Validate(path)
}

func digestMcbotImage(path string) (string, error) {
	return mcbotimage.Digest(path)
}
