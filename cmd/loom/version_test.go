package main

import (
	"bytes"
	"errors"
	"io"
	"runtime/debug"
	"testing"
)

func TestBuildIdentityReleaseAndDevelopmentFallbacks(t *testing.T) {
	vcs := []debug.BuildSetting{
		{Key: "vcs.revision", Value: "abcdef0123456789abcdef0123456789abcdef01"},
		{Key: "vcs.time", Value: "2026-10-01T12:00:00Z"},
		{Key: "vcs.modified", Value: "false"},
	}

	dirty := append(
		append([]debug.BuildSetting(nil), vcs...),
		debug.BuildSetting{Key: "vcs.modified", Value: "true"},
	)

	info := func(module string, settings ...debug.BuildSetting) *debug.BuildInfo {
		return &debug.BuildInfo{
			Main:     debug.Module{Version: module},
			Settings: settings,
		}
	}

	cases := []struct {
		name                  string
		version, commit, date string
		info                  *debug.BuildInfo
		want                  buildIdentity
	}{
		{
			name:    "release",
			version: "v1.2.3",
			commit:  "release-sha",
			date:    "2026-11-27T08:00:00Z",
			info:    info("(devel)", vcs...),
			want:    buildIdentity{"v1.2.3", "release-sha", "2026-11-27T08:00:00Z"},
		},
		{
			name:    "local clean",
			version: "dev",
			info:    info("(devel)", vcs...),
			want: buildIdentity{
				"dev+abcdef012345",
				"abcdef0123456789abcdef0123456789abcdef01",
				"unknown",
			},
		},
		{
			name:    "local dirty",
			version: "dev",
			info:    info("(devel)", dirty...),
			want: buildIdentity{
				"dev+abcdef012345.dirty",
				"abcdef0123456789abcdef0123456789abcdef01",
				"unknown",
			},
		},
		{
			name:    "archive",
			version: "dev",
			info:    nil,
			want:    buildIdentity{"dev", "unknown", "unknown"},
		},
		{
			name:    "module install",
			version: "dev",
			info:    info("v1.2.3"),
			want:    buildIdentity{"v1.2.3", "unknown", "unknown"},
		},
		{
			name:    "dirty module",
			version: "",
			info:    info("v1.2.3", dirty...),
			want: buildIdentity{
				"v1.2.3+dirty",
				"abcdef0123456789abcdef0123456789abcdef01",
				"unknown",
			},
		},
		{
			name:    "partial linker metadata",
			version: "",
			commit:  "1234567",
			date:    "2026-11-27T08:00:00Z",
			info:    nil,
			want:    buildIdentity{"dev+1234567", "1234567", "2026-11-27T08:00:00Z"},
		},
		{
			name:    "explicit release on dirty source",
			version: "v1.2.3",
			info:    info("(devel)", dirty...),
			want: buildIdentity{
				"v1.2.3+dirty",
				"abcdef0123456789abcdef0123456789abcdef01",
				"unknown",
			},
		},
		{
			name:    "Go generated dirty pseudo version",
			version: "dev",
			info:    info("v0.0.0-20261127071238-35f80f1f369e+dirty", dirty...),
			want: buildIdentity{
				"v0.0.0-20261127071238-35f80f1f369e+dirty",
				"abcdef0123456789abcdef0123456789abcdef01",
				"unknown",
			},
		},
		{
			name:    "stamped already dirty",
			version: "v1.2.3+build.dirty",
			info:    info("(devel)", dirty...),
			want: buildIdentity{
				"v1.2.3+build.dirty",
				"abcdef0123456789abcdef0123456789abcdef01",
				"unknown",
			},
		},
		{
			name:    "snapshot build metadata",
			version: "1.2.3-dev+build",
			info:    info("(devel)", dirty...),
			want: buildIdentity{
				"1.2.3-dev+build.dirty",
				"abcdef0123456789abcdef0123456789abcdef01",
				"unknown",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveBuildIdentity(tc.version, tc.commit, tc.date, tc.info)
			if got != tc.want {
				t.Fatalf("identity = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestVersionOutputAndWriteFailure(t *testing.T) {
	var out bytes.Buffer
	id := buildIdentity{
		Version: "v1.2.3",
		Commit:  "abcdef",
		Date:    "2026-11-27T08:00:00Z",
	}

	if err := writeVersion(&out, id, "go1.25.0", "linux/amd64"); err != nil {
		t.Fatal(err)
	}

	want := "loom v1.2.3\ncommit: abcdef\nbuilt: 2026-11-27T08:00:00Z\ngo: go1.25.0\nplatform: linux/amd64\n"
	if out.String() != want {
		t.Fatalf("output = %q, want %q", out.String(), want)
	}

	if err := writeVersion(versionErrorWriter{}, id, "go1.25.0", "linux/amd64"); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("lost output failure: %v", err)
	}
}

// versionErrorWriter always fails to simulate a broken version output stream.
type versionErrorWriter struct{}

func (versionErrorWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
