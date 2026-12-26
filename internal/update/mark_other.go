//go:build !windows && !darwin

package update

func markInternet(string) error { return invalid }
