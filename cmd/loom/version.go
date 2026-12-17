package main

import (
	"fmt"
	"io"
	"runtime/debug"
	"strings"
)

// These build constants are set by release ldflags and never changed at
// runtime. A plain `go build` falls back to Go's embedded VCS metadata.
var (
	version = "dev"
	commit  = ""
	date    = ""
)

// buildIdentity describes the version, commit, and build date reported by the
// binary and logged at startup.
type buildIdentity struct {
	Version string
	Commit  string
	Date    string
}

// currentBuildIdentity resolves the running binary's identity from ldflags and
// embedded Go build information.
func currentBuildIdentity() buildIdentity {
	info, _ := debug.ReadBuildInfo()
	return resolveBuildIdentity(version, commit, date, info)
}

// resolveBuildIdentity combines stamped values with Go's embedded VCS settings.
// Stamped values win, dirty source is marked once, and a missing build date
// stays "unknown" because vcs.time is the commit time, not the build time.
func resolveBuildIdentity(
	stampedVersion string,
	stampedCommit string,
	stampedDate string,
	info *debug.BuildInfo,
) buildIdentity {
	id := buildIdentity{
		Version: stampedVersion,
		Commit:  stampedCommit,
		Date:    stampedDate,
	}

	dirty := false
	if info != nil {
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				if id.Commit == "" {
					id.Commit = setting.Value
				}
			case "vcs.modified":
				dirty = setting.Value == "true"
			}
		}

		if (id.Version == "" || id.Version == "dev") &&
			info.Main.Version != "" &&
			info.Main.Version != "(devel)" {
			id.Version = info.Main.Version
		}
	}

	if id.Version == "" || id.Version == "dev" {
		id.Version = "dev"
		if id.Commit != "" && id.Commit != "unknown" {
			short := id.Commit
			if len(short) > 12 {
				short = short[:12]
			}
			id.Version += "+" + short
		}
	}

	_, metadata, _ := strings.Cut(id.Version, "+")
	if dirty && !strings.Contains("."+metadata+".", ".dirty.") {
		if strings.Contains(id.Version, "+") {
			id.Version += ".dirty"
		} else {
			id.Version += "+dirty"
		}
	}

	if id.Commit == "" {
		id.Commit = "unknown"
	}
	if id.Date == "" {
		// vcs.time is a commit timestamp, not a build timestamp. Never label it
		// as the time this executable was built.
		id.Date = "unknown"
	}

	return id
}

// writeVersion writes the multi-line version report used by `loom version`.
func writeVersion(out io.Writer, id buildIdentity, goVersion, platform string) error {
	_, err := fmt.Fprintf(
		out,
		"loom %s\ncommit: %s\nbuilt: %s\ngo: %s\nplatform: %s\n",
		id.Version,
		id.Commit,
		id.Date,
		goVersion,
		platform,
	)
	if err != nil {
		return fmt.Errorf("version: write output: %w", err)
	}
	return nil
}
