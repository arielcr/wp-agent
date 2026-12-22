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
	FactPluginBlocks FactKind = "plugin_blocks"
	FactCodeLoad     FactKind = "code_load"
	FactThemes       FactKind = "themes"
	FactThemeBlocks  FactKind = "theme_blocks"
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
	// Tool is the tool that provides the fact, when no tool tried to gather
	// it. It is empty otherwise, and when no tool provides it.
	Tool string `json:"tool,omitempty"`
}

// Facts is everything gathered about a site. A nil pointer means that kind
// has not been gathered. Facts is never serialized.
//
// Merge stores independent copies of the facts it is given, so what a tool
// does with its own value afterwards cannot change the stored facts.
type Facts struct {
	Site         *SiteFacts
	CoreUpdates  *CoreUpdateFacts
	Plugins      *PluginFacts
	PluginBlocks *UpdateBlockFacts
	CodeLoad     *CodeLoadFacts
	Themes       *ThemeFacts
	ThemeBlocks  *UpdateBlockFacts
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
	case FactPluginBlocks:
		return f.PluginBlocks != nil
	case FactCodeLoad:
		return f.CodeLoad != nil
	case FactThemes:
		return f.Themes != nil
	case FactThemeBlocks:
		return f.ThemeBlocks != nil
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
// The stored facts are deep copies: later changes to other, or to anything it
// points to, never reach f. A copy of f taken before the call is never changed
// by it.
func (f *Facts) Merge(other Facts) {
	fillOnce(&f.Site, other.Site, (*SiteFacts).clone)
	fillOnce(&f.CoreUpdates, other.CoreUpdates, (*CoreUpdateFacts).clone)
	fillOnce(&f.Plugins, other.Plugins, (*PluginFacts).clone)
	fillOnce(&f.PluginBlocks, other.PluginBlocks, (*UpdateBlockFacts).clone)
	fillOnce(&f.CodeLoad, other.CodeLoad, (*CodeLoadFacts).clone)
	fillOnce(&f.Themes, other.Themes, (*ThemeFacts).clone)
	fillOnce(&f.ThemeBlocks, other.ThemeBlocks, (*UpdateBlockFacts).clone)
	fillOnce(&f.Tables, other.Tables, (*TableFacts).clone)
	fillOnce(&f.Options, other.Options, (*OptionFacts).clone)
	fillOnce(&f.Cron, other.Cron, (*CronFacts).clone)
	fillOnce(&f.ErrorLog, other.ErrorLog, (*ErrorLogFacts).clone)
	fillOnce(&f.HomeResponse, other.HomeResponse, (*HomeResponseFacts).clone)
	fillOnce(&f.HomePage, other.HomePage, (*HomePageFacts).clone)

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

// fillOnce sets *dst to a copy of src, made by clone, when *dst is empty and
// src is not.
func fillOnce[T any](dst **T, src *T, clone func(*T) *T) {
	if *dst == nil && src != nil {
		*dst = clone(src)
	}
}

// SiteFacts describes the WordPress install and its debug configuration.
type SiteFacts struct {
	WPVersion    string
	PHPVersion   string
	WPCLIVersion string
	Theme        string
	// DebugLogPath is the path WP_DEBUG_LOG names, as printed, or "" for the
	// default file. It can be relative: WordPress resolves it against its own
	// directory, so a tool that reads it has to do the same.
	DebugLogPath string
	ContentDir   string
	Multisite    bool
	Debug        bool
	DebugDisplay bool
	DebugLog     bool
}

func (f *SiteFacts) clone() *SiteFacts {
	c := *f
	return &c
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

func (f *CoreUpdateFacts) clone() *CoreUpdateFacts {
	c := *f
	c.Updates = slices.Clone(f.Updates)
	return &c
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

func (f *PluginFacts) clone() *PluginFacts {
	c := *f
	c.Items = slices.Clone(f.Items)
	return &c
}

// ThemeFacts lists installed themes.
type ThemeFacts struct {
	Items []Extension
	// MayBeBlocked is true when WP-CLI is too old to tell if updates are blocked.
	MayBeBlocked bool
}

func (f *ThemeFacts) clone() *ThemeFacts {
	c := *f
	c.Items = slices.Clone(f.Items)
	return &c
}

// UpdateBlock is an update that cannot be applied on this site. RequiresPHP
// and RequiresWP are the versions it needs that the site doesn't meet, or that
// couldn't be checked. Both are empty when no requirement explains the block.
type UpdateBlock struct {
	Kind        string
	Name        string
	RequiresPHP string
	RequiresWP  string
	// NoPackage is true when WP-CLI reports that the update comes with no file
	// to install it from ("Update file not provided"), which only WP-CLI 3.x
	// says, and only for plugins.
	NoPackage bool
}

// UpdateBlockFacts lists blocked updates. Plugins and themes each have their
// own, because a fact is written once and two tools find blocked updates.
type UpdateBlockFacts struct {
	Items []UpdateBlock
}

func (f *UpdateBlockFacts) clone() *UpdateBlockFacts {
	c := *f
	c.Items = slices.Clone(f.Items)
	return &c
}

// CodeLoadFacts records whether WordPress code loaded without a fatal error.
type CodeLoadFacts struct {
	// FatalError is empty when the code loaded.
	FatalError string
}

func (f *CodeLoadFacts) clone() *CodeLoadFacts {
	c := *f
	return &c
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

func (f *TableFacts) clone() *TableFacts {
	c := *f
	c.Items = slices.Clone(f.Items)
	return &c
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

func (f *OptionFacts) clone() *OptionFacts {
	c := *f
	c.Autoloaded = slices.Clone(f.Autoloaded)
	return &c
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

func (f *CronFacts) clone() *CronFacts {
	c := *f
	c.Events = slices.Clone(f.Events)
	return &c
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
	// URL is the address where anyone can fetch the log, such as
	// "https://example.com/blog/wp-content/debug.log". It is set only when
	// Public is.
	URL    string
	Groups []LogGroup
}

func (f *ErrorLogFacts) clone() *ErrorLogFacts {
	c := *f
	c.Groups = slices.Clone(f.Groups)
	return &c
}

// HomeResponseFacts is the result of a request to the home page.
type HomeResponseFacts struct {
	URL    string
	Status int
	// RefusedRedirect is where the site redirects to, when wp-agent did not
	// follow it: the URL without credentials, query or fragment.
	RefusedRedirect string
	// RefusedReason says why that redirect was not followed.
	RefusedReason string
	Error         string
}

func (f *HomeResponseFacts) clone() *HomeResponseFacts {
	c := *f
	return &c
}

// HomePageFacts describes the timing and headers of the home page.
type HomePageFacts struct {
	TTFB   time.Duration
	Header http.Header
	// Authenticated is true when the last request carried HTTP Basic Auth
	// from the site's http_auth. Host and CDN caches usually skip such
	// requests, so a miss may be caused by the request itself.
	Authenticated bool
}

func (f *HomePageFacts) clone() *HomePageFacts {
	c := *f
	c.Header = f.Header.Clone()
	return &c
}
