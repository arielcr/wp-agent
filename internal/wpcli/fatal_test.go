package wpcli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arielcr/wp-agent/internal/wpcli"
)

func TestFatalError(t *testing.T) {
	tests := []struct {
		name   string
		in     string
		want   string
		wantOK bool
	}{
		{
			name:   "php log line",
			in:     "[21-Dec-2026 18:14:19 UTC] PHP Fatal error:  Uncaught Error: boom in /x.php:4\nStack trace:\n#0 {main}\n",
			want:   "Uncaught Error: boom in /x.php:4",
			wantOK: true,
		},
		{
			name:   "plain fatal",
			in:     "PHP Fatal error: Allowed memory size exhausted\n",
			want:   "Allowed memory size exhausted",
			wantOK: true,
		},
		{
			name:   "displayed fatal",
			in:     "Fatal error: Out of memory in /y.php on line 9\n",
			want:   "Out of memory in /y.php on line 9",
			wantOK: true,
		},
		{
			name:   "critical error only",
			in:     "Error: There has been a critical error on this website.\n",
			want:   "There has been a critical error on this website.",
			wantOK: true,
		},
		{
			name: "WP-CLI 3.0 puts the error after its critical error message",
			in: "Error: There has been a critical error on this website.\n\n" +
				"Uncaught Error: boom in /x.php:4\nStack trace:\n#0 {main}\n  thrown\n\n" +
				"This error may have been caused by the plugin acme-forms.\nTo skip this plugin, run the command again with:\n  --skip-plugins=acme-forms\n",
			want:   "Uncaught Error: boom in /x.php:4",
			wantOK: true,
		},
		{
			name:   "critical error message with WordPress's own text after it",
			in:     "Error: There has been a critical error on this website.Learn more about troubleshooting WordPress.\nnext output\n",
			want:   "There has been a critical error on this website.",
			wantOK: true,
		},
		{
			name:   "critical error message followed by a hint only",
			in:     "Error: There has been a critical error on this website.\n\nThis error may have been caused by a theme or plugin.\n",
			want:   "There has been a critical error on this website.",
			wantOK: true,
		},
		{
			name:   "marker without text uses the next line",
			in:     "PHP Fatal error:\n\n  Uncaught Error: boom in /x.php:4\nStack trace:\n",
			want:   "Uncaught Error: boom in /x.php:4",
			wantOK: true,
		},
		{
			name:   "marker without any text",
			in:     "PHP Fatal error:\n",
			want:   "There has been a critical error on this website.",
			wantOK: true,
		},
		{name: "ordinary error", in: "Error: Something else\n"},
		{name: "empty", in: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := wpcli.FatalError(tt.in)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}
