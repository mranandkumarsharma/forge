// Package toolchain finds which language runtimes a project asks for and
// which versions are installed. It reads version files and runs only the
// runtimes' own version commands, never project code.
package toolchain

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	leadingVersion = regexp.MustCompile(`^v?(\d+)(?:\.(\d+))?(?:\.(\d+))?`)
	opSpace        = regexp.MustCompile(`([<>=~^!]+)\s+`)
	hyphenRange    = regexp.MustCompile(`(\S+)\s+-\s+(\S+)`)
	clausePattern  = regexp.MustCompile(`^(>=|<=|==|!=|~=|~>|>|<|=|\^|~)?v?(\d+(?:\.(?:\d+|[xX*])){0,3}(?:[-+.]?[A-Za-z][0-9A-Za-z.+-]*)?|[xX*])$`)
)

// parse returns the numeric components written in s: "20" has one, "v20.1.2"
// three. Pre-release and build suffixes are ignored.
func parse(s string) []int {
	m := leadingVersion.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return nil
	}
	var out []int
	for _, p := range m[1:] {
		if p == "" {
			break
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil
		}
		out = append(out, n)
	}
	return out
}

func at(v []int, i int) int {
	if i < len(v) {
		return v[i]
	}
	return 0
}

// compare orders v against c using only the components c states, so 20.5
// compared with "20" is equal.
func compare(v, c []int) int {
	for i := range c {
		if d := at(v, i) - c[i]; d != 0 {
			return d
		}
	}
	return 0
}

// Satisfies reports whether version meets constraint. known is false when
// the constraint uses syntax Forge does not understand (for example
// "lts/*"); ok is then meaningless and must not be reported as a problem.
func Satisfies(version, constraint string) (ok, known bool) {
	v := parse(version)
	constraint = strings.TrimSpace(constraint)
	if v == nil || constraint == "" {
		return false, false
	}
	for _, alt := range strings.Split(constraint, "||") {
		alt = hyphenRange.ReplaceAllString(strings.TrimSpace(alt), ">=$1 <=$2")
		alt = opSpace.ReplaceAllString(alt, "$1")
		clauses := strings.FieldsFunc(alt, func(r rune) bool { return r == ' ' || r == ',' })
		if len(clauses) == 0 {
			return false, false
		}
		all := true
		for _, c := range clauses {
			match, understood := clause(v, c)
			if !understood {
				return false, false
			}
			all = all && match
		}
		ok = ok || all
	}
	return ok, true
}

func clause(v []int, s string) (ok, known bool) {
	m := clausePattern.FindStringSubmatch(s)
	if m == nil {
		return false, false
	}
	c := parse(m[2])
	if c == nil {
		return true, true // "*" or "x"
	}
	cmp := compare(v, c)
	same := func(n int) bool { return compare(v, c[:min(n, len(c))]) == 0 }
	switch m[1] {
	case ">=":
		return cmp >= 0, true
	case ">":
		return cmp > 0, true
	case "<=":
		return cmp <= 0, true
	case "<":
		return cmp < 0, true
	case "!=":
		return cmp != 0, true
	case "^": // changes allowed right of the first non-zero component
		n := 1
		for n < len(c) && c[n-1] == 0 {
			n++
		}
		return cmp >= 0 && same(n), true
	case "~":
		return cmp >= 0 && same(2), true
	case "~=", "~>": // changes allowed only in the last stated component
		return cmp >= 0 && same(max(len(c)-1, 1)), true
	}
	return cmp == 0, true // "20", "=20", "==3.12.*"
}
