package wpcli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/wpcli"
)

type item struct {
	Name string `json:"name"`
}

func TestDecode(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    []item
		wantErr string
	}{
		{name: "plain", in: `[{"name":"a"}]`, want: []item{{"a"}}},
		{name: "trailing newline", in: "[{\"name\":\"a\"}]\n", want: []item{{"a"}}},
		{
			name: "after notices",
			in:   "PHP Warning:  Undefined variable in /x.php on line 3\nNotice: oops\n[{\"name\":\"a\"}]\n",
			want: []item{{"a"}},
		},
		{
			name: "after bracketed timestamp lines",
			in:   "[21-Dec-2026 10:00:00 UTC] PHP Warning:  boom in /x.php on line 3\n[{\"name\":\"a\"}]",
			want: []item{{"a"}},
		},
		{name: "text after JSON is ignored", in: "[{\"name\":\"a\"}]\nPHP Notice: late\n", want: []item{{"a"}}},
		{name: "no JSON", in: "\n  Error: nothing here\nsecond line\n", wantErr: "Error: nothing here"},
		{name: "empty", in: "", wantErr: "empty"},
		{name: "blank", in: " \n\n", wantErr: "empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := wpcli.Decode[[]item](tt.in)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestDecodeSaysWhenThereIsNoJSON(t *testing.T) {
	for _, in := range []string{"", " \n", "Welcome to acme hosting\n", "Success: WordPress is at the latest version.\n"} {
		_, err := wpcli.Decode[[]item](in)
		require.ErrorIs(t, err, wpcli.ErrNoJSON, "%q", in)
	}
}

// A line that starts like JSON and doesn't parse is broken output, never "no
// JSON": a caller could read that as an empty answer.
func TestDecodeFailsOnBrokenJSON(t *testing.T) {
	for _, in := range []string{
		`[{"version":"8.0","update_type":"major"`,
		"Welcome to acme hosting\n[{\"name\":",
		`{"name":"a"`,
		"[",
		"[21-Dec-2026 10:00:00 UTC] PHP Warning:  boom\n",
		`{"name":"a"}`, // JSON of another shape
	} {
		_, err := wpcli.Decode[[]item](in)
		require.Error(t, err, "%q", in)
		assert.NotErrorIs(t, err, wpcli.ErrNoJSON, "%q", in)
	}
	got, err := wpcli.Decode[[]item]("[21-Dec-2026 10:00:00 UTC] PHP Warning:  boom\n[{\"name\":\"a\"}]")
	require.NoError(t, err, "a later line can still hold the JSON")
	assert.Equal(t, []item{{"a"}}, got)

	_, err = wpcli.Decode[[]item]("[21-Dec-2026 10:00:00 UTC] PHP Warning:  boom\n")
	require.EqualError(t, err, `wp-cli printed a line that looks like JSON but isn't: "[21-Dec-2026 10:00:00 UTC] PHP Warning:  boom"`)
}

func TestDecodeSkipsAByteOrderMark(t *testing.T) {
	for _, in := range []string{"\ufeff[{\"name\":\"a\"}]", " \ufeff[{\"name\":\"a\"}]", "Welcome\n\t\ufeff[{\"name\":\"a\"}]\n"} {
		got, err := wpcli.Decode[[]item](in)
		require.NoError(t, err, "%q", in)
		assert.Equal(t, []item{{"a"}}, got)
	}
}

func TestDecodeObject(t *testing.T) {
	got, err := wpcli.Decode[item](`Deprecated: x` + "\n" + `{"name":"b"}`)
	require.NoError(t, err)
	assert.Equal(t, "b", got.Name)
}

func TestDecodeQuotesFirstLineTruncated(t *testing.T) {
	long := ""
	for range 300 {
		long += "x"
	}
	_, err := wpcli.Decode[[]item](long + "\nmore")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"`+long[:199]+`…"`)
}

func TestDecodeSkipsValuesOfTheWrongShape(t *testing.T) {
	got, err := wpcli.Decode[[]item]("[1] something\n[{\"name\":\"a\"}]")
	require.NoError(t, err)
	assert.Equal(t, []item{{"a"}}, got)
}

func TestDecodeReturnsTheFirstShapeErrorWhenNothingFits(t *testing.T) {
	_, err := wpcli.Decode[[]item]("[1] something\n[2]")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "decode wp-cli JSON")
	assert.Contains(t, err.Error(), "number")
}

func TestDecodeWrongType(t *testing.T) {
	_, err := wpcli.Decode[[]item](`{"name":"a"}`)
	require.Error(t, err)
}
