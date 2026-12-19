package mijnhost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libdns/libdns"
	"github.com/libdns/mijnhost/client"
	"github.com/pbergman/http-client-utils"
	"github.com/pbergman/libdns-provider"
	"github.com/pbergman/libdns-provider/test"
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

func txt(name, value string) []libdns.Record {
	return []libdns.Record{libdns.RR{Name: name, Type: "TXT", Data: value}}
}

func TestSuiteAgainstFake(t *testing.T) {
	eachMode(t, func(t *testing.T, mode client.ControleMode) {
		for _, status := range []int{http.StatusOK, http.StatusConflict} {
			t.Run(fmt.Sprintf("duplicate status %d", status), func(t *testing.T) {
				fake, provider := newFake(t, mode, baseRecords...)
				fake.existsStatus = status
				before := fake.dump()
				test.RunProviderTests(t, provider(), test.TestAll)
				// The suite leaves its set records test behind.
				after := slices.DeleteFunc(fake.dump(), func(s string) bool { return strings.Contains(s, "libdns.test") })
				equal(t, after, before)
			})
		}
	})
}

func TestCertificateRequest(t *testing.T) {
	eachMode(t, func(t *testing.T, mode client.ControleMode) {
		records := append(slices.Clone(baseRecords),
			client.DNSRecord{Type: "ALIAS", Name: "alias.example.com.", Value: "other.example.net.", TTL: 3600},
		)
		fake, provider := newFake(t, mode, records...)
		before := fake.dump()
		p := provider()

		// Caddy asks for exactly one record back and deletes that one afterwards.
		added, err := p.AppendRecords(ctx, zone, txt("_acme-challenge.subdomain", "token"))

		if err != nil || len(added) != 1 {
			t.Fatal(added, err)
		}

		removed, err := p.DeleteRecords(ctx, zone, added)

		if err != nil || len(removed) != 1 {
			t.Fatal(removed, err)
		}

		equal(t, fake.dump(), before)
		equal(t, fake.writes(), map[client.ControleMode][]string{
			client.RecordLevelControl: {"POST", "DELETE"},
			client.FullZoneControl:    {"PUT", "PUT"},
		}[mode])
	})
}

func TestTwoValuesOnOneName(t *testing.T) {
	eachMode(t, func(t *testing.T, mode client.ControleMode) {
		fake, provider := newFake(t, mode)
		p := provider()

		first, err := p.AppendRecords(ctx, zone, txt("_acme-challenge", "apex"))

		if err != nil {
			t.Fatal(err)
		}

		if _, err := p.AppendRecords(ctx, zone, txt("_acme-challenge", "wildcard")); err != nil {
			t.Fatal(err)
		}

		if _, err := p.DeleteRecords(ctx, zone, first); err != nil {
			t.Fatal(err)
		}

		equal(t, fake.dump(), []string{"_acme-challenge.example.com. 3600 TXT wildcard"})
	})
}

func TestExistingValue(t *testing.T) {
	eachMode(t, func(t *testing.T, mode client.ControleMode) {
		for _, status := range []int{http.StatusOK, http.StatusConflict} {
			fake, provider := newFake(t, mode)
			fake.existsStatus = status
			p := provider()

			for _, name := range []string{"_acme-challenge.www", "other"} {
				if _, err := p.AppendRecords(ctx, zone, txt(name, "value")); err != nil {
					t.Fatal(err)
				}
			}

			added, err := p.AppendRecords(ctx, zone, txt("_acme-challenge.www", "value"))

			if err != nil || len(added) != 1 {
				t.Fatalf("leftover challenge with status %d: %v %v", status, added, err)
			}

			added, err = p.AppendRecords(ctx, zone, txt("other", "value"))

			if !errors.Is(err, client.ErrRecordExists) || len(added) != 0 {
				t.Fatalf("duplicate with status %d: %v %v", status, added, err)
			}

			equal(t, fake.dump(), []string{
				"_acme-challenge.www.example.com. 3600 TXT value",
				"other.example.com. 3600 TXT value",
			})

			// The same value twice in one call is added once.
			fake.writes()
			twice := append(txt("twice", "v"), txt("twice", "v")...)

			if _, err := p.AppendRecords(ctx, zone, twice); err != nil {
				t.Fatal(err)
			}

			fake.expect(t, "POST")
		}
	})
}

func TestConcurrentProviders(t *testing.T) {
	eachMode(t, func(t *testing.T, mode client.ControleMode) {
		fake, provider := newFake(t, mode)

		var wg sync.WaitGroup

		// Caddy creates more than one provider for a zone. Full zone control is
		// only safe with one, so there the calls share it.
		shared := provider()

		for i := range 20 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				p := shared
				if mode == client.RecordLevelControl {
					p = provider()
				}
				added, err := p.AppendRecords(ctx, zone, txt(fmt.Sprintf("n%d", i), "v"))
				if err != nil || len(added) != 1 {
					t.Error(added, err)
				}
			}()
		}

		wg.Wait()

		if n := len(fake.dump()); n != 20 {
			t.Fatalf("expected 20 records, got %d", n)
		}
	})
}

func TestSetRecords(t *testing.T) {
	eachMode(t, func(t *testing.T, mode client.ControleMode) {
		fake, provider := newFake(t, mode, baseRecords...)
		before := fake.dump()
		p := provider()

		address := func(ip string) libdns.Record {
			return libdns.Address{Name: "@", IP: netip.MustParseAddr(ip), TTL: time.Hour}
		}

		// Setting what is there changes nothing.
		changed, err := p.SetRecords(ctx, zone, []libdns.Record{address("192.0.2.1"), address("192.0.2.2"), address("192.0.2.1")})

		if err != nil || len(changed) != 0 {
			t.Fatal(changed, err)
		}

		equal(t, fake.writes(), nil)
		equal(t, fake.dump(), before)

		// A new value for a CNAME is one change, without a moment without record.
		if _, err := p.SetRecords(ctx, zone, []libdns.Record{libdns.CNAME{Name: "www", Target: "new.example.com."}}); err != nil {
			t.Fatal(err)
		}

		fake.expect(t, "PATCH")

		// Three values from two, then one from three.
		if _, err := p.SetRecords(ctx, zone, []libdns.Record{address("192.0.2.1"), address("192.0.2.3"), address("192.0.2.4")}); err != nil {
			t.Fatal(err)
		}

		fake.expect(t, "PATCH", "POST")

		if _, err := p.SetRecords(ctx, zone, []libdns.Record{address("192.0.2.9")}); err != nil {
			t.Fatal(err)
		}

		fake.expect(t, "PATCH", "DELETE", "DELETE")

		// A different TTL for the same value.
		if _, err := p.SetRecords(ctx, zone, []libdns.Record{libdns.Address{Name: "@", IP: netip.MustParseAddr("192.0.2.9"), TTL: time.Minute}}); err != nil {
			t.Fatal(err)
		}

		fake.expect(t, "PATCH")

		got := slices.DeleteFunc(fake.dump(), func(s string) bool { return !strings.HasPrefix(s, "example.com. ") || !strings.Contains(s, " A ") })
		equal(t, got, []string{"example.com. 60 A 192.0.2.9"})
	})
}

// The API refuses a PUT without records.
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
	eachMode(t, testSetHTTPSRecord)
}

func testSetHTTPSRecord(t *testing.T, mode client.ControleMode) {
	fake, provider := newFake(t, mode, addressRecord)
	p, record := provider(), echRecord()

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

	// Only the first call changes anything.
	fake.expect(t, "POST")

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
	eachMode(t, func(t *testing.T, mode client.ControleMode) {
		for range attempts {
			fake, provider := newFake(t, mode, addressRecord)
			added, err := provider().AppendRecords(ctx, zone, []libdns.Record{echRecord()})

			if err != nil {
				t.Fatal(err)
			}

			wantServiceBinding(t, added)
			equal(t, fake.dump(), []string{storedECH, storedA})
		}
	})
}

// Full zone control replaces the whole zone, so it sends the HTTPS and SVCB
// records that are there already as well.
func TestUnrelatedWritesKeepServiceBindings(t *testing.T) {
	eachMode(t, testUnrelatedWrites)
}

func testUnrelatedWrites(t *testing.T, mode client.ControleMode) {
	fake, provider := newFake(t, mode,
		client.DNSRecord{Type: "HTTPS", Name: "example.com.", Value: `2 . alpn=h3,h2,http/1.1 ech="AJT+DQBG5w=="`, TTL: 300},
		client.DNSRecord{Type: "SVCB", Name: "_dns.example.com.", Value: "1 dns.example.com. alpn=dot port=853", TTL: 3600},
	)
	p, before := provider(), fake.dump()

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
	eachMode(t, func(t *testing.T, mode client.ControleMode) {
		for range attempts {
			fake, provider := newFake(t, mode,
				addressRecord,
				client.DNSRecord{Type: "HTTPS", Name: "example.com.", Value: "1 . port=8443 alpn=h2", TTL: 3600},
			)

			removed, err := provider().DeleteRecords(ctx, zone, []libdns.Record{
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
	})
}

func TestDeleteLastRecords(t *testing.T) {
	eachMode(t, func(t *testing.T, mode client.ControleMode) {
		fake, provider := newFake(t, mode, baseRecords[:2]...)

		removed, err := provider().DeleteRecords(ctx, zone, []libdns.Record{libdns.RR{Name: "@", Type: "A"}})

		if err != nil || len(removed) != 2 {
			t.Fatal(removed, err)
		}

		equal(t, fake.writes(), []string{"DELETE", "DELETE"})
		equal(t, fake.dump(), nil)
	})
}

func TestDeleteNothing(t *testing.T) {
	eachMode(t, func(t *testing.T, mode client.ControleMode) {
		fake, provider := newFake(t, mode, baseRecords...)

		removed, err := provider().DeleteRecords(ctx, zone, txt("absent", "value"))

		if err != nil || len(removed) != 0 {
			t.Fatal(removed, err)
		}

		equal(t, fake.writes(), nil)
	})
}

func TestDebugLogHasNoKey(t *testing.T) {
	eachMode(t, func(t *testing.T, mode client.ControleMode) {
		_, provider := newFake(t, mode)

		for level := 1; level <= 3; level++ {
			var log bytes.Buffer

			p := provider()
			p.SetDebug(clientutils.OutputLevel(level), &log)

			if _, err := p.AppendRecords(ctx, zone, txt(fmt.Sprintf("level%d", level), "v")); err != nil {
				t.Fatal(err)
			}

			if log.Len() == 0 || strings.Contains(log.String(), testKey) {
				t.Fatalf("level %d: %q", level, log.String())
			}
		}
	})
}

func TestRateLimit(t *testing.T) {
	eachMode(t, func(t *testing.T, mode client.ControleMode) {
		fake, provider := newFake(t, mode)
		fake.limited = 2

		if _, err := provider().AppendRecords(ctx, zone, txt("a", "v")); err != nil {
			t.Fatal(err)
		}

		write := map[client.ControleMode]string{client.RecordLevelControl: "POST", client.FullZoneControl: "PUT"}[mode]
		equal(t, fake.writes(), []string{write, write, write})

		fake.limited = 100

		if _, err := provider().AppendRecords(ctx, zone, txt("b", "v")); err == nil {
			t.Fatal("expected an error")
		}

		if n := len(fake.writes()); n != 4 {
			t.Fatalf("expected 4 attempts, got %d", n)
		}
	})
}

func TestRefusedKey(t *testing.T) {
	eachMode(t, func(t *testing.T, mode client.ControleMode) {
		_, provider := newFake(t, mode)
		p := provider()
		p.ApiKey = "wrong"

		_, err := p.AppendRecords(ctx, zone, txt("a", "v"))

		if err == nil || !strings.Contains(err.Error(), "No valid API key set") {
			t.Fatal(err)
		}
	})
}

func TestRedirectDoesNotTakeTheKey(t *testing.T) {
	var reached bool

	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer target.Close()

	source := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusTemporaryRedirect))
	defer source.Close()

	base, _ := url.Parse(source.URL + "/api/v2/")
	p := &Provider{ApiKey: testKey, BaseUri: (*ApiBaseUri)(base)}

	if _, err := p.GetRecords(ctx, zone); err == nil || reached {
		t.Fatal("redirect followed", err)
	}
}

// The library on its own deletes all but the first value here.
func TestSetExistingValues(t *testing.T) {
	eachMode(t, func(t *testing.T, mode client.ControleMode) {
		fake, provider := newFake(t, mode, baseRecords...)
		before := fake.dump()
		p := provider()

		address := func(ip string, ttl time.Duration) libdns.Record {
			return libdns.Address{Name: "@", IP: netip.MustParseAddr(ip), TTL: ttl}
		}

		for _, ttl := range []time.Duration{time.Hour, 0} {
			changed, err := p.SetRecords(ctx, zone, []libdns.Record{address("192.0.2.2", ttl), address("192.0.2.1", ttl)})

			if err != nil || len(changed) != 0 {
				t.Fatal(changed, err)
			}

			equal(t, fake.writes(), nil)
			equal(t, fake.dump(), before)
		}

		changed, err := p.SetRecords(ctx, zone, []libdns.Record{
			address("192.0.2.2", time.Hour), address("192.0.2.1", time.Hour), address("192.0.2.3", time.Hour),
		})

		if err != nil || len(changed) != 1 {
			t.Fatal(changed, err)
		}

		fake.expect(t, "POST")
		equal(t, fake.dump(), slices.Sorted(slices.Values(append(before, "example.com. 3600 A 192.0.2.3"))))
	})
}

// Pairing in the order of the input would change .1 into .2 while .2 exists,
// which merges the two, and the change of .2 would then lose it.
func TestSetPairsIdenticalValuesFirst(t *testing.T) {
	eachMode(t, func(t *testing.T, mode client.ControleMode) {
		fake, provider := newFake(t, mode, baseRecords[:2]...)

		changed, err := provider().SetRecords(ctx, zone, []libdns.Record{
			libdns.Address{Name: "@", IP: netip.MustParseAddr("192.0.2.2"), TTL: time.Minute},
			libdns.Address{Name: "@", IP: netip.MustParseAddr("192.0.2.3"), TTL: time.Minute},
		})

		if err != nil || len(changed) != 2 {
			t.Fatal(changed, err)
		}

		fake.expect(t, "PATCH", "PATCH")
		equal(t, fake.dump(), []string{"example.com. 60 A 192.0.2.2", "example.com. 60 A 192.0.2.3"})
	})
}

func TestSetWithoutTTL(t *testing.T) {
	eachMode(t, func(t *testing.T, mode client.ControleMode) {
		fake, provider := newFake(t, mode, client.DNSRecord{Type: "A", Name: "a.example.com.", Value: "192.0.2.1", TTL: 900})
		p := provider()

		set := func(name, ip string) {
			t.Helper()

			if _, err := p.SetRecords(ctx, zone, []libdns.Record{libdns.Address{Name: name, IP: netip.MustParseAddr(ip)}}); err != nil {
				t.Fatal(err)
			}
		}

		set("a", "192.0.2.1")
		equal(t, fake.writes(), nil)

		// A new value keeps the TTL of the set, a new set gets 3600.
		set("a", "192.0.2.2")
		set("b", "192.0.2.3")
		equal(t, fake.dump(), []string{"a.example.com. 900 A 192.0.2.2", "b.example.com. 3600 A 192.0.2.3"})
	})
}

// libdns spells these values in another way than they are stored here.
// With StrictTXTQuotes libdns-provider asks for "v", while the API has v.
func TestStrictTXTQuotes(t *testing.T) {
	eachMode(t, func(t *testing.T, mode client.ControleMode) {
		stored := client.DNSRecord{Type: "TXT", Name: "x.example.com.", Value: "v", TTL: 3600}
		fake, get := newFake(t, mode, addressRecord, stored)
		p := get()
		p.ClientFlags = int32(provider.StrictAll)

		if _, err := p.SetRecords(ctx, zone, txt("x", "w")); err != nil {
			t.Fatal(err)
		}

		equal(t, fake.dump(), []string{storedA, `x.example.com. 3600 TXT "w"`})

		fake, get = newFake(t, mode, addressRecord, stored)
		p = get()
		p.ClientFlags = int32(provider.StrictAll)

		removed, err := p.DeleteRecords(ctx, zone, txt("x", "v"))

		if err != nil || len(removed) != 1 {
			t.Fatal(removed, err)
		}

		equal(t, fake.dump(), []string{storedA})
	})
}

func TestStoredOtherSpelling(t *testing.T) {
	eachMode(t, func(t *testing.T, mode client.ControleMode) {
		fake, provider := newFake(t, mode,
			client.DNSRecord{Type: "AAAA", Name: "example.com.", Value: "2001:DB8:0::1", TTL: 3600},
			client.DNSRecord{Type: "CAA", Name: "example.com.", Value: "0 issue letsencrypt.org", TTL: 3600},
		)
		p := provider()

		removed, err := p.DeleteRecords(ctx, zone, []libdns.Record{
			libdns.Address{Name: "@", IP: netip.MustParseAddr("2001:db8::1")},
			libdns.CAA{Name: "@", Tag: "issue", Value: "letsencrypt.org"},
		})

		if err != nil || len(removed) != 2 {
			t.Fatal(removed, err)
		}

		equal(t, fake.dump(), nil)
	})
}

// Names may be given absolute or empty, types in lower case.
func TestSetSpelledDifferently(t *testing.T) {
	eachMode(t, func(t *testing.T, mode client.ControleMode) {
		fake, provider := newFake(t, mode, baseRecords...)
		before := fake.dump()

		changed, err := provider().SetRecords(ctx, zone, []libdns.Record{
			libdns.RR{Name: "www.example.com.", Type: "cname", Data: "example.com."},
			libdns.RR{Name: "", Type: "AAAA", Data: "2001:DB8::1"},
		})

		if err != nil || len(changed) != 0 {
			t.Fatal(changed, err)
		}

		equal(t, fake.writes(), nil)
		equal(t, fake.dump(), before)
	})
}

func TestUnreadableRecord(t *testing.T) {
	eachMode(t, func(t *testing.T, mode client.ControleMode) {
		fake, provider := newFake(t, mode, client.DNSRecord{Type: "CAA", Name: "odd.example.com.", Value: "not a caa value", TTL: 3600})
		p := provider()

		if records, err := p.GetRecords(ctx, zone); err == nil {
			t.Fatal(records)
		}

		if _, err := p.AppendRecords(ctx, zone, txt("a", "v")); err == nil {
			t.Fatal("expected an error")
		}

		equal(t, fake.writes(), nil)
	})
}

func TestUserAgent(t *testing.T) {
	fake, provider := newFake(t, client.RecordLevelControl)

	if _, err := provider().GetRecords(ctx, zone); err != nil {
		t.Fatal(err)
	}

	if !strings.HasPrefix(fake.agent, "libdns-mijnhost") {
		t.Fatal(fake.agent)
	}
}
