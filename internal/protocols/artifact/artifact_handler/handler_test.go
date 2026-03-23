package artifact_handler

import (
	"testing"
)

// TestParsePath verifies that parsePath correctly splits artifact paths into
// name, version, and filename components.
func TestParsePath(t *testing.T) {
	cases := []struct {
		path     string
		name     string
		version  string
		filename string
		ok       bool
	}{
		// simple name
		{
			path:     "mytool/1.0.0/mytool.tar.gz",
			name:     "mytool",
			version:  "1.0.0",
			filename: "mytool.tar.gz",
			ok:       true,
		},
		// org-prefixed name
		{
			path:     "myorg/mytool/1.0.0/mytool.tar.gz",
			name:     "myorg/mytool",
			version:  "1.0.0",
			filename: "mytool.tar.gz",
			ok:       true,
		},
		// deeply nested name
		{
			path:     "team/project/component/2.3.4/component-2.3.4.zip",
			name:     "team/project/component",
			version:  "2.3.4",
			filename: "component-2.3.4.zip",
			ok:       true,
		},
		// semver with pre-release
		{
			path:     "myorg/mytool/1.0.0-beta.1/mytool.tar.gz",
			name:     "myorg/mytool",
			version:  "1.0.0-beta.1",
			filename: "mytool.tar.gz",
			ok:       true,
		},
		// too few segments (only name/version, no filename)
		{
			path: "myorg/1.0.0",
			ok:   false,
		},
		// single segment
		{
			path: "mytool",
			ok:   false,
		},
		// empty path
		{
			path: "",
			ok:   false,
		},
		// empty filename (trailing slash)
		{
			path: "myorg/mytool/1.0.0/",
			ok:   false,
		},
		// empty version (double slash)
		{
			path: "myorg/mytool//mytool.tar.gz",
			ok:   false,
		},
	}

	for _, tc := range cases {
		name, version, filename, ok := parsePath(tc.path)
		if ok != tc.ok {
			t.Errorf("parsePath(%q): ok = %v, want %v", tc.path, ok, tc.ok)
			continue
		}
		if !tc.ok {
			continue
		}
		if name != tc.name {
			t.Errorf("parsePath(%q): name = %q, want %q", tc.path, name, tc.name)
		}
		if version != tc.version {
			t.Errorf("parsePath(%q): version = %q, want %q", tc.path, version, tc.version)
		}
		if filename != tc.filename {
			t.Errorf("parsePath(%q): filename = %q, want %q", tc.path, filename, tc.filename)
		}
	}
}
