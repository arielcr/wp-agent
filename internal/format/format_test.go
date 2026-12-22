package format

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestBytes(t *testing.T) {
	for in, want := range map[int64]string{
		0: "0 B", 999: "999 B", 1000: "1 kB", 1500: "1.5 kB", 2400000: "2.4 MB",
		999949: "999.9 kB", 999950: "1 MB", 3702784: "3.7 MB", 5e9: "5 GB", 2e12: "2 TB", 3e15: "3000 TB", 10e6: "10 MB", 10040000: "10 MB", 10050000: "10.1 MB", -5: "0 B",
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

func TestClause(t *testing.T) {
	for in, want := range map[string]string{
		"It stopped.":    "It stopped",
		"It stopped":     "It stopped",
		"It stopped. \n": "It stopped",
		"Wait…":          "Wait…",
		"":               "",
	} {
		assert.Equal(t, want, Clause(in), "%q", in)
	}
}

func TestFirstAndLastLine(t *testing.T) {
	for _, tc := range []struct {
		in, first, last string
	}{
		{"one", "one", "one"},
		{"\n  one  \ntwo\n\n", "one", "two"},
		{"Welcome to acme hosting\n\n97 /srv/acme/debug.log\n", "Welcome to acme hosting", "97 /srv/acme/debug.log"},
		{"a\r\nb\r\n", "a", "b"},
		{" \n\t\n", "", ""},
		{"", "", ""},
	} {
		assert.Equal(t, tc.first, FirstLine(tc.in), "first of %q", tc.in)
		assert.Equal(t, tc.last, LastLine(tc.in), "last of %q", tc.in)
	}
}

func TestOneLine(t *testing.T) {
	assert.Equal(t, "a b c", OneLine("  a\n\tb   c \n"))
	assert.Equal(t, "", OneLine(" \n "))
}
