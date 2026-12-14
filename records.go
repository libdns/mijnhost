package mijnhost

import (
	"github.com/libdns/libdns"
	"github.com/libdns/mijnhost/client"
)

// normalize spells records the way they are read from the API, because
// libdns-provider compares values as strings.
func normalize(records []libdns.Record) []libdns.Record {

	var ret = make([]libdns.Record, len(records))

	for i, record := range records {
		rr := record.RR()
		rr.Data = client.Canonical(rr.Type, rr.Data)
		ret[i] = rr
	}

	return ret
}

// restore turns the HTTPS and SVCB records of a result into the libdns type.
func restore(records []libdns.Record, err error) ([]libdns.Record, error) {

	if err != nil {
		return nil, err
	}

	for i, record := range records {
		if v, ok := record.(client.ServiceBindingRecord); ok {
			if records[i], err = v.RR().Parse(); err != nil {
				return nil, err
			}
		}
	}

	return records, nil
}
