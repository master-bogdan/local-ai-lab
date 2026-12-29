//go:build windows

package state

// fileIdentity always reports "" on Windows: the platform exposes no stable
// file index identity, so cleanup fails closed and never removes files.
// Windows is permanently excluded from this milestone.
func fileIdentity(string) string { return "" }
