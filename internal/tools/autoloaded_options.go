package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
)

const (
	// defaultOptionLimit and maxOptionLimit bound how many options a result
	// lists.
	defaultOptionLimit = 20
	maxOptionLimit     = 100
	// maxPrefixChars bounds the prefix.
	maxPrefixChars = 200
)

// listAutoloadedOptions is the list_autoloaded_options tool.
type listAutoloadedOptions struct{ set *Set }

func (s *Set) listAutoloadedOptions() *listAutoloadedOptions {
	return &listAutoloadedOptions{set: s}
}

type autoloadedOptionsParams struct {
	Prefix string `json:"prefix"`
	// Limit is a pointer to tell a missing limit from a zero one.
	Limit *int `json:"limit"`
}

func (*listAutoloadedOptions) Name() string { return "list_autoloaded_options" }

func (*listAutoloadedOptions) Description() string {
	return "List the options WordPress loads on every request, largest first, with their size, such as 100 kB. " +
		"It never shows their values. Use prefix to list only the options whose name starts with a text, " +
		"such as a plugin's prefix: the result also gives the number and total size of all the options with that prefix, " +
		"not only the ones listed. Transients that are autoloaded are included."
}

func (*listAutoloadedOptions) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "prefix": {
      "type": "string",
      "description": "Only list options whose name starts with this text, matched exactly (case matters). Up to 200 characters. Plain text, not a pattern. Leave it empty for all autoloaded options."
    },
    "limit": {
      "type": "integer",
      "description": "How many options to list, from 1 to 100. Defaults to 20."
    }
  },
  "additionalProperties": false
}`)
}

func (*listAutoloadedOptions) Permission() domain.Permission { return domain.PermissionReadOnly }

// Execute implements agent.Tool. The option list is the one db_overview reads,
// kept by the Set, so a call after it runs no command.
func (t *listAutoloadedOptions) Execute(ctx context.Context, raw json.RawMessage) (agent.Result, error) {
	p, err := DecodeParams[autoloadedOptionsParams](raw)
	if err != nil {
		return agent.Result{}, err
	}
	limit := defaultOptionLimit
	if p.Limit != nil {
		limit = *p.Limit
	}
	if limit < 1 || limit > maxOptionLimit {
		return agent.Result{}, invalidParams("parameter %q must be between 1 and %d", "limit", maxOptionLimit)
	}
	if utf8.RuneCountInString(p.Prefix) > maxPrefixChars {
		return agent.Result{}, invalidParams("parameter %q must be at most %d characters", "prefix", maxPrefixChars)
	}

	all, err := t.set.optionList(ctx)
	if err != nil {
		return agent.Result{}, err
	}
	var matched []optionEntry
	var totalBytes int64
	for _, o := range all {
		if o.Autoloaded && strings.HasPrefix(o.Name, p.Prefix) {
			matched = append(matched, o)
			totalBytes += o.Bytes
		}
	}
	sortBySize(matched, func(o optionEntry) (int64, string) { return o.Bytes, o.Name })

	shown := matched[:min(len(matched), limit)]
	var b strings.Builder
	suffix := ""
	if p.Prefix != "" {
		suffix = " starting with the prefix"
	}
	fmt.Fprintf(&b, "%s%s, %s in total.\n", format.Count(len(matched), "autoloaded option"), suffix, format.Bytes(totalBytes))
	for _, o := range shown {
		fmt.Fprintf(&b, "- %s: %s\n", o.Name, format.Bytes(o.Bytes))
	}
	if rest := len(matched) - len(shown); rest > 0 {
		fmt.Fprintf(&b, "%s not listed because of the limit.\n", format.Count(rest, "more option"))
	}
	return agent.Result{
		Content: b.String(),
		Summary: fmt.Sprintf("%s, %s", format.Count(len(matched), "option"), format.Bytes(totalBytes)),
	}, nil
}
