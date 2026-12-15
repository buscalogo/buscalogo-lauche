//go:build !unix

package ca

// EnsureCertutil — sem NSS/certutil fora de Unix.
func EnsureCertutil(_ systemAppender) error { return nil }
