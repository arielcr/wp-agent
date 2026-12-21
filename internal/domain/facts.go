package domain

import (
	"net/http"
	"slices"
	"time"
)

// FactKind names one group of facts that a tool can gather.
type FactKind string

// Fact kinds.
const (
	FactSite         FactKind = "site"
	FactCoreUpdates  FactKind = "core_updates"
	FactPlugins      FactKind = "plugins"
	FactUpdateBlocks FactKind = "update_blocks"
	FactCodeLoad     FactKind = "code_load"
	FactThemes       FactKind = "themes"
	FactTables       FactKind = "tables"
	FactOptions      FactKind = "options"
	FactCron         FactKind = "cron"
	FactErrorLog     FactKind = "error_log"
	FactHomeResponse FactKind = "home_response"
	FactHomePage     FactKind = "home_page"
)

// MissingFact records that a kind of fact could not be gathered.
type MissingFact struct {
	Kind FactKind `json:"kind"`
	// Failed is true when the data exists but could not be read, which counts
	// towards exit code 3. It is false when there is nothing to judge: no
	// error log exists, a flag turned the check off, or no tool tried to
	// gather it.
	Failed bool   `json:"failed"`
	Reason string `json:"reason"`
}

// Facts is everything gathered about a site. A nil pointer means that kind
// has not been gathered. Facts is never serialized.
//
// Gathered facts are immutable: nobody changes a fact after a tool returns it.
// Merge relies on this and shares fact pointers instead of copying them.
type Facts struct {
	Site         *SiteFacts
	CoreUpdates  *CoreUpdateFacts
	Plugins      *PluginFacts
	UpdateBlocks *UpdateBlockFacts
	CodeLoad     *CodeLoadFacts
	Themes       *ThemeFacts
	Tables       *TableFacts
	Options      *OptionFacts
	Cron         *CronFacts
	ErrorLog     *ErrorLogFacts
	HomeResponse *HomeResponseFacts
	HomePage     *HomePageFacts

	// Missing lists kinds that could not be gathered.
	Missing []MissingFact
	// Notices are shown as warnings in the report.
	Notices []string
}

// Has reports whether facts of kind k have been gathered.
func (f Facts) Has(k FactKind) bool {
	switch k {
	case FactSite:
		return f.Site != nil
	case FactCoreUpdates:
		return f.CoreUpdates != nil
	case FactPlugins:
		return f.Plugins != nil
	case FactUpdateBlocks:
		return f.UpdateBlocks != nil
	case FactCodeLoad:
		return f.CodeLoad != nil
	case FactThemes:
		return f.Themes != nil
	case FactTables:
		return f.Tables != nil
	case FactOptions:
		return f.Options != nil
	case FactCron:
		return f.Cron != nil
	case FactErrorLog:
		return f.ErrorLog != nil
	case FactHomeResponse:
		return f.HomeResponse != nil
	case FactHomePage:
		return f.HomePage != nil
	default:
		return false
	}
}

// Merge adds the facts in other to f. It is write-once per kind: a kind that
// is already gathered is never replaced. A Missing entry is dropped once its
// kind is gathered, and only the first Missing entry per kind is kept.
// Notices are appended without duplicates.
//
// The fact pointers are shared with other, not copied, because gathered facts
// are immutable. The Missing and Notices entries are copied, and a copy of f
// taken before the call is never changed by it.
func (f *Facts) Merge(other Facts) {
	fillOnce(&f.Site, other.Site)
	fillOnce(&f.CoreUpdates, other.CoreUpdates)
	fillOnce(&f.Plugins, other.Plugins)
	fillOnce(&f.UpdateBlocks, other.UpdateBlocks)
	fillOnce(&f.CodeLoad, other.CodeLoad)
	fillOnce(&f.Themes, other.Themes)
	fillOnce(&f.Tables, other.Tables)
	fillOnce(&f.Options, other.Options)
	fillOnce(&f.Cron, other.Cron)
	fillOnce(&f.ErrorLog, other.ErrorLog)
	fillOnce(&f.HomeResponse, other.HomeResponse)
	fillOnce(&f.HomePage, other.HomePage)

	// New slices, so a copy of f taken earlier never sees these changes.
	missing := make([]MissingFact, 0, len(f.Missing)+len(other.Missing))
	for _, m := range slices.Concat(f.Missing, other.Missing) {
		known := slices.ContainsFunc(missing, func(have MissingFact) bool { return have.Kind == m.Kind })
		if !f.Has(m.Kind) && !known {
			missing = append(missing, m)
		}
	}
	f.Missing = missing

	// Clip so that appending never writes into an array an earlier copy shares.
	f.Notices = slices.Clip(f.Notices)
	for _, n := range other.Notices {
		if !slices.Contains(f.Notices, n) {
			f.Notices = append(f.Notices, n)
		}
	}
}

// fillOnce sets *dst to src when *dst is empty and src is not.
func fillOnce[T any](dst **T, src *T) {
	if *dst == nil && src != nil {
		*dst = src
	}
}

// SiteFacts describes the WordPress install and its debug configuration.
type SiteFacts struct {
	WPVersion    string
	PHPVersion   string
	WPCLIVersion string
	Theme        string
	DebugLogPath string
	ContentDir   string
	Multisite    bool
	Debug        bool
	DebugDisplay bool
	DebugLog     bool
}

// CoreUpdate is an available WordPress core update.
type CoreUpdate struct {
	Version string
	// Type is "minor" or "major".
	Type string
}

// CoreUpdateFacts lists available core updates.
type CoreUpdateFacts struct {
	Updates []CoreUpdate
}

// Extension is an installed plugin or theme.
type Extension struct {
	Name          string
	Status        string
	Version       string
	UpdateVersion string
}

// PluginFacts lists installed plugins.
type PluginFacts struct {
	Items []Extension
	// MayBeBlocked is true when WP-CLI is too old to tell if updates are blocked.
	MayBeBlocked bool
}

// ThemeFacts lists installed themes.
type ThemeFacts struct {
	Items []Extension
	// MayBeBlocked is true when WP-CLI is too old to tell if updates are blocked.
	MayBeBlocked bool
}

// UpdateBlock is an update that cannot be applied on this site.
type UpdateBlock struct {
	Kind        string
	Name        string
	RequiresPHP string
	RequiresWP  string
}

// UpdateBlockFacts lists blocked updates.
type UpdateBlockFacts struct {
	Items []UpdateBlock
}

// CodeLoadFacts records whether WordPress code loaded without a fatal error.
type CodeLoadFacts struct {
	// FatalError is empty when the code loaded.
	FatalError string
}

// Table is a database table and its size.
type Table struct {
	Name string
	// Suffix is the name without the site's table prefix.
	Suffix string
	Bytes  int64
}

// TableFacts lists database tables.
type TableFacts struct {
	Items []Table
}

// Option is a row of the options table.
type Option struct {
	Name  string
	Bytes int64
}

// OptionFacts summarizes autoloaded options and transients.
type OptionFacts struct {
	Autoloaded      []Option
	AutoloadedBytes int64
	Transients      int
}

// CronEvent is a scheduled WP-Cron event.
type CronEvent struct {
	Hook       string
	NextRun    time.Time
	Recurrence string
}

// CronFacts lists scheduled events.
type CronFacts struct {
	Events []CronEvent
}

// LogGroup is a set of repeated error log lines.
type LogGroup struct {
	Level     string
	Message   string
	Count     int
	FirstSeen time.Time
	LastSeen  time.Time
}

// ErrorLogFacts summarizes the PHP error log.
type ErrorLogFacts struct {
	Path string
	// Bytes is the size of the log file.
	Bytes int64
	// Public is true when the log can be fetched over HTTP.
	Public bool
	Groups []LogGroup
}

// HomeResponseFacts is the result of a request to the home page.
type HomeResponseFacts struct {
	URL          string
	Status       int
	RedirectHost string
	Error        string
}

// HomePageFacts describes the timing and headers of the home page.
type HomePageFacts struct {
	TTFB   time.Duration
	Header http.Header
}
