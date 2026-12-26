//go:build !windows

package main

// The borderless window exists on Windows only; elsewhere the browser is used.
func setupOutput(string)            {}
func alert(string)                  {}
func runWindow(string, string) bool { return false }
