// Package sshconfig reads the hosts of an OpenSSH client configuration,
// ~/.ssh/config, for importing them: each Host alias, with the options
// that apply to it as ssh would resolve them.
package sshconfig

import (
	"bufio"
	"cmp"
	"errors"
	"io/fs"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Entry is a Host alias and the options ssh would use for it.
type Entry struct {
	Alias        string
	HostName     string // the address; Alias when the config names none
	User         string
	Port         int // 0 when the config names none
	IdentityFile string
	// ProxyJump is the jump hosts, as written: aliases or
	// [user@]host[:port], separated by commas; "" for none.
	ProxyJump string
	// ProxyCommand is set when the host is reached through a command,
	// which MyGoTerm cannot do.
	ProxyCommand string
}

// Address is HostName, or the alias when there is none.
func (e Entry) Address() string { return cmp.Or(e.HostName, e.Alias) }

// option is a keyword, lowercase, and its arguments.
type option struct {
	key  string
	args []string
}

// block is a Host section: the options that apply to aliases matching
// its patterns. Options before the first Host apply to every host.
type block struct {
	patterns []string
	opts     []option
	never    bool // a Match section, which this reader does not evaluate
}

type parser struct {
	home   string
	blocks []block
	depth  int
}

// Load reads the configuration at file, home being the user's home
// directory, for ~ and relative Include paths. A missing file is no
// hosts, not an error.
func Load(file, home string) ([]Entry, error) {
	p := &parser{home: home, blocks: []block{{patterns: []string{"*"}}}}
	if err := p.parseFile(file); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return p.entries(), nil
}

// LoadDefault reads ~/.ssh/config.
func LoadDefault() ([]Entry, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return Load(filepath.Join(home, ".ssh", "config"), home)
}

func (p *parser) parseFile(file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		key, args := splitLine(sc.Text())
		switch key {
		case "":
		case "host":
			p.blocks = append(p.blocks, block{patterns: args})
		case "match":
			p.blocks = append(p.blocks, block{never: true})
		case "include":
			// What follows the Include is in the section it was in, as
			// ssh restores it, whatever sections the files began.
			outer := p.blocks[len(p.blocks)-1]
			for _, a := range args {
				p.include(a)
			}
			p.blocks = append(p.blocks, block{patterns: outer.patterns, never: outer.never})
		default:
			b := &p.blocks[len(p.blocks)-1]
			b.opts = append(b.opts, option{key, args})
		}
	}
	return sc.Err()
}

// include reads the files a pattern names, as ssh does: relative to
// ~/.ssh, in lexical order, skipping those it cannot read.
func (p *parser) include(pattern string) {
	if p.depth >= 8 {
		return
	}
	pattern = p.expandHome(pattern)
	if !filepath.IsAbs(pattern) {
		pattern = filepath.Join(p.home, ".ssh", pattern)
	}
	files, _ := filepath.Glob(pattern)
	slices.Sort(files)
	p.depth++
	defer func() { p.depth-- }()
	for _, f := range files {
		p.parseFile(f)
	}
}

func (p *parser) expandHome(s string) string {
	if s == "~" || strings.HasPrefix(s, "~/") {
		return filepath.Join(p.home, s[1:])
	}
	return s
}

// entries resolves every alias named by a Host line, in order.
func (p *parser) entries() []Entry {
	var aliases []string
	for _, b := range p.blocks[1:] {
		for _, pat := range b.patterns {
			if strings.ContainsAny(pat, "*?!") || slices.Contains(aliases, pat) {
				continue
			}
			aliases = append(aliases, pat)
		}
	}
	entries := make([]Entry, 0, len(aliases))
	for _, a := range aliases {
		entries = append(entries, p.resolve(a))
	}
	return entries
}

// resolve gives alias the first value of each option among the sections
// that match it, as ssh does.
func (p *parser) resolve(alias string) Entry {
	got := map[string][]string{}
	for _, b := range p.blocks {
		if b.never || !matches(b.patterns, alias) {
			continue
		}
		for _, o := range b.opts {
			if _, ok := got[o.key]; !ok && len(o.args) > 0 {
				got[o.key] = o.args
			}
		}
	}
	first := func(k string) string {
		if v := got[k]; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	e := Entry{Alias: alias, User: first("user")}
	e.HostName = expandTokens(first("hostname"), alias, alias, e.User, p.home)
	if port, err := strconv.Atoi(first("port")); err == nil {
		e.Port = port
	}
	if f := first("identityfile"); f != "" && !strings.EqualFold(f, "none") {
		e.IdentityFile = expandTokens(f, alias, e.Address(), e.User, p.home)
		e.IdentityFile = p.tildeFor(e.IdentityFile)
	}
	if j := strings.Join(got["proxyjump"], ""); !strings.EqualFold(j, "none") {
		e.ProxyJump = j
	}
	if c := strings.Join(got["proxycommand"], " "); !strings.EqualFold(c, "none") {
		e.ProxyCommand = c
	}
	return e
}

// tildeFor writes a path under home as ~/…, as users write them.
func (p *parser) tildeFor(f string) string {
	f = p.expandHome(f)
	if rel, ok := strings.CutPrefix(f, p.home+string(filepath.Separator)); ok && p.home != "" {
		return "~/" + filepath.ToSlash(rel)
	}
	return f
}

// matches reports whether alias matches a Host line's patterns: one of
// them, and none of those negated with !.
func matches(patterns []string, alias string) bool {
	ok := false
	for _, pat := range patterns {
		neg := strings.HasPrefix(pat, "!")
		pat = strings.TrimPrefix(pat, "!")
		m, _ := path.Match(strings.ToLower(pat), strings.ToLower(alias))
		if m && neg {
			return false
		}
		ok = ok || m
	}
	return ok
}

// expandTokens replaces the % tokens of HostName and IdentityFile that
// matter here: %h the host, %n the alias, %r the remote user, %u the local
// user, %d the home directory and %% a percent sign.
func expandTokens(s, alias, host, remoteUser, home string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	local := ""
	if u, err := user.Current(); err == nil {
		local = u.Username
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '%' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'h':
			b.WriteString(host)
		case 'n':
			b.WriteString(alias)
		case 'r':
			b.WriteString(remoteUser)
		case 'u':
			b.WriteString(local)
		case 'd':
			b.WriteString(home)
		case '%':
			b.WriteByte('%')
		default:
			b.WriteByte('%')
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// splitLine returns a line's keyword, lowercase, and its arguments,
// honoring double quotes and "keyword=value"; "" for blank lines and
// comments.
func splitLine(line string) (string, []string) {
	line = strings.TrimSpace(line)
	if line == "" || line[0] == '#' {
		return "", nil
	}
	end := strings.IndexAny(line, " \t=")
	if end < 0 {
		return strings.ToLower(line), nil
	}
	key := strings.ToLower(line[:end])
	rest := strings.TrimLeft(line[end:], " \t")
	rest = strings.TrimLeft(strings.TrimPrefix(rest, "="), " \t")
	var args []string
	for rest != "" {
		var arg string
		if rest[0] == '"' {
			arg, rest, _ = strings.Cut(rest[1:], `"`)
		} else if i := strings.IndexAny(rest, " \t"); i >= 0 {
			arg, rest = rest[:i], rest[i:]
		} else {
			arg, rest = rest, ""
		}
		args = append(args, arg)
		rest = strings.TrimLeft(rest, " \t")
	}
	return key, args
}

// Jump is one hop of a ProxyJump: an alias or [user@]host[:port].
type Jump struct {
	User, Host string
	Port       int // 0 when not given
}

// Jumps splits a ProxyJump value into its hops, the first to dial first.
func Jumps(proxyJump string) []Jump {
	var out []Jump
	for spec := range strings.SplitSeq(proxyJump, ",") {
		spec = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(spec), "ssh://"))
		if spec == "" {
			continue
		}
		var j Jump
		if u, rest, ok := strings.Cut(spec, "@"); ok {
			j.User, spec = u, rest
		}
		j.Host = spec
		if strings.HasPrefix(spec, "[") || strings.Count(spec, ":") == 1 {
			if h, p, ok := strings.Cut(strings.TrimPrefix(spec, "["), "]:"); ok {
				j.Host = h
				j.Port, _ = strconv.Atoi(p)
			} else if h, p, ok := strings.Cut(spec, ":"); ok && !strings.HasPrefix(spec, "[") {
				j.Host = h
				j.Port, _ = strconv.Atoi(p)
			} else {
				j.Host = strings.Trim(spec, "[]")
			}
		}
		out = append(out, j)
	}
	return out
}
