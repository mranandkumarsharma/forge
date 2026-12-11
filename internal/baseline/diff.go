package baseline

import (
	"fmt"
	"sort"
	"strings"
)

// Change is one difference. Before or After is empty when the subject did
// not exist then.
type Change struct {
	Kind    string `json:"kind"` // tool | container | port | service | file | env | git | system
	Subject string `json:"subject"`
	Before  string `json:"before"`
	After   string `json:"after"`
	Detail  string `json:"detail,omitempty"`
}

// Diff lists what changed from a to b, most likely causes of breakage
// first. skipped names the parts that could not be compared because one
// side was not observed; they are not differences.
func Diff(a, b State) (changes []Change, skipped []string) {
	add := func(kind string, x, y map[string]string) {
		if x == nil || y == nil {
			if x != nil || y != nil {
				skipped = append(skipped, kind)
			}
			return
		}
		for _, k := range keys(x, y) {
			if x[k] == y[k] {
				continue
			}
			c := Change{Kind: kind, Subject: k, Before: x[k], After: y[k]}
			if _, recorded := x[k]; kind == "port" && !recorded {
				c.Detail = "not recorded in the saved state"
			}
			changes = append(changes, c)
		}
	}
	add("tool", a.Tools, b.Tools)

	if a.Containers != nil && b.Containers != nil {
		for _, k := range keys(a.Containers, b.Containers) {
			x, y := a.Containers[k], b.Containers[k]
			switch {
			case x == y:
			case x.Image == y.Image && (x.ImageID == "" || y.ImageID == ""): // not comparable
			case x.Image == y.Image:
				changes = append(changes, Change{Kind: "container", Subject: k, Before: x.Image + " (" + x.ImageID + ")", After: y.Image + " (" + y.ImageID + ")",
					Detail: "same tag, different image: it was rebuilt or pulled again"})
			default:
				changes = append(changes, Change{Kind: "container", Subject: k, Before: x.Image, After: y.Image})
			}
		}
	} else if a.Containers != nil || b.Containers != nil {
		skipped = append(skipped, "container")
	}

	add("port", a.Ports, b.Ports)
	if a.Services != nil && b.Services != nil {
		for _, k := range keys(a.Services, b.Services) {
			x, inA := a.Services[k]
			y, inB := b.Services[k]
			if inA && inB && x != y { // added or removed services show as a forge.yaml change
				changes = append(changes, Change{Kind: "service", Subject: k, Before: x, After: y})
			}
		}
	}
	add("file", a.Files, b.Files)

	for _, k := range keys(a.Env, b.Env) {
		x, inA := a.Env[k]
		y, inB := b.Env[k]
		c := Change{Kind: "env", Subject: k}
		switch {
		case !inA:
			c.After, c.Detail = "present", "file was added"
		case !inB:
			c.Before, c.Detail = "present", "file was removed"
		default:
			added, removed := setDiff(y.Names, x.Names), setDiff(x.Names, y.Names)
			var parts []string
			if len(removed) > 0 {
				parts = append(parts, "removed "+strings.Join(removed, ", "))
			}
			if len(added) > 0 {
				parts = append(parts, "added "+strings.Join(added, ", "))
			}
			if len(parts) == 0 {
				if x.Modified.Equal(y.Modified) {
					continue
				}
				parts = []string{"edited; the variable names are the same (Forge does not read values)"}
			}
			c.Before, c.After = fmt.Sprintf("%d variable(s)", len(x.Names)), fmt.Sprintf("%d variable(s)", len(y.Names))
			c.Detail = strings.Join(parts, "; ")
		}
		changes = append(changes, c)
	}

	if a.Git != nil && b.Git != nil {
		if a.Git.Branch != b.Git.Branch {
			changes = append(changes, Change{Kind: "git", Subject: "branch", Before: a.Git.Branch, After: b.Git.Branch})
		}
		if a.Git.Commit != b.Git.Commit && a.Git.Commit != "" && b.Git.Commit != "" {
			changes = append(changes, Change{Kind: "git", Subject: "commit", Before: short(a.Git.Commit), After: short(b.Git.Commit)})
		}
		if x, y := a.Git.Changes, b.Git.Changes; x != nil && y != nil && *x != *y {
			changes = append(changes, Change{Kind: "git", Subject: "uncommitted files", Before: fmt.Sprint(*x), After: fmt.Sprint(*y)})
		}
	}
	for _, k := range keys(a.System, b.System) { // absent means not observed
		if x, y := a.System[k], b.System[k]; x != y && x != "" && y != "" {
			changes = append(changes, Change{Kind: "system", Subject: k, Before: x, After: y})
		}
	}
	return changes, skipped
}

func keys[V any](a, b map[string]V) []string {
	var out []string
	for k := range a {
		out = append(out, k)
	}
	for k := range b {
		if _, dup := a[k]; !dup {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func setDiff(a, b []string) []string {
	in := map[string]bool{}
	for _, x := range b {
		in[x] = true
	}
	var out []string
	for _, x := range a {
		if !in[x] {
			out = append(out, x)
		}
	}
	return out
}
