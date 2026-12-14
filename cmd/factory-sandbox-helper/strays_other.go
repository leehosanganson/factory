//go:build !linux

package main

// The sandbox runs Linux; elsewhere the helper builds for its unit tests only,
// and leaves processes to the operating system.

func becomeSubreaper() error { return nil }

func stopStrays() error { return nil }
