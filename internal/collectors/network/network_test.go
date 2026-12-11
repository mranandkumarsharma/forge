package network

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"runtime"
	"testing"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// ---- synthetic pcblist_n builder ----

type sock struct {
	vflag         byte
	laddr         net.IP
	lport, fport  uint16
	state         int32 // TCP only
	lastPID, ePID int32
}

type pcbBuf struct {
	b []byte
	n int // sockets added; written to the header's count
}

func newPCB() *pcbBuf {
	h := make([]byte, xinpgenSize)
	binary.LittleEndian.PutUint32(h, xinpgenSize)
	return &pcbBuf{b: h}
}

func (p *pcbBuf) record(kind uint32, fill func(r []byte)) {
	r := make([]byte, roundup64(recordSizes[kind]))
	binary.LittleEndian.PutUint32(r, uint32(recordSizes[kind]))
	binary.LittleEndian.PutUint32(r[4:], kind)
	if fill != nil {
		fill(r)
	}
	p.b = append(p.b, r...)
}

func (p *pcbBuf) add(s sock, tcp bool) *pcbBuf {
	p.n++
	le := binary.LittleEndian
	p.record(xsoInpcb, func(r []byte) {
		binary.BigEndian.PutUint16(r[inpFport:], s.fport)
		binary.BigEndian.PutUint16(r[inpLport:], s.lport)
		r[inpVflag] = s.vflag
		if v4 := s.laddr.To4(); v4 != nil && s.vflag == inpIPv4 {
			copy(r[inpLaddr6+12:], v4)
		} else {
			copy(r[inpLaddr6:], s.laddr.To16())
		}
	})
	p.record(xsoSocket, func(r []byte) {
		le.PutUint32(r[soLastPID:], uint32(s.lastPID))
		le.PutUint32(r[soEPID:], uint32(s.ePID))
	})
	p.record(xsoRcvBuf, nil)
	p.record(xsoSndBuf, nil)
	p.record(xsoStats, nil)
	if tcp {
		p.record(xsoTcpcb, func(r []byte) { le.PutUint32(r[tcpTState:], uint32(s.state)) })
	}
	return p
}

func (p *pcbBuf) bytes() []byte {
	binary.LittleEndian.PutUint32(p.b[4:], uint32(p.n))
	t := make([]byte, xinpgenSize)
	binary.LittleEndian.PutUint32(t, xinpgenSize)
	return append(p.b, t...)
}

func pidOf(l domain.Listener) int {
	if l.PID == nil {
		return -1
	}
	return *l.PID
}

func sampleTCP() []byte {
	return newPCB().
		add(sock{vflag: inpIPv4, laddr: net.ParseIP("127.0.0.1"), lport: 3000, state: tcpsListen, lastPID: 42}, true).
		add(sock{vflag: inpIPv4, laddr: net.ParseIP("127.0.0.1"), lport: 3000, fport: 5555, state: 4, lastPID: 42}, true). // established
		add(sock{vflag: inpIPv6, laddr: net.IPv6unspecified, lport: 8080, state: tcpsListen, lastPID: 9, ePID: 7}, true).
		add(sock{vflag: inpIPv4 | inpIPv6, laddr: net.IPv6unspecified, lport: 5432, state: tcpsListen}, true). // no owner
		bytes()
}

func sampleUDP() []byte {
	return newPCB().
		add(sock{vflag: inpIPv4, laddr: net.IPv4zero, lport: 5353, lastPID: 177}, false).
		add(sock{vflag: inpIPv4, laddr: net.IPv4zero, lport: 60000, fport: 53, lastPID: 99}, false). // connected
		add(sock{vflag: inpIPv4, laddr: net.IPv4zero, lport: 0, lastPID: 98}, false).                // unbound
		bytes()
}

func TestParsePCBList(t *testing.T) {
	res, err := parsePCBList(sampleTCP(), domain.TCP)
	if err != nil {
		t.Fatal(err)
	}
	if res.sockets != 4 {
		t.Errorf("sockets = %d, want 4", res.sockets)
	}
	ls := res.listeners
	type row struct {
		family, addr string
		port, pid    int
	}
	want := []row{{"ipv4", "127.0.0.1", 3000, 42}, {"ipv6", "*", 8080, 7}, {"dual", "*", 5432, -1}}
	if len(ls) != len(want) {
		t.Fatalf("got %+v", ls)
	}
	for i, w := range want {
		if got := (row{ls[i].Family, ls[i].Address, ls[i].Port, pidOf(ls[i])}); got != w {
			t.Errorf("tcp %d = %+v, want %+v", i, got, w)
		}
	}

	ures, err := parsePCBList(sampleUDP(), domain.UDP)
	us := ures.listeners
	if err != nil || len(us) != 1 || us[0].Port != 5353 || pidOf(us[0]) != 177 || us[0].Address != "*" {
		t.Fatalf("udp = %+v, %v", us, err)
	}
}

func TestParsePCBListRejectsUnknownLayout(t *testing.T) {
	var layoutErr *ErrLayout

	// A record whose size differs from what we decode.
	b := sampleTCP()
	binary.LittleEndian.PutUint32(b[xinpgenSize+roundup64(recordSizes[xsoInpcb]):], 112) // the xsocket_n record
	if _, err := parsePCBList(b, domain.TCP); !errors.As(err, &layoutErr) {
		t.Errorf("size mismatch: err = %v", err)
	}
	// Unknown record kind.
	b = sampleTCP()
	binary.LittleEndian.PutUint32(b[xinpgenSize+4:], 0x400)
	if _, err := parsePCBList(b, domain.TCP); !errors.As(err, &layoutErr) {
		t.Errorf("unknown kind: err = %v", err)
	}
	// Bad header.
	if _, err := parsePCBList([]byte{1, 2, 3}, domain.TCP); !errors.As(err, &layoutErr) {
		t.Errorf("bad header: err = %v", err)
	}
	// TCP socket missing its tcpcb.
	b = newPCB().add(sock{vflag: inpIPv4, lport: 1}, false).bytes()
	if _, err := parsePCBList(b, domain.TCP); !errors.As(err, &layoutErr) {
		t.Errorf("incomplete group: err = %v", err)
	}
}

func TestParseLsof(t *testing.T) {
	b, err := os.ReadFile("../../../testdata/network/lsof-F.txt")
	if err != nil {
		t.Fatal(err)
	}
	ls, bad := parseLsof(append(b, []byte("f40\ntIPv4\nPUDP\nn*:*\n")...))
	if bad != 0 || len(ls) != 5 {
		t.Fatalf("bad=%d ls=%+v", bad, ls)
	}
	if ls[3].Address != "::1" || ls[3].Port != 8080 || pidOf(ls[3]) != 26656 {
		t.Errorf("ipv6 row = %+v", ls[3])
	}
}

func fake(tcp, udp []byte, kerr error, lsof []byte, lerr error) *Collector {
	return &Collector{src: sources{
		kernel: func() ([]byte, []byte, error) { return tcp, udp, kerr },
		lsof:   func(context.Context) ([]byte, error) { return lsof, lerr },
	}}
}

func TestCollectFromKernel(t *testing.T) {
	ls, warns, err := fake(sampleTCP(), sampleUDP(), nil, nil, errors.New("lsof must not be needed")).Collect(context.Background())
	if err != nil || len(ls) != 4 {
		t.Fatalf("err=%v ls=%+v", err, ls)
	}
	if len(warns) != 1 || warns[0].Kind != domain.WarnPermissionDenied { // port 5432 has no owner
		t.Errorf("warns = %+v", warns)
	}
}

func TestCollectFallsBackToLsof(t *testing.T) {
	bad := sampleTCP()
	binary.LittleEndian.PutUint32(bad[xinpgenSize:], 1) // corrupt first record length
	lsof := []byte("p4242\ncmyserver\nf3\ntIPv4\nPTCP\nn127.0.0.1:9000\n")
	ls, warns, err := fake(bad, sampleUDP(), nil, lsof, nil).Collect(context.Background())
	if err != nil || len(ls) != 1 || pidOf(ls[0]) != 4242 || ls[0].Source != "lsof" {
		t.Fatalf("err=%v ls=%+v", err, ls)
	}
	if len(warns) != 1 || warns[0].Kind != domain.WarnUnsupported {
		t.Errorf("warns = %+v", warns)
	}
	if _, _, err := fake(nil, nil, errors.New("a"), nil, errors.New("b")).Collect(context.Background()); !errors.Is(err, domain.ErrUnavailable) {
		t.Errorf("both failing: err = %v", err)
	}
}

func TestRestrictedTableFallsBack(t *testing.T) {
	// Header claims 40 sockets but only 4 are returned: restricted.
	tcp := sampleTCP()
	binary.LittleEndian.PutUint32(tcp[4:], 40)
	lsof := []byte("p1\ncx\nf3\ntIPv4\nPTCP\nn127.0.0.1:9000\n")
	ls, warns, err := fake(tcp, sampleUDP(), nil, lsof, nil).Collect(context.Background())
	if err != nil || len(ls) != 1 || ls[0].Source != "lsof" {
		t.Fatalf("err=%v ls=%+v", err, ls)
	}
	if len(warns) != 1 || warns[0].Kind != domain.WarnPermissionDenied {
		t.Errorf("warns = %+v", warns)
	}
}

func TestDedupeMergesFamilies(t *testing.T) {
	pid := 1102
	ls := dedupe([]domain.Listener{
		{Protocol: domain.TCP, Family: "ipv6", Address: "*", Port: 5000, PID: &pid},
		{Protocol: domain.TCP, Family: "ipv4", Address: "*", Port: 5000, PID: &pid},
		{Protocol: domain.TCP, Family: "ipv4", Address: "*", Port: 5000, PID: &pid},
		{Protocol: domain.TCP, Family: "ipv4", Address: "127.0.0.1", Port: 80},
	})
	if len(ls) != 2 || ls[1].Family != "dual" || ls[1].Port != 5000 {
		t.Fatalf("ls = %+v", ls)
	}
}

// TestRealSystem checks the collector on this machine.
//
// Under `go test` the binary is launched by the (unsigned) go tool, so macOS
// usually restricts the kernel socket table; the test then verifies that the
// restriction is detected and lsof finds our listener. When the table is not
// restricted, the kernel decode must agree with lsof on every TCP listener.
// scripts/smoke.sh covers the unrestricted path with a real forge binary.
func TestRealSystem(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip()
	}
	ln4, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln4.Close()
	ln6, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln6.Close()
	own := []*net.TCPAddr{ln4.Addr().(*net.TCPAddr), ln6.Addr().(*net.TCPAddr)}

	c := New()
	find := func(ls []domain.Listener, addr string, port int) *domain.Listener {
		for i := range ls {
			if ls[i].Protocol == domain.TCP && ls[i].Address == addr && ls[i].Port == port {
				return &ls[i]
			}
		}
		return nil
	}

	// Whatever the source, the collector must attribute our listeners to us.
	ls, warns, err := c.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range own {
		if l := find(ls, a.IP.String(), a.Port); l == nil || pidOf(*l) != os.Getpid() {
			t.Errorf("own listener %v: got %+v, want pid %d", a, l, os.Getpid())
		}
	}

	kernel, err := c.fromKernel()
	if errors.Is(err, ErrRestricted) {
		t.Logf("kernel table restricted under go test (expected): %v", err)
		if len(warns) == 0 {
			t.Error("restricted table was not reported as a warning")
		}
		return
	}
	if err != nil {
		t.Fatalf("kernel socket table not decodable on this macOS: %v", err)
	}
	out, err := c.src.lsof(context.Background())
	if err != nil {
		t.Skipf("lsof unavailable: %v", err)
	}
	fromLsof, _ := parseLsof(out)
	// Listeners can open between the kernel read and lsof (CI runners start
	// services in the background), so read the table again afterwards: a
	// listener lsof saw must appear in at least one of the two reads.
	after, err := c.fromKernel()
	if err != nil {
		t.Fatalf("second kernel read: %v", err)
	}
	match := func(o domain.Listener) *domain.Listener {
		for _, ks := range [][]domain.Listener{kernel, after} {
			if l := find(ks, o.Address, o.Port); l != nil && pidOf(*l) == *o.PID {
				return l
			}
		}
		return find(after, o.Address, o.Port)
	}
	for _, o := range fromLsof {
		if o.Protocol != domain.TCP {
			continue // UDP sockets can close between the two reads
		}
		if l := match(o); l == nil || pidOf(*l) != *o.PID {
			t.Errorf("lsof sees %s:%d pid %d; kernel decode has %+v", o.Address, o.Port, *o.PID, l)
		}
	}
}
