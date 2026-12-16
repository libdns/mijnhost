package mijnhost

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libdns/libdns"
	"github.com/libdns/mijnhost/client"
)

var ctx = context.Background()

const zone = "example.com."

// libdns writes parameters in random order, so one attempt proves nothing.
const attempts = 30

func equal(t *testing.T, got, want []string) {
	t.Helper()

	if !slices.Equal(got, want) {
		t.Fatalf("got:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// echRecord is what Caddy publishes for Encrypted Client Hello.
func echRecord() libdns.ServiceBinding {
	return libdns.ServiceBinding{
		Scheme: "https", Name: "@", TTL: 5 * time.Minute, Priority: 2, Target: ".",
		Params: libdns.SvcParams{"ech": {"AJT+DQBG5w=="}, "alpn": {"h3", "h2", "http/1.1"}},
	}
}

const (
	storedA   = `example.com. 3600 A 192.0.2.1`
	storedECH = `example.com. 300 HTTPS 2 . alpn=h3,h2,http/1.1 ech="AJT+DQBG5w=="`
)

var addressRecord = client.DNSRecord{Type: "A", Name: "example.com.", Value: "192.0.2.1", TTL: 3600}

func wantServiceBinding(t *testing.T, records []libdns.Record) {
	t.Helper()

	if len(records) != 1 {
		t.Fatalf("got %d records: %v", len(records), records)
	}

	if _, ok := records[0].(libdns.ServiceBinding); !ok {
		t.Fatalf("got %T", records[0])
	}
}

func TestSetHTTPSRecord(t *testing.T) {
	fake, p := newFake(t, addressRecord)
	record := echRecord()

	for i := range attempts {
		set, err := p.SetRecords(ctx, zone, []libdns.Record{record})

		if err != nil {
			t.Fatal(err)
		}

		if i == 0 {
			wantServiceBinding(t, set)
		}
	}

	// The same value written out in the other order.
	other := libdns.RR{Name: "@", Type: "HTTPS", TTL: 5 * time.Minute, Data: `2 . ech=AJT+DQBG5w== alpn=h3,h2,http/1.1`}

	if _, err := p.SetRecords(ctx, zone, []libdns.Record{other}); err != nil {
		t.Fatal(err)
	}

	if fake.puts != 1 {
		t.Fatalf("got %d writes, want 1", fake.puts)
	}

	equal(t, fake.dump(), []string{storedECH, storedA})

	got, err := p.GetRecords(ctx, zone)

	if err != nil {
		t.Fatal(err)
	}

	wantServiceBinding(t, slices.DeleteFunc(got, func(r libdns.Record) bool { return r.RR().Type == "A" }))

	removed, err := p.DeleteRecords(ctx, zone, []libdns.Record{record})

	if err != nil {
		t.Fatal(err)
	}

	wantServiceBinding(t, removed)
	equal(t, fake.dump(), []string{storedA})
}

func TestAppendHTTPSRecord(t *testing.T) {
	for range attempts {
		fake, p := newFake(t, addressRecord)
		added, err := p.AppendRecords(ctx, zone, []libdns.Record{echRecord()})

		if err != nil {
			t.Fatal(err)
		}

		wantServiceBinding(t, added)
		equal(t, fake.dump(), []string{storedECH, storedA})
	}
}

// Every write replaces the whole zone, so it sends the HTTPS and SVCB records
// that are there already as well.
func TestUnrelatedWritesKeepServiceBindings(t *testing.T) {
	fake, p := newFake(t,
		client.DNSRecord{Type: "HTTPS", Name: "example.com.", Value: `2 . alpn=h3,h2,http/1.1 ech="AJT+DQBG5w=="`, TTL: 300},
		client.DNSRecord{Type: "SVCB", Name: "_dns.example.com.", Value: "1 dns.example.com. alpn=dot port=853", TTL: 3600},
	)
	before := fake.dump()

	for range attempts {
		challenge := []libdns.Record{libdns.TXT{Name: "_acme-challenge", Text: "token"}}

		if _, err := p.AppendRecords(ctx, zone, challenge); err != nil {
			t.Fatal(err)
		}

		challenge = []libdns.Record{libdns.TXT{Name: "_acme-challenge", Text: "other"}}

		if _, err := p.SetRecords(ctx, zone, challenge); err != nil {
			t.Fatal(err)
		}

		if _, err := p.DeleteRecords(ctx, zone, challenge); err != nil {
			t.Fatal(err)
		}

		equal(t, fake.dump(), before)
	}
}

// libdns spells this value in another way than it is stored here.
func TestStoredSpelling(t *testing.T) {
	for range attempts {
		fake, p := newFake(t,
			addressRecord,
			client.DNSRecord{Type: "HTTPS", Name: "example.com.", Value: "1 . port=8443 alpn=h2", TTL: 3600},
		)

		removed, err := p.DeleteRecords(ctx, zone, []libdns.Record{
			libdns.ServiceBinding{
				Scheme: "https", Name: "@", Priority: 1, Target: ".",
				Params: libdns.SvcParams{"alpn": {"h2"}, "port": {"8443"}},
			},
		})

		if err != nil {
			t.Fatal(err)
		}

		wantServiceBinding(t, removed)
		equal(t, fake.dump(), []string{storedA})
	}
}
