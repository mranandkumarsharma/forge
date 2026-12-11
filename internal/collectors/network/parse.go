// Package network discovers listening sockets and their owners.
package network

import (
	"bufio"
	"bytes"
	"strconv"
	"strings"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// lsofArgs lists TCP listeners and UDP sockets, machine-readable, without
// DNS or port-name lookups.
var lsofArgs = []string{"-nP", "-w", "-iTCP", "-sTCP:LISTEN", "-iUDP", "-FpctPn"}

// parseLsof parses `lsof -F pctPn` output.
func parseLsof(out []byte) (ls []domain.Listener, malformed int) {
	var pid int
	var fam string
	var proto domain.Protocol
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			continue
		}
		tag, val := line[0], line[1:]
		switch tag {
		case 'p':
			pid, _ = strconv.Atoi(val)
		case 'f':
			fam, proto = "", ""
		case 't':
			fam = map[string]string{"IPv4": "ipv4", "IPv6": "ipv6"}[val]
		case 'P':
			proto = map[string]domain.Protocol{"TCP": domain.TCP, "UDP": domain.UDP}[val]
		case 'n':
			if strings.Contains(val, "->") || strings.HasSuffix(val, ":*") {
				continue // connected or unbound socket: not a listener
			}
			addr, port, ok := splitColon(val)
			if !ok || proto == "" || fam == "" || pid <= 0 {
				malformed++
				continue
			}
			p := pid
			ls = append(ls, domain.Listener{Protocol: proto, Family: fam, Address: addr, Port: port, PID: &p, Source: "lsof"})
		}
	}
	return ls, malformed
}

// splitColon splits lsof's "addr:port" form: "*:7000", "127.0.0.1:80",
// "[::1]:8080". A "*" port (unbound) is rejected.
func splitColon(s string) (string, int, bool) {
	i := strings.LastIndexByte(s, ':')
	if i <= 0 {
		return "", 0, false
	}
	port, err := strconv.Atoi(s[i+1:])
	if err != nil || port < 0 || port > 65535 {
		return "", 0, false
	}
	addr := strings.TrimSuffix(strings.TrimPrefix(s[:i], "["), "]")
	return addr, port, true
}
