package cli

import "testing"

func TestShaMatches_NotTheTagsOfSourcesThatAreNoCommit(t *testing.T) {
	for tag, want := range map[string]bool{
		"9f2c1ab4d5e6":                       true,
		"9f2c1ab4d5e6-dirty-20261217T120000": false,
		"20261217T120000":                    false,
	} {
		if got := shaMatches(tag, tag[:7]); got != want {
			t.Errorf("%s: %v, want %v", tag, got, want)
		}
	}
}
