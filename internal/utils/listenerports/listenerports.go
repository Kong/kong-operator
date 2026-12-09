// Package listenerports reads the ports of Event Gateway listeners, and tells
// where two listeners of a gateway clash: keg can't serve both on a port.
package listenerports

import (
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/util/intstr"
)

// Range is a port, or a range of ports, from First to Last.
type Range struct {
	First, Last int
}

// Listener is what keg binds for a listener: its addresses and its ports.
type Listener struct {
	Addresses []string
	Ports     []Range
}

// Parse returns the ranges of the ports of a listener. A port is a number from
// 1 to 65535, and a range two of them, the first no later than the last: keg
// refuses the whole configuration otherwise.
func Parse(ports []intstr.IntOrString) ([]Range, error) {
	return parsePorts(ports, false)
}

// ParseHeld returns, like Parse, the ranges of the ports of a listener
// already sent, as keg may hold it: a port written with leading zeros, which
// the CRD refuses since, is read as the port it is.
func ParseHeld(ports []intstr.IntOrString) ([]Range, error) {
	return parsePorts(ports, true)
}

func parsePorts(ports []intstr.IntOrString, leadingZeros bool) ([]Range, error) {
	ranges := make([]Range, 0, len(ports))
	for _, p := range ports {
		r, err := parsePort(p, leadingZeros)
		if err != nil {
			return nil, err
		}
		ranges = append(ranges, r)
	}
	return ranges, nil
}

func parsePort(p intstr.IntOrString, leadingZeros bool) (Range, error) {
	if p.Type == intstr.Int {
		n := int(p.IntVal)
		if !inBounds(n) {
			return Range{}, fmt.Errorf("port %d isn't between 1 and 65535", n)
		}
		return Range{First: n, Last: n}, nil
	}
	first, last, isRange := strings.Cut(p.StrVal, "-")
	if !isRange {
		last = first
	}
	a, okA := number(first, leadingZeros)
	b, okB := number(last, leadingZeros)
	if !okA || !okB || !inBounds(a) || !inBounds(b) {
		return Range{}, fmt.Errorf("port %q isn't a port or a range of ports between 1 and 65535", p.StrVal)
	}
	if a > b {
		return Range{}, fmt.Errorf("port range %q starts after it ends", p.StrVal)
	}
	return Range{First: a, Last: b}, nil
}

// number reads a port as the CRD writes it: digits, the first not 0, unless
// leadingZeros.
func number(s string, leadingZeros bool) (int, bool) {
	if s == "" || len(s) > 5 || (s[0] == '0' && !leadingZeros) || strings.TrimLeft(s, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

func inBounds(n int) bool {
	return n >= 1 && n <= 65535
}

// parse returns the IP address an address of a listener binds: localhost is
// the IPv4 loopback address, and an IPv4-mapped IPv6 address the IPv4 one.
// It returns false for an address that isn't an IP address.
func parse(address string) (netip.Addr, bool) {
	if strings.EqualFold(address, "localhost") {
		return netip.AddrFrom4([4]byte{127, 0, 0, 1}), true
	}
	a, err := netip.ParseAddr(address)
	if err != nil {
		return netip.Addr{}, false
	}
	return a.Unmap(), true
}

// Clash returns where the two listeners clash, as "<port> on <address>": the
// first port they share on overlapping addresses. Two addresses overlap when
// they are the same address, however written, or one of them is :: or, for
// IPv4 addresses, 0.0.0.0. The value is the same whichever listener comes
// first.
func Clash(a, b Listener) (string, bool) {
	address, ok := overlap(a.Addresses, b.Addresses)
	if !ok {
		return "", false
	}
	port, ok := sharedPort(a.Ports, b.Ports)
	if !ok {
		return "", false
	}
	return fmt.Sprintf("%d on %s", port, address), true
}

// sharedPort returns the lowest port both lists have.
func sharedPort(a, b []Range) (int, bool) {
	found, lowest := false, 0
	for _, r := range a {
		for _, s := range b {
			first, last := max(r.First, s.First), min(r.Last, s.Last)
			if first <= last && (!found || first < lowest) {
				found, lowest = true, first
			}
		}
	}
	return lowest, found
}

// overlap returns an address both lists of addresses take, as messages
// name it: a specific address over a wildcard, so that it names what both
// bind, and the smallest of them, so that it is the same from both sides.
func overlap(a, b []string) (string, bool) {
	var shared []string
	for _, x := range a {
		for _, y := range b {
			if at, ok := overlapOf(x, y); ok {
				shared = append(shared, at)
			}
		}
	}
	if len(shared) == 0 {
		return "", false
	}
	specific := slices.DeleteFunc(slices.Clone(shared), func(at string) bool { return at == everyAddress })
	if len(specific) > 0 {
		return slices.Min(specific), true
	}
	return everyAddress, true
}

const everyAddress = "every address"

// overlapOf returns what the two addresses both take, if they overlap: the
// specific one, or every address for two wildcards. An address that isn't
// an IP address overlaps the same text, and the wildcards, as it binds some
// address keg resolves.
func overlapOf(x, y string) (string, bool) {
	ax, okX := parse(x)
	ay, okY := parse(y)
	switch {
	case !okX && !okY:
		return x, strings.EqualFold(x, y)
	case !okX:
		return x, ay.IsUnspecified()
	case !okY:
		return y, ax.IsUnspecified()
	case ax.IsUnspecified() && ay.IsUnspecified():
		// :: takes the IPv4 addresses too.
		return everyAddress, true
	case ax.IsUnspecified():
		return ay.String(), covers(ax, ay)
	case ay.IsUnspecified():
		return ax.String(), covers(ay, ax)
	default:
		return ax.String(), ax == ay
	}
}

// covers tells whether binding the wildcard takes the address: :: takes
// every address, 0.0.0.0 every IPv4 one.
func covers(wildcard, a netip.Addr) bool {
	return wildcard.Is6() || a.Is4()
}
