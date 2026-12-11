package network

import (
	"net"
	"testing"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// BenchmarkParsePCBList decodes a table of 10,000 TCP sockets.
func BenchmarkParsePCBList(b *testing.B) {
	p := newPCB()
	for i := 0; i < 10000; i++ {
		p.add(sock{vflag: inpIPv4, laddr: net.ParseIP("127.0.0.1"), lport: uint16(1024 + i%60000), state: int32(1 + i%5), lastPID: int32(i)}, true)
	}
	buf := p.bytes()
	b.SetBytes(int64(len(buf)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := parsePCBList(buf, domain.TCP); err != nil {
			b.Fatal(err)
		}
	}
}
