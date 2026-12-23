package main

import (
	"runtime/debug"
	"strings"
)

// version is set at release time with -ldflags "-X main.version=vX.Y.Z".
var version = "dev"

func currentVersion() string {
	moduleVersion := ""
	revision := ""
	if info, ok := debug.ReadBuildInfo(); ok {
		moduleVersion = info.Main.Version
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" {
				revision = setting.Value
				break
			}
		}
	}
	return resolveVersion(version, moduleVersion, revision)
}

func resolveVersion(embedded, moduleVersion, revision string) string {
	if value := strings.TrimSpace(embedded); value != "" && value != "dev" {
		return value
	}
	if value := strings.TrimSpace(moduleVersion); value != "" && value != "(devel)" {
		return value
	}
	if value := strings.TrimSpace(revision); value != "" {
		if len(value) > 7 {
			value = value[:7]
		}
		return "dev+" + value
	}
	return "dev"
}
