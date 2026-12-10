package httpx

import "strings"

// SafeNext validates a post-login redirect target. Only same-site absolute paths are allowed:
// a single leading "/", no "//" or "/\" (protocol-relative / backslash tricks), and no control
// characters. Anything else becomes "/".
func SafeNext(next string) string {
	if next == "" || next[0] != '/' {
		return "/"
	}
	if len(next) > 1 && (next[1] == '/' || next[1] == '\\') {
		return "/"
	}
	if strings.ContainsAny(next, "\\\r\n\t") {
		return "/"
	}
	for _, c := range next {
		if c < 0x20 || c == 0x7f {
			return "/"
		}
	}
	return next
}
