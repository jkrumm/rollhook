package docker

import "testing"

func TestPlatformName(t *testing.T) {
	for _, tc := range []struct{ os, arch, want string }{
		{"linux", "amd64", "linux/amd64"},
		{"linux", "x86_64", "linux/amd64"},
		{"linux", "aarch64", "linux/arm64"},
		{"linux", "arm64", "linux/arm64"},
		{"", "arm64", ""},
		{"linux", "", ""},
	} {
		if got := platformName(tc.os, tc.arch); got != tc.want {
			t.Errorf("platformName(%q, %q) = %q, want %q", tc.os, tc.arch, got, tc.want)
		}
	}
}
