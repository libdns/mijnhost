package mijnhost

import (
	"strings"

	"github.com/libdns/libdns"
	"github.com/libdns/mijnhost/client"
)

// normalize spells records the way they are read from the API, because
// libdns-provider compares names, types and values as strings.
func normalize(zone string, records []libdns.Record) []libdns.Record {

	var ret = make([]libdns.Record, len(records))

	for i, record := range records {
		rr := record.RR()
		rr.Name = libdns.RelativeName(libdns.AbsoluteName(rr.Name, zone), zone)
		rr.Type = strings.ToUpper(rr.Type)

		// An empty value matches any value when deleting.
		if rr.Data != "" {
			rr.Data = client.Canonical(rr.Type, rr.Data)
		}

		ret[i] = rr
	}

	return ret
}

// parseAll returns the records as their specific libdns types.
func parseAll(records []libdns.Record) ([]libdns.Record, error) {

	var ret = make([]libdns.Record, len(records))

	for i, record := range records {
		parsed, err := record.RR().Parse()

		if err != nil {
			return nil, err
		}

		ret[i] = parsed
	}

	return ret, nil
}
