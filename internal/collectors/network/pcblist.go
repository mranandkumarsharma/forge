package network

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// The kernel exports its socket table through the net.inet.{tcp,udp}.pcblist_n
// sysctls as a sequence of records, each starting with (u32 len, u32 kind).
// The record structs (xinpcb_n, xsocket_n, xtcpcb_n) are private XNU types
// declared under #pragma pack(4); they are not in the public SDK, so offsets
// come from the XNU sources and are confirmed against lsof on a live system
// (docs/platform-notes.md). Every record's length is checked against the
// expected size: on any mismatch Forge refuses the data rather than guess.

const (
	xsoSocket = 0x001
	xsoRcvBuf = 0x002
	xsoSndBuf = 0x004
	xsoStats  = 0x008
	xsoInpcb  = 0x010
	xsoTcpcb  = 0x020

	tcpsListen = 1 // TCPS_LISTEN

	inpIPv4 = 0x1 // INP_IPV4
	inpIPv6 = 0x2 // INP_IPV6

	xinpgenSize = 24
)

// recordSizes are the exact record lengths this decoder understands.
var recordSizes = map[uint32]int{
	xsoSocket: 104, xsoRcvBuf: 32, xsoSndBuf: 32, xsoStats: 136, xsoInpcb: 104, xsoTcpcb: 204,
}

// Field offsets within records (pack(4) layout).
const (
	inpFport  = 16 // u_short, network order
	inpLport  = 18 // u_short, network order
	inpVflag  = 44 // u_char
	inpFaddr6 = 48 // in6_addr; IPv4 in the last 4 bytes
	inpLaddr6 = 64
	soUID     = 64 // uid_t
	soLastPID = 68 // pid_t
	soEPID    = 72 // pid_t (effective owner for delegated sockets)
	tcpTState = 36 // int
)

// ErrRestricted means the kernel returned only a fraction of the sockets it
// reports. macOS does this when the calling process was launched by an
// unsigned program (for example `go run`, `go test`, or a tool built with
// Go): such a process sees only its own sockets.
var ErrRestricted = errors.New("kernel socket table restricted to Forge's own sockets: Forge was launched by an unsigned program; run the forge binary directly from a terminal")

// ErrLayout means the kernel data did not match the known record layout.
type ErrLayout struct{ Detail string }

func (e *ErrLayout) Error() string { return "unrecognized kernel socket table layout: " + e.Detail }

func roundup64(n int) int {
	if n <= 0 {
		return 8
	}
	return 1 + ((n - 1) | 7)
}

// socketRec accumulates the records describing one socket.
type socketRec struct {
	inpcb, socket, tcpcb []byte
}

// pcbResult is one decoded pcblist_n buffer.
type pcbResult struct {
	listeners []domain.Listener
	sockets   int // socket record groups returned
	reported  int // socket count the kernel reports in the header
}

// parsePCBList decodes one pcblist_n buffer into listeners: TCP sockets in
// LISTEN state, or UDP sockets bound locally with no foreign port.
func parsePCBList(b []byte, proto domain.Protocol) (pcbResult, error) {
	var res pcbResult
	le := binary.LittleEndian
	if len(b) < xinpgenSize || int(le.Uint32(b)) != xinpgenSize {
		return res, &ErrLayout{fmt.Sprintf("bad header (%d bytes)", len(b))}
	}
	res.reported = int(le.Uint32(b[4:]))
	var cur socketRec
	flush := func() error {
		if cur.inpcb == nil && cur.socket == nil {
			return nil
		}
		if cur.inpcb == nil || cur.socket == nil || (proto == domain.TCP && cur.tcpcb == nil) {
			return &ErrLayout{"incomplete socket record group"}
		}
		res.sockets++
		if l, ok := decodeListener(cur, proto); ok {
			res.listeners = append(res.listeners, l)
		}
		cur = socketRec{}
		return nil
	}

	p := xinpgenSize
	for p+8 <= len(b) {
		n := int(le.Uint32(b[p:]))
		kind := le.Uint32(b[p+4:])
		if n == xinpgenSize { // trailing xinpgen
			break
		}
		want, known := recordSizes[kind]
		if !known {
			return res, &ErrLayout{fmt.Sprintf("unknown record kind %#x", kind)}
		}
		if n != want || p+n > len(b) {
			return res, &ErrLayout{fmt.Sprintf("record kind %#x has length %d, expected %d", kind, n, want)}
		}
		rec := b[p : p+n]
		switch kind {
		case xsoInpcb:
			if err := flush(); err != nil {
				return res, err
			}
			cur.inpcb = rec
		case xsoSocket:
			cur.socket = rec
		case xsoTcpcb:
			cur.tcpcb = rec
		}
		p += roundup64(n)
	}
	if err := flush(); err != nil {
		return res, err
	}
	return res, nil
}

func decodeListener(r socketRec, proto domain.Protocol) (domain.Listener, bool) {
	le := binary.LittleEndian
	switch proto {
	case domain.TCP:
		if int32(le.Uint32(r.tcpcb[tcpTState:])) != tcpsListen {
			return domain.Listener{}, false
		}
	case domain.UDP:
		if binary.BigEndian.Uint16(r.inpcb[inpFport:]) != 0 {
			return domain.Listener{}, false // connected
		}
	}
	port := int(binary.BigEndian.Uint16(r.inpcb[inpLport:]))
	if port == 0 {
		return domain.Listener{}, false // not bound
	}
	vflag := r.inpcb[inpVflag]
	l := domain.Listener{Protocol: proto, Port: port, Source: "kernel"}
	switch {
	case vflag&inpIPv4 != 0 && vflag&inpIPv6 != 0:
		l.Family = "dual"
	case vflag&inpIPv6 != 0:
		l.Family = "ipv6"
	case vflag&inpIPv4 != 0:
		l.Family = "ipv4"
	default:
		return domain.Listener{}, false
	}
	if l.Family == "ipv4" {
		l.Address = net.IP(r.inpcb[inpLaddr6+12 : inpLaddr6+16]).String()
	} else {
		l.Address = net.IP(r.inpcb[inpLaddr6 : inpLaddr6+16]).String()
	}
	if l.Address == "0.0.0.0" || l.Address == "::" {
		l.Address = "*"
	}
	pid := int(int32(le.Uint32(r.socket[soEPID:])))
	if pid <= 0 {
		pid = int(int32(le.Uint32(r.socket[soLastPID:])))
	}
	if pid > 0 {
		l.PID = &pid
	}
	return l, true
}
