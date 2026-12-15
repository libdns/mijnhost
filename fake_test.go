package mijnhost

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/libdns/mijnhost/client"
)

// fakeAPI is a stand-in for the mijn.host DNS endpoint. Like the real API it
// refuses a PUT with an HTTPS or SVCB value that has its parameters out of key
// order, and a PUT without records.
type fakeAPI struct {
	mutex   sync.Mutex
	records []client.DNSRecord
	puts    int
}

func newFake(t *testing.T, records ...client.DNSRecord) (*fakeAPI, *Provider) {
	fake := &fakeAPI{records: slices.Clone(records)}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)

	base, err := url.Parse(server.URL + "/api/v2/")

	if err != nil {
		t.Fatal(err)
	}

	return fake, &Provider{ApiKey: "test", BaseUri: (*ApiBaseUri)(base), ClientControl: client.FullZoneControl}
}

func reply(w http.ResponseWriter, code int, description string, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"status": code, "status_description": description, "data": data})
}

// ordered reports whether the parameters of an HTTPS or SVCB value are in key
// order. It only knows the keys that the tests use.
func ordered(value string) bool {
	numbers := map[string]int{"alpn": 1, "no-default-alpn": 2, "port": 3, "ipv4hint": 4, "ech": 5, "ipv6hint": 6}
	fields := strings.Fields(value)
	last := 0

	for _, field := range fields[min(2, len(fields)):] {
		key, _, _ := strings.Cut(field, "=")

		if numbers[key] <= last {
			return false
		}

		last = numbers[key]
	}

	return true
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mutex.Lock()
	defer f.mutex.Unlock()

	if r.URL.Path != "/api/v2/domains/example.com/dns" {
		reply(w, 404, "Unknown endpoint", nil)
		return
	}

	switch r.Method {
	case http.MethodGet:
		reply(w, 200, "Request successful", map[string]any{"domain": "example.com", "records": f.records})
	case http.MethodPut:
		var body struct{ Records []client.DNSRecord }

		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Records) == 0 {
			reply(w, 400, "No records provided", nil)
			return
		}

		for _, record := range body.Records {
			if (record.Type == "HTTPS" || record.Type == "SVCB") && !ordered(record.Value) {
				reply(w, 400, "Not in expected format", nil)
				return
			}
		}

		f.records = body.Records
		f.puts++
		reply(w, 200, "DNS successfully updated", nil)
	default:
		reply(w, 405, "Wrong request method", nil)
	}
}

func (f *fakeAPI) dump() []string {
	f.mutex.Lock()
	defer f.mutex.Unlock()

	var ret []string

	for _, r := range f.records {
		ret = append(ret, fmt.Sprintf("%s %d %s %s", r.Name, r.TTL, r.Type, r.Value))
	}

	slices.Sort(ret)

	return ret
}
