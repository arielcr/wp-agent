# Adding a rule

A rule turns facts into a finding. Rules, and nothing else, decide a finding, its severity and the exit code of `audit`. This guide adds one, step by step, to the code as it is today. Adding a rule never touches `internal/agent`, and rarely `internal/tools`: a rule is a plain function over facts that tools have already gathered.

The example is `multisite-network`, an info finding for a site that is a multisite network, because wp-agent audits only the main site of one. It needs one kind of fact, `FactSite`, which `site_info` gathers and which already says whether the site is multisite. The real rule to read next to it is `debug-display` in [`internal/rules/errors.go`](../internal/rules/errors.go): it needs the same fact, and fires on one field.

## How a rule runs

- A `Rule` in [`internal/rules/rules.go`](../internal/rules/rules.go) has an `ID`, the `Needs` it declares, and a `Check` function from `domain.Facts` to findings. There is no engine and no DSL: `All(now func() time.Time)` returns a slice of them, in the order of the design's table. The clock is for rules that depend on the date, and tests call `All(clock)`.
- `rules.Evaluate` runs a rule only when every kind in `Needs` was gathered. Otherwise it doesn't call `Check`: it reports the rule as skipped, with one `domain.MissingFact` for each absent kind. The reason comes from the tool that tried to gather the fact, and a fact nobody tried to gather is explained by the audit, with the tool that would provide it. So a rule that lacks its facts is never skipped silently, and you write nothing for it.
- `Check` can rely on the facts it declared: `f.Site` is not nil in a rule that needs `FactSite`.
- The model never sets a severity. It can only explain a finding by its ID in `submit_report`, so a rule's text should be as complete as the finding needs to be without the model.

You don't wire a rule to the recorder or the sanitizer. The audit sanitizes the findings it gets from the rules as soon as they are made, and the facts come from tool results that the recorder has already recorded. See [Adding a tool](adding-a-tool.md) for that path.

## What you will touch

| File | Change |
|---|---|
| `internal/rules/updates_test.go` or a test file of your own | The test, written first |
| `internal/rules/rules.go` | The ID constant and the entry in `All()` |
| `internal/rules/<file>.go` | The `Check` function, next to rules about the same subject |
| `docs/specs/2026-12-21-wp-agent-design.md` | A row in the rules table of section 6 |
| `internal/rules/evaluate_test.go` | The count in `TestAllMatchesTheDesign` |
| `README.md` and `docs/how-it-works.md` | The number of rules, and the rules table |

## Step 1: write the test first

[`internal/rules/helpers_test.go`](../internal/rules/helpers_test.go) has `runCases`, which runs a table of single-finding cases against the rule with an ID: no `want` means no finding. It checks the ID, the rule ID, the severity, the title, fragments of the detail and the recommendation, and that the recommendation isn't empty.

Create `internal/rules/multisite_test.go`:

```go
package rules

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arielcr/wp-agent/internal/domain"
)

func TestMultisiteNetwork(t *testing.T) {
	runCases(t, "multisite-network", []ruleCase{
		{"single site", domain.Facts{Site: &domain.SiteFacts{}}, nil},
		{"network", domain.Facts{Site: &domain.SiteFacts{Multisite: true}}, &want{
			domain.SeverityInfo, "This site is a multisite network", []string{"only the main site"}, []string{"each site"},
		}},
	})
}

func TestMultisiteNetworkNeedsTheSite(t *testing.T) {
	findings, skipped := Evaluate([]Rule{ruleByID(t, "multisite-network")}, domain.Facts{})

	assert.Empty(t, findings)
	if assert.Len(t, skipped, 1) {
		assert.Equal(t, "multisite-network", skipped[0].RuleID)
		assert.Equal(t, domain.FactSite, skipped[0].Missing[0].Kind)
	}
}
```

The second test is the one that proves the rule is skipped, not run, without its facts. Run `go test ./internal/rules -run Multisite`. It fails, because `ruleByID` finds no such rule.

## Step 2: write the rule

In `rules.go`, add the ID to the constants, in the same list as the others:

```go
	ruleManyTransients     = "many-transients"
	ruleMultisiteNetwork   = "multisite-network"
```

Add the rule to `All()`, after the last one. The order of `All()` is the order of the design's table, and equal severities keep it in the report:

```go
		{ruleManyTransients, kinds(domain.FactOptions), manyTransients},
		{ruleMultisiteNetwork, kinds(domain.FactSite), multisiteNetwork},
```

Create `internal/rules/multisite.go`:

```go
package rules

import "github.com/arielcr/wp-agent/internal/domain"

// multisiteNetwork says that only the main site of a network is audited.
func multisiteNetwork(f domain.Facts) []domain.Finding {
	if !f.Site.Multisite {
		return nil
	}
	return []domain.Finding{finding(ruleMultisiteNetwork, domain.SeverityInfo,
		"This site is a multisite network",
		"wp-agent audits only the main site of a network. The plugins, themes and options of the other sites are not read.",
		"Run wp-agent once for each site of the network that you want audited, with its own entry under sites in the configuration.")}
}
```

- `finding(ruleID, severity, title, detail, recommendation)` builds the finding. Its ID is the rule's ID. A rule that gives one finding per subject, such as `blocked-update`, uses `subjectFinding(ruleID, subject, ...)`, which makes the ID `rule/subject`.
- Return `nil` when the rule has nothing to say, never an empty finding.
- Thresholds are Go constants at the top of `rules.go`, not magic numbers. A rule that depends on the date takes the clock, as `phpEndOfLife(now)` does, so its test can fix the time.
- A finding states a fact the tools read. It doesn't guess a cause: finding the cause is the model's job, and the report labels it as the model's.
- Severity is `SeverityCritical`, `SeverityWarning` or `SeverityInfo`. Critical findings make `audit` exit with code 1 by default, so a critical rule needs a reason a person should be woken for.
- A detail or recommendation that names a count or a list uses `format.Count` and `list`, so it reads well for one and for many.
- If a rule needs a fact that no tool gathers yet, the fact comes first: see [When the tool gathers facts](adding-a-tool.md#when-the-tool-gathers-facts).

Run `go test ./internal/rules -run Multisite`. It passes. The package still fails as a whole, which the next step fixes.

## Step 3: tell the design

The design is the source of truth, and a test reads its rules table. Add the row to the table in section 6 of [the design](specs/2026-12-21-wp-agent-design.md), after `many-transients` and in the same order as `All()`:

```
| `multisite-network` | site | The site is a multisite network, and only its main site is audited | info |
```

The text between the first pipes must be the ID in backticks, and `Needs` uses the names in `designRules` in [`evaluate_test.go`](../internal/rules/evaluate_test.go): `site`, `core updates`, `plugins`, `plugin blocks`, `code load`, `themes`, `theme blocks`, `tables`, `options`, `cron`, `error log`, `home response` and `home page`, separated by commas.

`TestAllMatchesTheDesign` then checks that `All()` has the same IDs, in the same order, with the same needs as the table, and that the table has the number of rules the test expects. Change that number, `require.Len(t, wantIDs, 21)`, to 22.

## Step 4: update the numbers in the docs

The README and [how it works](how-it-works.md) say how many rules there are, in a few places, and how-it-works has a table of them. Search for the old number, `grep -rn "21 " README.md docs/*.md`, and add the row to the table. Add a line to the `[Unreleased]` section of the [changelog](../CHANGELOG.md).

## Step 5: run everything

```sh
make lint test
```

`TestDemoFactsGiveFindings` and the stability test in `internal/rules` run every rule over the facts of the demo, and the end-to-end tests in `internal/cli` audit it. They keep passing because the demo isn't a multisite network, and so doesn't get the new finding. When a rule does fire on the demo, those tests, the README's sample output and `docs/sample-report.md` change with it.

Check that `git diff --stat` shows nothing under `internal/agent`.
