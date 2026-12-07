//go:build !portable

package main

// Source and container installations supply paths to their installed assets.
func configureInstallation() error { return nil }

func withInstallationAssets(run func() error) error { return run() }
