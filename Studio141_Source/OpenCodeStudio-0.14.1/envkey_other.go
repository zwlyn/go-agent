//go:build !windows

package main

func persistentEnvKey(name string) (string, string) { return "", "" }
