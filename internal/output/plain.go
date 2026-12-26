package output

import (
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// escape matches terminal control sequences: colors and cursor movement
// (CSI), titles and links (OSC), device strings (DCS and similar), and the
// short two-character forms.
var escape = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]` +
	`|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)` +
	`|\x1b[PX^_][^\x1b]*\x1b\\` +
	`|\x1b[ -/]*[0-OQ-WYZ\\` + "`" + `a-~]`)

// Plain turns program output into plain text: no colors, no cursor
// movement, no other control characters. A progress line that rewrites
// itself becomes several lines.
func Plain(s string) string {
	s = escape.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.Map(func(r rune) rune {
		if hidden(r) {
			return -1
		}
		return r
	}, s)
}

// hidden reports characters that act on a terminal or change the order text
// is shown in, instead of being text.
func hidden(r rune) bool {
	switch {
	case r == '\n' || r == '\t':
		return false
	case unicode.IsControl(r):
		return true
	}
	return r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 // bidirectional overrides
}

// Terminal wraps the command line's text output. Names of processes,
// folders, and containers are chosen by others; written as they are, one
// could clear the screen or make a command look like a different one.
// Hidden characters are shown as "?".
func Terminal(w io.Writer) io.Writer { return &terminal{w} }

type terminal struct{ w io.Writer }

func (t *terminal) Write(p []byte) (int, error) {
	clean := make([]byte, 0, len(p))
	for rest := p; len(rest) > 0; {
		r, n := utf8.DecodeRune(rest)
		if hidden(r) {
			clean = append(clean, '?')
		} else {
			clean = append(clean, rest[:n]...) // also bytes that are not valid text
		}
		rest = rest[n:]
	}
	if _, err := t.w.Write(clean); err != nil {
		return 0, err
	}
	return len(p), nil
}
