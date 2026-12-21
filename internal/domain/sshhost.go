package domain

import "strings"

// ValidSSHHost reports whether s is safe to pass to ssh as a host: a plain
// host name, user@host, or an alias from ~/.ssh/config.
//
// ssh expands %h and %r into the user's ProxyCommand and "Match exec", which
// run in a local shell, and older clients don't filter them. So the name is
// checked against an allowlist: letters, digits and . _ - : in the host, plus
// + and @ in the user, all ASCII, and neither part starts with "-". Other
// names need an alias in ~/.ssh/config.
func ValidSSHHost(s string) bool {
	user, host := "", s
	if i := strings.LastIndexByte(s, '@'); i >= 0 {
		user, host = s[:i], s[i+1:]
		if user == "" || user[0] == '-' || !OnlyASCII(user, "._-+@") {
			return false
		}
	}
	return host != "" && host[0] != '-' && OnlyASCII(host, "._-:")
}

// OnlyASCII reports whether s has only ASCII letters, digits and the extra
// characters.
func OnlyASCII(s, extra string) bool {
	for i := range len(s) {
		c := s[i]
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte(extra, c) >= 0
		if !ok {
			return false
		}
	}
	return true
}
