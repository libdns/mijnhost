package client

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/libdns/libdns"
	"github.com/pbergman/libdns-provider"
)

// defaultTTL is what the API gives a new record set when the TTL is left out.
const defaultTTL = 3600

type DNSRecord struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Value string `json:"value"`
	// TTL in seconds. Left out, a record set keeps its TTL, or gets 3600 when
	// it is new. A PUT needs it on every record.
	TTL int `json:"ttl,omitempty"`
	// OldValue is the value to replace, only used by PATCH.
	OldValue string `json:"old_value,omitempty"`
	// spelling is Value as libdns-provider spells it, set when Value has the
	// spelling of the API.
	spelling string
}

func MarshallRRRecord(data *DNSRecord, zone string) *libdns.RR {
	return &libdns.RR{
		Name: libdns.RelativeName(data.Name, zone),
		Type: data.Type,
		TTL:  time.Duration(data.TTL) * time.Second,
		Data: data.Value,
	}
}

func MarshallDNSRecords(data *libdns.RR, zone string) *DNSRecord {
	var record = &DNSRecord{
		Type:  data.Type,
		Name:  libdns.AbsoluteName(data.Name, zone),
		Value: data.Data,
		TTL:   int(data.TTL / time.Second),
	}

	if !strings.HasSuffix(record.Name, ".") {
		record.Name += "."
	}

	return record
}

// recordKey identifies a value of a record set, or the set when value is empty.
type recordKey struct{ name, rtype, value string }

func (r *DNSRecord) set() recordKey {
	return recordKey{name: strings.ToLower(r.Name), rtype: r.Type}
}

func (r *DNSRecord) key() recordKey {
	key := r.set()
	key.value = Canonical(r.Type, cmp.Or(r.spelling, r.Value))

	return key
}

func sameSet(a, b *DNSRecord) bool {
	return a.set() == b.set()
}

func sameValue(a, b *DNSRecord) bool {
	return a.key() == b.key()
}

func (a *ApiClient) SetDNSList(ctx context.Context, zone string, changes provider.ChangeList) ([]libdns.Record, error) {

	if false == changes.Has(provider.Delete|provider.Create) {
		return nil, nil
	}

	if a.control == FullZoneControl {
		return nil, a.replaceZone(ctx, zone, changes)
	}

	return nil, a.updateRecords(ctx, zone, changes)
}

// creations returns the records to create, each value once.
func creations(zone string, changes provider.ChangeList) []*DNSRecord {

	var records []*DNSRecord
	var seen = make(map[recordKey]bool)

	for record := range changes.Iterate(provider.Create) {
		if item := MarshallDNSRecords(record, zone); !seen[item.key()] {
			seen[item.key()] = true
			records = append(records, item)
		}
	}

	return records
}

// replaceZone sends the whole new zone in one call.
func (a *ApiClient) replaceZone(ctx context.Context, zone string, changes provider.ChangeList) error {

	var current = make([]DNSRecord, 0)
	var ttls = make(map[recordKey]int)

	for record := range changes.Iterate(provider.NoChange | provider.Delete) {
		item := MarshallDNSRecords(record, zone)
		current = append(current, *item)
		ttls[item.set()] = item.TTL
		ttls[item.key()] = item.TTL
	}

	var records = make([]DNSRecord, 0, len(current))

	for record := range changes.Iterate(provider.NoChange) {
		records = append(records, *MarshallDNSRecords(record, zone))
	}

	for _, item := range creations(zone, changes) {
		// The API does not report a duplicate in a PUT, so check it here.
		if slices.ContainsFunc(records, func(other DNSRecord) bool { return sameValue(item, &other) }) {
			if IsAcmeChallenge(item.Type, item.Name) {
				continue
			}

			return ErrRecordExists
		}

		if item.TTL == 0 {
			item.TTL = cmp.Or(ttls[item.key()], ttls[item.set()], defaultTTL)
		}

		records = append(records, *item)
	}

	if sameRecords(current, records) {
		return nil
	}

	// The API refuses a PUT without records.
	if len(records) == 0 {
		return a.updateRecords(ctx, zone, changes)
	}

	return a.send(ctx, zone, http.MethodPut, map[string]any{"records": records})
}

// sameRecords compares two zones, ignoring the order of the records.
func sameRecords(a, b []DNSRecord) bool {

	compare := func(x, y DNSRecord) int {
		return cmp.Or(
			strings.Compare(x.Name, y.Name),
			strings.Compare(x.Type, y.Type),
			strings.Compare(x.Value, y.Value),
			cmp.Compare(x.TTL, y.TTL),
		)
	}

	return slices.Equal(slices.SortedFunc(slices.Values(a), compare), slices.SortedFunc(slices.Values(b), compare))
}

// updateRecords applies the changes one record at a time, and leaves all other
// records alone.
//
// A delete and a create of the same name and type are sent as one PATCH. The
// remaining values are added before the remaining ones are deleted, so a record
// set is never empty in between.
func (a *ApiClient) updateRecords(ctx context.Context, zone string, changes provider.ChangeList) error {

	var creates = creations(zone, changes)
	var deletes []*DNSRecord

	for record := range changes.Iterate(provider.Delete) {
		deletes = append(deletes, MarshallDNSRecords(record, zone))
	}

	if len(deletes) > 0 {
		if err := a.useStored(ctx, zone, deletes); err != nil {
			return err
		}
	}

	// Identical values are paired first: that is a change of TTL. Pairing them
	// with another value could change one value into one that is still there.
	for _, match := range []func(a, b *DNSRecord) bool{sameValue, sameSet} {
		var rest []*DNSRecord

		for _, create := range creates {
			i := slices.IndexFunc(deletes, func(old *DNSRecord) bool { return match(create, old) })

			if i < 0 {
				rest = append(rest, create)
				continue
			}

			if err := a.update(ctx, zone, deletes[i], create); err != nil {
				return err
			}

			deletes = slices.Delete(deletes, i, i+1)
		}

		creates = rest
	}

	for _, record := range creates {
		err := a.mutate(ctx, zone, http.MethodPost, record)

		// An interrupted certificate request can leave a challenge behind, and
		// the next attempt asks for the same value again.
		if errors.Is(err, ErrRecordExists) && IsAcmeChallenge(record.Type, record.Name) {
			continue
		}

		if err != nil {
			return err
		}
	}

	for _, record := range deletes {
		err := a.mutate(ctx, zone, http.MethodDelete, &DNSRecord{Type: record.Type, Name: record.Name, Value: record.Value})

		if err != nil && !errors.Is(err, ErrRecordNotFound) {
			return err
		}
	}

	return nil
}

// update changes the record old into record with one PATCH.
func (a *ApiClient) update(ctx context.Context, zone string, old, record *DNSRecord) error {

	var payload = *record
	payload.OldValue = old.Value

	if sameValue(old, record) {
		// Without a TTL there is nothing to change.
		if record.TTL == 0 || record.TTL == old.TTL {
			return nil
		}

		payload.Value = old.Value
	}

	return a.mutate(ctx, zone, http.MethodPatch, &payload)
}

// useStored gives the records the name and value as the API has them. libdns and
// libdns-provider can spell a value in another way, and the API would not find
// it.
func (a *ApiClient) useStored(ctx context.Context, zone string, records []*DNSRecord) error {

	stored, err := a.getRecords(ctx, zone)

	if err != nil {
		return err
	}

	for _, record := range records {
		i := slices.IndexFunc(stored, func(other *DNSRecord) bool { return sameValue(record, a.spelled(other)) })

		if i >= 0 {
			spelling := record.Value
			*record = *stored[i]
			record.spelling = spelling
			stored = slices.Delete(stored, i, i+1)
		}
	}

	return nil
}

// spelled returns record with its value as libdns-provider spells it with the
// flags of this client. Canonical already covers StrictServiceBinding.
func (a *ApiClient) spelled(record *DNSRecord) *DNSRecord {

	var rr = &libdns.RR{Type: record.Type, Data: record.Value}

	if a.flags&provider.StrictTrailingDotTargets != 0 {
		rr = provider.MarshallStrictTrailingDot(rr)
	}

	if a.flags&provider.StrictTXTQuotes != 0 {
		rr = provider.MarshallStrictTXT(rr)
	}

	var ret = *record
	ret.Value = rr.Data

	return &ret
}

// mutate adds (POST), changes (PATCH) or deletes (DELETE) a single record.
func (a *ApiClient) mutate(ctx context.Context, zone string, method string, record *DNSRecord) error {
	return a.send(ctx, zone, method, map[string]any{"record": record})
}

// send writes payload to the records of a zone.
func (a *ApiClient) send(ctx context.Context, zone string, method string, payload any) error {

	var buf = a.buffer.Get()

	defer buf.Close()

	if err := json.NewEncoder(buf).Encode(payload); err != nil {
		return err
	}

	// A bytes.Reader, so that the request can be sent again after a rate limit.
	// It reads a copy, because the transport can still be reading when buf is
	// back in the pool.
	return a.fetch(ctx, a.toDnsPath(zone), method, bytes.NewReader(bytes.Clone(buf.Bytes())), nil)
}

func (a *ApiClient) getRecords(ctx context.Context, zone string) ([]*DNSRecord, error) {

	type recordData struct {
		Domain  string `json:"domain"`
		Records []*DNSRecord
	}

	var object struct {
		Data *recordData `json:"data"`
	}

	if err := a.fetch(ctx, a.toDnsPath(zone), http.MethodGet, nil, &object); err != nil {
		return nil, err
	}

	if object.Data == nil {
		return nil, errors.New("mijn.host: response without data")
	}

	return object.Data.Records, nil
}

func (a *ApiClient) GetDNSList(ctx context.Context, zone string) ([]libdns.Record, error) {

	records, err := a.getRecords(ctx, zone)

	if err != nil {
		return nil, err
	}

	var items = make([]libdns.Record, len(records))

	for i, record := range records {
		items[i] = MarshallRRRecord(record, zone)
	}

	return items, nil
}

var (
	_ provider.Client          = (*ApiClient)(nil)
	_ provider.ZoneAwareClient = (*ApiClient)(nil)
	_ provider.FlagAwareClient = (*ApiClient)(nil)
)
