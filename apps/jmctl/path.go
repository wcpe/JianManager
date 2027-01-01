package main

// persistInstallRootOnUserPath is implemented per platform. It changes only
// the current user's persistent PATH and must be idempotent.
var persistInstallRoot = persistInstallRootOnUserPath

func configureInstalledPath(root string) error {
	return persistInstallRoot(root)
}
