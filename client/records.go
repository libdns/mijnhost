package client

import (
	"strings"

	"github.com/libdns/libdns"
	"github.com/pbergman/libdns-provider"
)

// IsAcmeChallenge reports whether a record is an ACME DNS-01 challenge.
func IsAcmeChallenge(rtype, name string) bool {
	label, _, _ := strings.Cut(name, ".")

	return strings.EqualFold(rtype, "TXT") && strings.EqualFold(label, "_acme-challenge")
}

// Canonical returns a value in one fixed spelling, to compare values with. A
// value that cannot be parsed is returned as it is.
func Canonical(rtype, data string) string {
	rr := libdns.RR{Name: "@", Type: rtype, Data: data}

	if record, err := rr.Parse(); err == nil {
		rr.Data = record.RR().Data
	}

	// libdns writes the parameters of HTTPS and SVCB records in random order.
	return provider.MarshallStrictServiceBinding(&rr).Data
}
