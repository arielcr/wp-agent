package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/arielcr/wp-agent/internal/config"
)

// siteAnswers are the answers of init, which become one site of the config.
type siteAnswers struct {
	Name      string
	Transport string // config.TransportSSH or config.TransportDocker
	// Host is the SSH host, or the name of the container.
	Host string
	Path string
	URL  string
}

// site is the answers as the config describes a site, which is what the
// connection test uses.
func (a siteAnswers) site() config.Site {
	s := config.Site{Name: a.Name, URL: a.URL, Transport: a.Transport, Path: a.Path}
	if a.Transport == config.TransportDocker {
		s.Docker = config.Docker{Container: a.Host}
	} else {
		s.SSH = config.SSH{Host: a.Host}
	}
	return s
}

// matches reports whether a loaded site holds these answers.
func (a siteAnswers) matches(s config.Site) bool {
	host := s.SSH.Host
	if a.Transport == config.TransportDocker {
		host = s.Docker.Container
	}
	return s.Name == a.Name && s.URL == a.URL && s.Transport == a.Transport && s.Path == a.Path && host == a.Host
}

// block returns the lines of the site under "sites:": its name indented by
// indent spaces, and what is inside it by unit more for each level.
func (a siteAnswers) block(indent, unit int) []string {
	pad := func(level int) string { return strings.Repeat(" ", indent+level*unit) }
	lines := []string{
		pad(0) + yamlScalar(a.Name) + ":",
		pad(1) + "url: " + yamlScalar(a.URL),
		pad(1) + "transport: " + a.Transport,
	}
	if a.Transport == config.TransportDocker {
		lines = append(lines, pad(1)+"docker:", pad(2)+"container: "+yamlScalar(a.Host))
	} else {
		lines = append(lines, pad(1)+"ssh:", pad(2)+"host: "+yamlScalar(a.Host))
	}
	return append(lines, pad(1)+"path: "+yamlScalar(a.Path))
}

var (
	plainScalar = regexp.MustCompile(`^[A-Za-z/][A-Za-z0-9_./@:+-]*$`)
	// reservedWord is a word that a plain scalar would turn into a boolean or null.
	reservedWord = regexp.MustCompile(`(?i)^(true|false|yes|no|on|off|y|n|null)$`)
	sitesLine    = regexp.MustCompile(`^sites:[ \t]*(#.*)?$`)
	sitesEmpty   = regexp.MustCompile(`^sites:[ \t]*(\{[ \t]*\}|null|~)[ \t]*(#.*)?$`)
	sitesAny     = regexp.MustCompile(`^sites:`)
)

// yamlScalar writes s as a YAML string: plain when that reads back as the
// same string, double-quoted otherwise.
func yamlScalar(s string) string {
	if plainScalar.MatchString(s) && !strings.HasSuffix(s, ":") && !reservedWord.MatchString(s) {
		return s
	}
	return strconv.Quote(s)
}

// addSite returns src, the text of a config file, with the site added under
// "sites:". Everything else stays as it was, comments and order included, so
// it works on the text and doesn't rewrite the document. With replace it
// first removes the site of the same name, whole. src may be empty.
func addSite(src string, a siteAnswers, replace bool) (string, error) {
	bom := ""
	if strings.HasPrefix(src, "\xEF\xBB\xBF") {
		bom, src = "\xEF\xBB\xBF", src[3:]
	}
	crlf := strings.Contains(src, "\r\n")
	src = strings.ReplaceAll(src, "\r\n", "\n")

	var lines []string
	if t := strings.TrimSuffix(src, "\n"); t != "" {
		lines = strings.Split(t, "\n")
	}
	lines, err := addSiteLines(lines, a, replace)
	if err != nil {
		return "", err
	}
	out := strings.Join(lines, "\n") + "\n"
	if crlf {
		out = strings.ReplaceAll(out, "\n", "\r\n")
	}
	return bom + out, nil
}

const handEdit = "init can't add a site to it: add the site by hand, as in config.example.yaml"

func addSiteLines(lines []string, a siteAnswers, replace bool) ([]string, error) {
	at := -1 // the line "sites:"
	for i, l := range lines {
		if sitesAny.MatchString(l) {
			at = i
			break
		}
	}
	if at < 0 {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		return append(append(lines, "sites:"), a.block(2, 2)...), nil
	}
	switch {
	case sitesEmpty.MatchString(lines[at]):
		// "sites: {}" says there are none: a block takes its place.
		comment := ""
		if m := sitesEmpty.FindStringSubmatch(lines[at]); m[2] != "" {
			comment = "  " + m[2]
		}
		lines[at] = "sites:" + comment
	case !sitesLine.MatchString(lines[at]):
		return nil, fmt.Errorf("the sites of the config file are written in flow style, or are not a block of named sites, and %s", handEdit)
	}

	// The block ends before the next line that starts at the left margin,
	// comments aside.
	end := len(lines)
	for i := at + 1; i < len(lines); i++ {
		if l := lines[i]; l != "" && l[0] != ' ' && l[0] != '\t' && l[0] != '#' {
			end = i
			break
		}
	}
	first, last := -1, at // the first and last lines with content
	for i := at + 1; i < end; i++ {
		if isContent(lines[i]) {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	indent, unit := 2, 2
	if first >= 0 {
		indent = indentOf(lines[first])
		if strings.HasPrefix(strings.TrimSpace(lines[first]), "-") {
			return nil, fmt.Errorf("the sites of the config file are not a block of named sites, and %s", handEdit)
		}
		unit = indent
		for i := first + 1; i <= last; i++ {
			if isContent(lines[i]) && indentOf(lines[i]) > indent {
				unit = indentOf(lines[i]) - indent
				break
			}
		}
	}

	key := regexp.MustCompile(`^ {` + strconv.Itoa(indent) + `}(["']?)` + regexp.QuoteMeta(a.Name) + `["']?[ \t]*:`)
	found := -1
	for i := first; first >= 0 && i <= last; i++ {
		if key.MatchString(lines[i]) {
			found = i
			break
		}
	}
	switch {
	case found >= 0 && !replace:
		return nil, fmt.Errorf("the config file already has a site %q", a.Name)
	case found < 0 && replace:
		return nil, fmt.Errorf("the site %q is in the config file in a form init can't find, and %s", a.Name, handEdit)
	case found >= 0:
		// The site is its name and the lines deeper than it. The comments
		// before it and between it and the next site stay.
		stop := found
		for i := found + 1; i <= last; i++ {
			if !isContent(lines[i]) {
				continue
			}
			if indentOf(lines[i]) <= indent {
				break
			}
			stop = i
		}
		out := append([]string{}, lines[:found]...)
		out = append(out, a.block(indent, unit)...)
		return append(out, lines[stop+1:]...), nil
	}
	out := append([]string{}, lines[:last+1]...)
	out = append(out, a.block(indent, unit)...)
	return append(out, lines[last+1:]...), nil
}

// isContent reports whether a line has YAML in it: it isn't blank or a comment.
func isContent(l string) bool {
	t := strings.TrimSpace(l)
	return t != "" && !strings.HasPrefix(t, "#")
}

func indentOf(l string) int { return len(l) - len(strings.TrimLeft(l, " ")) }

// resolveConfigPath follows a symlink at path, so that a write replaces the
// file the link points to and the link stays. A path that doesn't exist is
// returned as it is.
func resolveConfigPath(path string) (string, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return path, nil
	}
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return path, nil
	}
	return filepath.EvalSymlinks(path)
}

// writeFileAtomically writes data to path: into a temporary file in the same
// directory, which then takes the place of the file by renaming. A reader sees
// the old file or the new one, never half of one, and a failure leaves the old
// one. The file gets mode perm, and new directories 0700.
func writeFileAtomically(path string, data []byte, perm fs.FileMode) (err error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".wp-agent-*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		if err = tmp.Chmod(perm); err != nil {
			return err
		}
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
