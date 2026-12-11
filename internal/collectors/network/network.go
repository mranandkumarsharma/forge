package network

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sort"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// Name is the collector's stable name.
const Name = "ports"

type sources struct {
	// kernel returns the raw tcp and udp pcblist_n buffers.
	kernel func() (tcp, udp []byte, err error)
	lsof   func(ctx context.Context) ([]byte, error)
}

// Collector discovers listening sockets.
//
// The kernel socket table (pcblist_n sysctls) is primary: it lists every
// user's sockets with owning PIDs, without root. lsof is the fallback if the
// kernel data is unavailable or its layout is not recognized; it only sees
// the current user's sockets. netstat is not used: on recent macOS it omits
// all sockets when launched by an unsigned binary (docs/platform-notes.md).
type Collector struct{ src sources }

func New() *Collector {
	return &Collector{src: sources{
		kernel: readKernel,
		lsof: func(ctx context.Context) ([]byte, error) {
			out, err := exec.CommandContext(ctx, "/usr/sbin/lsof", lsofArgs...).Output()
			// lsof exits 1 when nothing matched; that is an empty result.
			var ee *exec.ExitError
			if errors.As(err, &ee) && ee.ExitCode() == 1 && len(ee.Stderr) == 0 {
				return out, nil
			}
			return out, err
		},
	}}
}

func (c *Collector) Collect(ctx context.Context) ([]domain.Listener, []domain.Warning, error) {
	var warns []domain.Warning
	ls, kerr := c.fromKernel()
	if kerr != nil {
		out, err := c.src.lsof(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			return nil, nil, fmt.Errorf("kernel socket table: %v; lsof: %v: %w", kerr, err, domain.ErrUnavailable)
		}
		var bad int
		ls, bad = parseLsof(out)
		if bad > 0 {
			warns = append(warns, domain.Warning{Kind: domain.WarnInternal, Message: fmt.Sprintf("skipped %d unparseable lsof records", bad)})
		}
		kind := domain.WarnUnsupported
		if errors.Is(kerr, ErrRestricted) {
			kind = domain.WarnPermissionDenied
		}
		warns = append(warns, domain.Warning{Kind: kind,
			Message: kerr.Error() + "; using lsof, which only sees your own processes' sockets"})
	}
	ls = dedupe(ls)
	if n := countUnowned(ls); n > 0 {
		warns = append(warns, domain.Warning{Kind: domain.WarnPermissionDenied, Message: fmt.Sprintf("owner unknown for %d listening sockets", n)})
	}
	return ls, warns, nil
}

func (c *Collector) fromKernel() ([]domain.Listener, error) {
	tcp, udp, err := c.src.kernel()
	if err != nil {
		return nil, err
	}
	t, err := parsePCBList(tcp, domain.TCP)
	if err != nil {
		return nil, fmt.Errorf("tcp: %w", err)
	}
	u, err := parsePCBList(udp, domain.UDP)
	if err != nil {
		return nil, fmt.Errorf("udp: %w", err)
	}
	// Sockets open and close between the header and the records, so allow
	// slack; a restricted table returns almost nothing.
	if got, want := t.sockets+u.sockets, t.reported+u.reported; got*2 < want {
		return nil, fmt.Errorf("%w (%d of %d sockets visible)", ErrRestricted, got, want)
	}
	return append(t.listeners, u.listeners...), nil
}

// dedupe collapses sockets with the same protocol, address, port, and owner:
// several SO_REUSEPORT sockets become one, and an IPv4 + IPv6 wildcard pair
// becomes one "dual" listener. The result is sorted.
func dedupe(ls []domain.Listener) []domain.Listener {
	type key struct {
		proto domain.Protocol
		addr  string
		port  int
		pid   int
	}
	idx := map[key]int{}
	var out []domain.Listener
	for _, l := range ls {
		k := key{l.Protocol, l.Address, l.Port, -1}
		if l.PID != nil {
			k.pid = *l.PID
		}
		if i, ok := idx[k]; ok {
			if out[i].Family != l.Family {
				out[i].Family = "dual"
			}
			continue
		}
		idx[k] = len(out)
		out = append(out, l)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Protocol != b.Protocol {
			return a.Protocol < b.Protocol
		}
		if a.Port != b.Port {
			return a.Port < b.Port
		}
		return a.Address < b.Address
	})
	return out
}

func countUnowned(ls []domain.Listener) int {
	n := 0
	for _, l := range ls {
		if l.PID == nil {
			n++
		}
	}
	return n
}

// Probe reports whether the kernel socket table is usable from this process:
// nil, ErrRestricted (launched by an unsigned program), or a layout/read error.
func Probe() error {
	_, err := New().fromKernel()
	return err
}
