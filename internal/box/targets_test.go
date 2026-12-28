package box

import (
	"slices"
	"testing"
)

func TestOutside(t *testing.T) {
	required := func(o Outside) (names []string) {
		for _, t := range o.Targets() {
			if t.Required {
				names = append(names, t.Name+"/"+string(t.Kind))
			}
		}
		return names
	}

	for _, tt := range []struct {
		outside Outside
		want    []string
	}{
		{DefaultOutside, []string{"internet-ipv4/tls"}},
		{Outside{IPv6: "2001:db8::1", Host: "example.com", Name: "example.com"}, []string{"internet-ipv6/tls"}},
		{Outside{IPv4: "192.0.2.1", Name: "example.com"}, []string{"internet-ipv4/tcp"}},
	} {
		if err := tt.outside.Validate(); err != nil {
			t.Error(err)
		}
		if got := required(tt.outside); !slices.Equal(got, tt.want) {
			t.Errorf("%+v requires %v, want %v", tt.outside, got, tt.want)
		}
	}

	if (Outside{DNS: "1.1.1.1", Name: "example.com"}).Validate() == nil {
		t.Error("accepted settings that never try the internet")
	}

	if (Outside{IPv4: "192.0.2.1", DNS: "1.1.1.1"}).Validate() == nil {
		t.Error("accepted settings that never try DNS")
	}

	if (Outside{IPv4: "gateway.example.com", Name: "example.com"}).Validate() == nil {
		t.Error("accepted a name, which a box without DNS cannot reach")
	}
}
