package listenerports

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		ports   []intstr.IntOrString
		want    []Range
		wantErr string
	}{
		{name: "integer", ports: []intstr.IntOrString{intstr.FromInt32(9092)}, want: []Range{{9092, 9092}}},
		{name: "string", ports: []intstr.IntOrString{intstr.FromString("9092")}, want: []Range{{9092, 9092}}},
		{name: "range", ports: []intstr.IntOrString{intstr.FromString("9092-9095")}, want: []Range{{9092, 9095}}},
		{name: "range of one port", ports: []intstr.IntOrString{intstr.FromString("9092-9092")}, want: []Range{{9092, 9092}}},
		{name: "every port", ports: []intstr.IntOrString{intstr.FromString("1-65535")}, want: []Range{{1, 65535}}},
		{name: "mixed", ports: []intstr.IntOrString{intstr.FromInt32(9092), intstr.FromString("9093-9095")}, want: []Range{{9092, 9092}, {9093, 9095}}},
		{name: "reversed range", ports: []intstr.IntOrString{intstr.FromString("9095-9092")}, wantErr: `port range "9095-9092" starts after it ends`},
		{name: "integer 0", ports: []intstr.IntOrString{intstr.FromInt32(0)}, wantErr: "port 0 isn't between 1 and 65535"},
		{name: "string 70000", ports: []intstr.IntOrString{intstr.FromString("70000")}, wantErr: `port "70000" isn't`},
		{name: "range end 70000", ports: []intstr.IntOrString{intstr.FromString("9092-70000")}, wantErr: `port "9092-70000" isn't`},
		{name: "not a number", ports: []intstr.IntOrString{intstr.FromString("abc")}, wantErr: `port "abc" isn't`},
		{name: "a sign", ports: []intstr.IntOrString{intstr.FromString("+9092")}, wantErr: `port "+9092" isn't`},
		{name: "a leading zero", ports: []intstr.IntOrString{intstr.FromString("09092")}, wantErr: `port "09092" isn't`},
		{name: "a leading zero in a range", ports: []intstr.IntOrString{intstr.FromString("9092-09095")}, wantErr: `port "9092-09095" isn't`},
		{name: "a space", ports: []intstr.IntOrString{intstr.FromString(" 9092")}, wantErr: `port " 9092" isn't`},
		{name: "open range", ports: []intstr.IntOrString{intstr.FromString("9092-")}, wantErr: `port "9092-" isn't`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(tc.ports)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParseHeld(t *testing.T) {
	tests := []struct {
		name    string
		ports   []intstr.IntOrString
		want    []Range
		wantErr string
	}{
		{name: "a leading zero", ports: []intstr.IntOrString{intstr.FromString("09092")}, want: []Range{{9092, 9092}}},
		{name: "leading zeros in a range", ports: []intstr.IntOrString{intstr.FromString("0009-09095")}, want: []Range{{9, 9095}}},
		{name: "as the CRD writes it", ports: []intstr.IntOrString{intstr.FromInt32(9092), intstr.FromString("9093-9095")}, want: []Range{{9092, 9092}, {9093, 9095}}},
		{name: "0", ports: []intstr.IntOrString{intstr.FromString("00")}, wantErr: `port "00" isn't`},
		{name: "reversed range", ports: []intstr.IntOrString{intstr.FromString("09095-9092")}, wantErr: `port range "09095-9092" starts after it ends`},
		{name: "a sign", ports: []intstr.IntOrString{intstr.FromString("+9092")}, wantErr: `port "+9092" isn't`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseHeld(tc.ports)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestClash(t *testing.T) {
	l := func(addresses []string, ports ...Range) Listener {
		return Listener{Addresses: addresses, Ports: ports}
	}
	tests := []struct {
		name string
		a, b Listener
		want string
	}{
		{name: "same address, same port", a: l([]string{"127.0.0.1"}, Range{9092, 9092}), b: l([]string{"127.0.0.1"}, Range{9092, 9092}), want: "9092 on 127.0.0.1"},
		{name: "same address, overlapping ranges", a: l([]string{"127.0.0.1"}, Range{9092, 9095}), b: l([]string{"127.0.0.1"}, Range{9094, 9099}), want: "9094 on 127.0.0.1"},
		{name: "one shared address", a: l([]string{"10.0.0.2", "10.0.0.1"}, Range{9092, 9092}), b: l([]string{"10.0.0.3", "10.0.0.2"}, Range{9092, 9092}), want: "9092 on 10.0.0.2"},
		{name: "two wildcards", a: l([]string{"0.0.0.0"}, Range{9092, 9092}), b: l([]string{"0.0.0.0"}, Range{9092, 9092}), want: "9092 on every address"},
		{name: "IPv4 and IPv6 wildcards", a: l([]string{"0.0.0.0"}, Range{9092, 9092}), b: l([]string{"::"}, Range{9092, 9092}), want: "9092 on every address"},
		{name: "wildcard and an address", a: l([]string{"0.0.0.0"}, Range{9092, 9092}), b: l([]string{"127.0.0.1"}, Range{9092, 9092}), want: "9092 on 127.0.0.1"},
		{name: "an address and a wildcard", a: l([]string{"127.0.0.1"}, Range{9092, 9092}), b: l([]string{"::"}, Range{9092, 9092}), want: "9092 on 127.0.0.1"},
		{name: "lowest shared port", a: l([]string{"0.0.0.0"}, Range{9000, 9000}, Range{9095, 9099}), b: l([]string{"0.0.0.0"}, Range{9097, 9097}, Range{9090, 9096}), want: "9095 on every address"},
		{name: "localhost and the IPv4 loopback address", a: l([]string{"localhost"}, Range{9092, 9092}), b: l([]string{"127.0.0.1"}, Range{9092, 9092}), want: "9092 on 127.0.0.1"},
		{name: "one IPv6 address written two ways", a: l([]string{"::1"}, Range{9092, 9092}), b: l([]string{"0:0:0:0:0:0:0:1"}, Range{9092, 9092}), want: "9092 on ::1"},
		{name: "an IPv4-mapped IPv6 address", a: l([]string{"::ffff:10.0.0.1"}, Range{9092, 9092}), b: l([]string{"10.0.0.1"}, Range{9092, 9092}), want: "9092 on 10.0.0.1"},
		{name: "the IPv6 wildcard and an IPv6 address", a: l([]string{"::"}, Range{9092, 9092}), b: l([]string{"::1"}, Range{9092, 9092}), want: "9092 on ::1"},
		{name: "the IPv4 wildcard and a name", a: l([]string{"0.0.0.0"}, Range{9092, 9092}), b: l([]string{"kafka.internal"}, Range{9092, 9092}), want: "9092 on kafka.internal"},
		{name: "one name", a: l([]string{"kafka.internal"}, Range{9092, 9092}), b: l([]string{"kafka.internal"}, Range{9092, 9092}), want: "9092 on kafka.internal"},
		{name: "the IPv4 wildcard and an IPv6 address", a: l([]string{"0.0.0.0"}, Range{9092, 9092}), b: l([]string{"::1"}, Range{9092, 9092})},
		{name: "two names", a: l([]string{"kafka.internal"}, Range{9092, 9092}), b: l([]string{"other.internal"}, Range{9092, 9092})},
		{name: "different addresses", a: l([]string{"10.0.0.1"}, Range{9092, 9092}), b: l([]string{"10.0.0.2"}, Range{9092, 9092})},
		{name: "different ports", a: l([]string{"0.0.0.0"}, Range{9092, 9095}), b: l([]string{"0.0.0.0"}, Range{9096, 9099})},
		{name: "no addresses", a: l([]string{"0.0.0.0"}, Range{9092, 9092}), b: l(nil, Range{9092, 9092})},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := Clash(tc.a, tc.b)
			assert.Equal(t, tc.want != "", ok)
			assert.Equal(t, tc.want, got)
			// The same whichever comes first.
			reversed, ok := Clash(tc.b, tc.a)
			assert.Equal(t, tc.want != "", ok)
			assert.Equal(t, tc.want, reversed)
		})
	}
}
