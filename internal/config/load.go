package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
)

// maxFileSize is the largest config file we read.
const maxFileSize = 1 << 20

// ProjectFile is the name of the project file. It is looked up in the working
// directory only, never in its parents.
const ProjectFile = ".wp-agent.yaml"

// The environment variables that come before the files. Only flags come
// before them.
const (
	envModel         = "WP_AGENT_MODEL"
	envEffort        = "WP_AGENT_EFFORT"
	envSite          = "WP_AGENT_SITE"
	envMaxIterations = "WP_AGENT_MAX_ITERATIONS"
	envTimeout       = "WP_AGENT_TIMEOUT"
	// envApproval is refused: only the --approval flag sets the approval mode.
	envApproval = "WP_AGENT_APPROVAL"
)

// Defaults, used for every key the files leave out. The effort is high
// because at medium claude-sonnet-5-5 tended to submit its report after one
// round of tools.
const (
	defaultModel         = "claude-sonnet-5-5"
	defaultEffort        = "high"
	defaultMaxIterations = 20
	defaultMaxTokens     = 200_000
	defaultTimeout       = "10m"
)

// file is the YAML document as written. Pointers tell a key that is absent
// from one that is zero, because an explicit 0 limit is an error.
type file struct {
	Model  fileModel           `yaml:"model"`
	Limits fileLimits          `yaml:"limits"`
	Sites  map[string]fileSite `yaml:"sites"`
}

type fileModel struct {
	Name   string `yaml:"name"`
	Effort string `yaml:"effort"`
}

type fileLimits struct {
	MaxIterations *maxIterations `yaml:"max_iterations"`
	MaxTokens     *maxTokens     `yaml:"max_tokens"`
	Timeout       *string        `yaml:"timeout"`
}

type fileSite struct {
	URL       string        `yaml:"url"`
	Transport string        `yaml:"transport"`
	SSH       *fileSSH      `yaml:"ssh"`
	Docker    *fileDocker   `yaml:"docker"`
	Path      string        `yaml:"path"`
	Notes     string        `yaml:"notes"`
	WPPath    string        `yaml:"wp_path"`
	ErrorLog  string        `yaml:"error_log"`
	HTTPAuth  *fileHTTPAuth `yaml:"http_auth"`
}

type fileSSH struct {
	Host string `yaml:"host"`
}

type fileDocker struct {
	Container string `yaml:"container"`
}

type fileHTTPAuth struct {
	UsernameEnv string `yaml:"username_env"`
	PasswordEnv string `yaml:"password_env"`
}

// maxIterations and maxTokens are whole numbers in the file. Decoded as plain
// integers, 2.5 would be read as 2 and '3' as 3.
type (
	maxIterations int64
	maxTokens     int64
)

// UnmarshalYAML implements yaml.NodeUnmarshaler.
func (v *maxIterations) UnmarshalYAML(n ast.Node) error {
	return decodeWhole(n, "limits.max_iterations", defaultMaxIterations, (*int64)(v))
}

// UnmarshalYAML implements yaml.NodeUnmarshaler.
func (v *maxTokens) UnmarshalYAML(n ast.Node) error {
	return decodeWhole(n, "limits.max_tokens", defaultMaxTokens, (*int64)(v))
}

// decodeWhole reads a YAML integer into dst. Anything else, such as 2.5 or a
// quoted number, is an error that names the key and gives an example.
func decodeWhole(n ast.Node, key string, example int64, dst *int64) error {
	if in, ok := n.(*ast.IntegerNode); ok {
		switch v := in.Value.(type) {
		case int64:
			*dst = v
			return nil
		case uint64:
			if v <= math.MaxInt64 {
				*dst = int64(v)
				return nil
			}
		}
	}
	return &nodeError{msg: fmt.Sprintf("%s must be a whole number, such as %d, not %s", key, example, n), tok: n.GetToken()}
}

// nodeError is an error at a place in the file. yamlError reads its line.
type nodeError struct {
	msg string
	tok *token.Token
}

func (e *nodeError) Error() string          { return e.msg }
func (e *nodeError) GetMessage() string     { return e.msg }
func (e *nodeError) GetToken() *token.Token { return e.tok }

// Options say where Load finds the configuration.
type Options struct {
	// Explicit is the file of --config. It replaces both the global and the
	// project file, and counts as the global file, so it may hold every key.
	Explicit string
	// WorkDir is the directory where the project file is looked up. Its
	// parents are not. Empty means no project file.
	WorkDir string
	// Env reads an environment variable, as os.Getenv does. Load reads none
	// without it: the WP_AGENT_ variables and XDG_CONFIG_HOME come from here.
	Env func(string) string
}

// source is one config file, read and checked.
type source struct {
	path string // as given, for messages
	dir  string // the directory of the real file: the root of its notes
	f    file
}

// Load reads, checks and merges the configuration. The WP_AGENT_ variables
// come first, then the project file, then the global file, then the defaults.
// The project file may add sites but not define one the global file already
// has: loadProject refuses that.
//
// The project file can come from a cloned repository, so it may not set
// wp_path, error_log or http_auth, and may lower a limit but not raise it.
// The global file is optional when a project file exists.
//
// A config that is a symlink is followed: notes are relative to the real
// file's directory. The variables of http_auth and the notes files are not
// checked here, because other sites may be fine: they are checked when a
// site is used.
func Load(opts Options) (Config, error) {
	env := opts.Env
	if env == nil {
		env = func(string) string { return "" }
	}
	globalPath := opts.Explicit
	if globalPath == "" {
		var err error
		if globalPath, err = defaultGlobalPath(env); err != nil {
			return Config{}, err
		}
	}
	projectPath, err := findProject(opts)
	if err != nil {
		return Config{}, err
	}

	global, err := load(globalPath, opts.Explicit == "")
	var missing *missingFileError
	if errors.As(err, &missing) && projectPath != "" {
		global, err = nil, nil // the project file alone, under the defaults
	}
	if err != nil {
		return Config{}, err
	}
	var project *source
	if projectPath != "" {
		if project, err = loadProject(projectPath, global, globalPath); err != nil {
			return Config{}, err
		}
	}

	cfg := merge(global, project)
	if err := cfg.applyEnv(env); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// GlobalPath is where the global config file is, or would be, when env gives
// XDG_CONFIG_HOME (or not): the file Load reads. See defaultGlobalPath.
func GlobalPath(env func(string) string) (string, error) { return defaultGlobalPath(env) }

// defaultGlobalPath is $XDG_CONFIG_HOME/wp-agent/config.yaml, or
// ~/.config/wp-agent/config.yaml when that is unset or relative. It is the
// same on every system, macOS and Windows included.
func defaultGlobalPath(env func(string) string) (string, error) {
	base := env("XDG_CONFIG_HOME")
	if !filepath.IsAbs(base) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("can't find the global config file: no home directory (%w). Pass the file with --config", err)
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "wp-agent", "config.yaml"), nil
}

// findProject returns the path of the project file, or "" when there is
// none or --config was given.
func findProject(opts Options) (string, error) {
	if opts.Explicit != "" || opts.WorkDir == "" {
		return "", nil
	}
	path := filepath.Join(opts.WorkDir, ProjectFile)
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", fmt.Errorf("can't read the project file %s: %w", path, err)
	}
	return path, nil
}

// load reads, parses and checks the global file, or the file of --config.
// owned is whether its owner is checked: not for --config, which the user
// named.
func load(path string, owned bool) (*source, error) {
	data, dir, err := readFile(path, owned)
	if err != nil {
		return nil, err
	}
	f, err := parse(path, data)
	if err != nil {
		return nil, err
	}
	if problems := f.validate(); len(problems) > 0 {
		return nil, problemsError(path, problems)
	}
	return &source{path: path, dir: dir, f: f}, nil
}

// CheckText decodes and validates data as the text of the global config file
// at path, with the same function Load uses, so that init can find what Load
// would refuse before it asks for anything. It reads no file.
func CheckText(path string, data []byte) error {
	f, err := parse(path, data)
	if err != nil {
		return err
	}
	if problems := f.validate(); len(problems) > 0 {
		return problemsError(path, problems)
	}
	return nil
}

// CheckDir is the check that Load makes on the directory of a config file: it
// refuses one that anyone can write to, unless it has the sticky bit.
func CheckDir(dir string) error { return checkDirMode(dir) }

// loadProject reads, parses and checks the project file. global is the
// global file, nil when there is none, and globalPath where it is or would be.
func loadProject(path string, global *source, globalPath string) (*source, error) {
	data, dir, err := readFile(path, true)
	var missing *missingFileError
	if errors.As(err, &missing) {
		return nil, fmt.Errorf("the project file %s is a symlink to a file that doesn't exist", path)
	}
	if err != nil {
		return nil, err
	}
	f, err := parse(path, data)
	if err != nil {
		return nil, err
	}
	problems := f.validate()
	problems = append(problems, f.globalOnly(globalPath)...)
	problems = append(problems, f.clashes(global)...)
	var allowed fileLimits
	if global != nil {
		allowed = global.f.Limits
	}
	problems = append(problems, f.Limits.raisedAbove(allowed, globalPath)...)
	if len(problems) > 0 {
		return nil, problemsError(path, problems)
	}
	return &source{path: path, dir: dir, f: f}, nil
}

// missingFileError is a config file that isn't there.
type missingFileError struct{ path string }

func (e *missingFileError) Error() string {
	return fmt.Sprintf("there is no config file at %s. Copy config.example.yaml there and edit it, or pass another file with --config", e.path)
}

// readFile reads the file and returns its content with the directory of the
// real file, which is where notes are looked up. A symlink is resolved first,
// so dotfile setups work: the permissions are checked on the real file and its
// directory, and the directory that holds the link gets the directory check
// too.
//
// On unix it refuses a file that its group or others can write to, and a
// directory that others can write to (unless it has the sticky bit), because
// the file chooses programs and files on servers and a writable directory lets
// someone replace it. A named pipe is refused before it is opened, because
// opening one waits for a writer. When owned is true, it also refuses a file,
// or a symlink to it, that neither the user nor root owns: see checkOwner.
func readFile(path string, owned bool) (data []byte, dir string, err error) {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", &missingFileError{path: path}
		}
		return nil, "", fmt.Errorf("can't read the config file %s: %w", path, err)
	}
	if target, err = filepath.Abs(target); err != nil {
		return nil, "", fmt.Errorf("can't read the config file %s: %w", path, err)
	}
	link, err := filepath.Abs(path)
	if err != nil {
		return nil, "", fmt.Errorf("can't read the config file %s: %w", path, err)
	}

	if info, err := os.Stat(target); err != nil {
		return nil, "", fmt.Errorf("can't read the config file %s: %w", path, err)
	} else if !info.Mode().IsRegular() {
		return nil, "", fmt.Errorf("the config file %s is not a regular file", path)
	}
	for _, d := range []string{filepath.Dir(target), filepath.Dir(link)} {
		if err := checkDirMode(d); err != nil {
			return nil, "", err
		}
	}
	if owned {
		if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
			if err := checkOwner(link, info, currentUID()); err != nil {
				return nil, "", err
			}
		}
	}

	f, err := os.Open(target) //nolint:gosec // The user chose this config path.
	if err != nil {
		return nil, "", fmt.Errorf("can't read the config file %s: %w", path, err)
	}
	defer f.Close() //nolint:errcheck // Read-only use.

	info, err := f.Stat()
	if err != nil {
		return nil, "", fmt.Errorf("can't read the config file %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, "", fmt.Errorf("the config file %s is not a regular file", path)
	}
	if owned {
		if err := checkOwner(target, info, currentUID()); err != nil {
			return nil, "", err
		}
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o022 != 0 {
		return nil, "", fmt.Errorf("the config file %s can be changed by other users, and it chooses programs and files on your servers. Run: chmod go-w %s", target, target)
	}
	data, err = io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return nil, "", fmt.Errorf("can't read the config file %s: %w", path, err)
	}
	if len(data) > maxFileSize {
		return nil, "", fmt.Errorf("the config file %s is larger than 1 MB", path)
	}
	return data, filepath.Dir(target), nil
}

// currentUID is the user ID that owns the files wp-agent trusts, with root.
// Tests replace it.
var currentUID = os.Getuid

// checkOwner refuses a file that neither the user me nor root owns: another
// user, who can always change their own file, may have put it there, such as
// a project file in a shared directory like /tmp. A file whose owner can't be
// read, as on Windows, passes.
func checkOwner(path string, info fs.FileInfo, me int) error {
	uid, ok := fileOwner(info)
	if !ok || uid == 0 || int64(uid) == int64(me) {
		return nil
	}
	return fmt.Errorf("the config file %s belongs to %s, not to you or root, so another user may have put it there. "+
		"Remove it, or pass a file of your own with --config", path, ownerName(uid))
}

// ownerName is a user's name and ID, or only the ID when the name is unknown.
func ownerName(uid uint32) string {
	id := strconv.FormatUint(uint64(uid), 10)
	if u, err := user.LookupId(id); err == nil && u.Username != "" {
		return u.Username + " (uid " + id + ")"
	}
	return "uid " + id
}

// checkDirMode refuses a directory that others can write to, unless it has
// the sticky bit, which stops them from replacing files they don't own.
func checkDirMode(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("can't check the directory %s of the config file: %w", dir, err)
	}
	if info.Mode().Perm()&0o002 != 0 && info.Mode()&os.ModeSticky == 0 {
		return fmt.Errorf("the directory %s of the config file can be changed by anyone, so the file could be replaced. Run: chmod o-w %s", dir, dir)
	}
	return nil
}

// parse decodes the YAML strictly: an unknown key is an error, and so is a
// second document. An approval key is an error that says only the flag sets
// it.
func parse(path string, data []byte) (file, error) {
	src, line := oneDocument(string(bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF"))))
	if line > 0 {
		return file{}, fmt.Errorf("%s:%d: the file has more than one YAML document, and a config file holds one. Merge them, or remove all but one", path, line)
	}
	if err := refuseApproval(path, src); err != nil {
		return file{}, err
	}
	dec := yaml.NewDecoder(strings.NewReader(src), yaml.Strict())

	var f file
	if err := dec.Decode(&f); err != nil {
		if errors.Is(err, io.EOF) {
			return file{}, nil
		}
		return file{}, yamlError(path, err)
	}
	return f, nil
}

// oneDocument checks that src has at most one YAML document that isn't empty.
// When it has a second one, it returns the line of the first "---" or "..."
// after the content of the first. Otherwise it returns src with the markers
// of the empty documents blanked out, which editors and yq write, so that the
// decoder reads the one with content: after an empty first document, it
// would read nothing. Lines keep their numbers. Comments, directives and
// markers are not content.
func oneDocument(src string) (string, int) {
	var (
		content   bool  // the document with content has started
		after     int   // the line of the first marker after the content
		opener    = -1  // the line of the "---" that may open it
		blank     []int // the lines of the other markers
		directive = -1  // the line of a directive: its words are tokens too
	)
	for _, tok := range lexer.Tokenize(src) {
		if tok.Position == nil {
			continue
		}
		line := tok.Position.Line
		switch {
		case tok.Type == token.CommentType || line == directive:
		case tok.Type == token.DirectiveType:
			directive = line
		case tok.Type == token.DocumentHeaderType || tok.Type == token.DocumentEndType:
			if content {
				if after == 0 {
					after = line
				}
				blank = append(blank, line)
				continue
			}
			if opener > 0 {
				blank = append(blank, opener)
			}
			opener = -1
			if tok.Type == token.DocumentHeaderType {
				opener = line
			} else {
				blank = append(blank, line)
			}
		default:
			if after > 0 {
				return "", after
			}
			content = true
		}
	}
	if len(blank) == 0 {
		return src, 0
	}
	lines := strings.Split(src, "\n")
	for _, n := range blank {
		if l := lines[n-1]; strings.HasPrefix(l, "---") || strings.HasPrefix(l, "...") {
			lines[n-1] = "   " + l[3:]
		}
	}
	return strings.Join(lines, "\n"), 0
}

// yamlError turns a decoder error into one line with the file and line, and
// leaves out the source excerpt the decoder prints.
func yamlError(path string, err error) error {
	var pos interface {
		GetMessage() string
		GetToken() *token.Token
	}
	if errors.As(err, &pos) {
		if tok := pos.GetToken(); tok != nil && tok.Position != nil {
			return fmt.Errorf("%s:%d: %s", path, tok.Position.Line, pos.GetMessage())
		}
		return fmt.Errorf("%s: %s", path, pos.GetMessage())
	}
	return fmt.Errorf("%s: %w", path, err)
}

// merge returns the configuration of the files: the defaults, then the
// global file's values, then the project file's, which loadProject has
// checked adds sites but replaces none. Either may be nil. Every
// value is known to be valid.
func merge(global, project *source) Config {
	c := Config{
		Model:  Model{Name: defaultModel, Effort: defaultEffort},
		Limits: Limits{MaxIterations: defaultMaxIterations, MaxTokens: defaultMaxTokens},
		Sites:  map[string]Site{},
	}
	c.Limits.Timeout, _ = time.ParseDuration(defaultTimeout)
	for _, s := range []*source{global, project} {
		if s == nil {
			continue
		}
		c.files = append(c.files, s.path)
		if s.f.Model.Name != "" {
			c.Model.Name = s.f.Model.Name
			c.modelFromProject = s == project
		}
		if s.f.Model.Effort != "" {
			c.Model.Effort = s.f.Model.Effort
		}
		l := s.f.Limits
		if l.MaxIterations != nil {
			c.Limits.MaxIterations = clampInt(int64(*l.MaxIterations))
		}
		if l.MaxTokens != nil {
			c.Limits.MaxTokens = int64(*l.MaxTokens)
		}
		if l.Timeout != nil {
			c.Limits.Timeout, _ = time.ParseDuration(*l.Timeout)
		}
		for name, site := range s.f.Sites {
			c.Sites[name] = site.site(name, s.dir, s == project)
		}
	}
	return c
}

// clampInt converts v to an int, which is smaller on 32-bit systems.
func clampInt(v int64) int {
	switch {
	case v > math.MaxInt:
		return math.MaxInt
	case v < math.MinInt:
		return math.MinInt
	}
	return int(v)
}

// site converts a validated site of a file.
func (s fileSite) site(name, dir string, project bool) Site {
	site := Site{
		Name:      name,
		URL:       s.URL,
		Transport: s.Transport,
		Path:      s.Path,
		Notes:     s.Notes,
		WPPath:    s.WPPath,
		ErrorLog:  s.ErrorLog,
		dir:       dir,
		project:   project,
	}
	if s.SSH != nil {
		site.SSH = SSH{Host: s.SSH.Host}
	}
	if s.Docker != nil {
		site.Docker = Docker{Container: s.Docker.Container}
	}
	if s.HTTPAuth != nil {
		site.HTTPAuth = &HTTPAuth{UsernameEnv: s.HTTPAuth.UsernameEnv, PasswordEnv: s.HTTPAuth.PasswordEnv}
	}
	return site
}

// onlyTheFlag says who sets the approval mode. A project file can come from a
// cloned repository, and a variable from a shell profile or a CI job, and auto
// lets the model change a site without asking, so neither may set it.
const onlyTheFlag = "only the --approval flag sets the approval mode, never a config file or an environment variable"

// refuseApproval returns an error for the first approval key of src, at the
// top of the document or in a site, whatever its value, even none: the
// decoder would call it an unknown field, which doesn't say why. src is one
// document, as oneDocument returns it. A document that doesn't parse is left
// to the decoder, which says where.
func refuseApproval(path, src string) error {
	f, err := parser.ParseBytes([]byte(src), 0)
	if err != nil {
		return nil
	}
	for _, doc := range f.Docs {
		for _, kv := range mappingValues(doc.Body) {
			switch keyName(kv.Key) {
			case "approval":
				return approvalKeyError(path, kv, "")
			case "sites":
				for _, site := range mappingValues(kv.Value) {
					for _, skv := range mappingValues(site.Value) {
						if keyName(skv.Key) == "approval" {
							return approvalKeyError(path, skv, keyName(site.Key))
						}
					}
				}
			}
		}
	}
	return nil
}

// approvalKeyError is the error for an approval key, at its line. site names
// the site it is in, or is empty at the top of the document.
func approvalKeyError(path string, kv *ast.MappingValueNode, site string) error {
	where := ""
	if site != "" {
		where = fmt.Sprintf("site %q: ", site)
	}
	msg := where + "approval is not a config key: " + onlyTheFlag + ". Remove it, and pass --approval on the command line when a run needs it"
	if tok := kv.Key.GetToken(); tok != nil && tok.Position != nil {
		return fmt.Errorf("%s:%d: %s", path, tok.Position.Line, msg)
	}
	return fmt.Errorf("%s: %s", path, msg)
}

// mappingValues returns the entries of a mapping, or nil for any other node.
// An anchor or a tag on the mapping doesn't hide it.
func mappingValues(n ast.Node) []*ast.MappingValueNode {
	switch m := n.(type) {
	case *ast.MappingNode:
		return m.Values
	case *ast.MappingValueNode:
		return []*ast.MappingValueNode{m}
	case *ast.AnchorNode:
		return mappingValues(m.Value)
	case *ast.TagNode:
		return mappingValues(m.Value)
	}
	return nil
}

// keyName is the text of a mapping key, without the quotes of a quoted one.
func keyName(k ast.MapKeyNode) string {
	if s, ok := k.(*ast.StringNode); ok {
		return s.Value
	}
	return k.String()
}
