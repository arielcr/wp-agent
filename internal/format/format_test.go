package format

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestBytes(t *testing.T) {
	for in, want := range map[int64]string{
		0: "0 B", 999: "999 B", 1000: "1.0 kB", 1500: "1.5 kB", 2400000: "2.4 MB",
		999949: "999.9 kB", 999950: "1.0 MB", 3702784: "3.7 MB", 5e9: "5.0 GB", 2e12: "2.0 TB", 3e15: "3000.0 TB", -5: "0 B",
	} {
		assert.Equal(t, want, Bytes(in), "%d", in)
	}
}

func TestCount(t *testing.T) {
	for _, tc := range []struct {
		n    int
		noun string
		want string
	}{
		{0, "plugin", "0 plugins"},
		{1, "plugin", "1 plugin"},
		{3, "plugin", "3 plugins"},
		{1, "entry", "1 entry"},
		{2, "entry", "2 entries"},
		{2, "day", "2 days"},
	} {
		assert.Equal(t, tc.want, Count(tc.n, tc.noun), "%d %s", tc.n, tc.noun)
	}
}

func TestCut(t *testing.T) {
	for _, tc := range []struct {
		in   string
		n    int
		want string
	}{
		{"short", 5, "short"},
		{"longer", 5, "long…"},
		{"größer", 6, "größer"},
		{"größeres", 6, "größe…"},
		{"", 3, ""},
	} {
		assert.Equal(t, tc.want, Cut(tc.in, tc.n), "%q to %d", tc.in, tc.n)
	}
}
