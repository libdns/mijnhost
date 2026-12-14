package mijnhost

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"

	"github.com/libdns/mijnhost/client"
	"github.com/pbergman/http-client-utils"
	"github.com/pbergman/libdns-provider/test"
)

func TestProvider_Unmarshall(t *testing.T) {
	var object *Provider
	var buf = `{
"api_key": "testkey",
"base_uri": "http://127.0.0.1:8080",
"debug_level": 2
}`

	if err := json.Unmarshal([]byte(buf), &object); err != nil {
		t.Fatal(err)
	}

	if object.GetApiKey() != "testkey" {
		t.Fatalf("api key = %s; want %s", object.GetApiKey(), "testkey")
	}

	if object.GetBaseUri().String() != "http://127.0.0.1:8080" {
		t.Fatalf("base uri = %s; want %s", object.GetBaseUri().String(), "http://127.0.0.1:8080")
	}

	if object.DebugOutputLevel() != clientutils.OutputVeryVerbose {
		t.Fatalf("expected debug to be 2 got %d", object.DebugOutputLevel())
	}
}

func TestProvider_UnmarshallControlMode(t *testing.T) {
	for buf, want := range map[string]client.ControleMode{
		`{}`:                          client.RecordLevelControl,
		`{"client_control_mode": 0}`:  client.RecordLevelControl,
		`{"client_control_mode": 1}`:  client.FullZoneControl,
		`{"client_control_mode": ""}`: client.RecordLevelControl,
		`{"client_control_mode": "record_level_control"}`: client.RecordLevelControl,
		`{"client_control_mode": "full_zone_control"}`:    client.FullZoneControl,
		`{"client_control_mode": "full zone control"}`:    client.FullZoneControl,
		`{"client_control_mode": "fullzone"}`:             client.FullZoneControl,
	} {
		var object Provider

		if err := json.Unmarshal([]byte(buf), &object); err != nil {
			t.Fatal(buf, err)
		}

		if object.ClientControl != want {
			t.Errorf("%s: got mode %d, want %d", buf, object.ClientControl, want)
		}
	}

	if err := json.Unmarshal([]byte(`{"client_control_mode": true}`), &Provider{}); err == nil {
		t.Error("expected an error")
	}
}

// TestProvider runs the libdns test suite against the real API. It creates and
// deletes records, so it only runs for the zones named in ZONE. Without ZONE the
// suite would use every domain of the account.
func TestProvider(t *testing.T) {

	if os.Getenv("API_KEY") == "" || os.Getenv("ZONE") == "" {
		t.Skip("set API_KEY and ZONE to test against the real API")
	}

	var object = &Provider{
		ApiKey: os.Getenv("API_KEY"),
	}

	if _, ok := os.LookupEnv("DEBUG"); ok {
		if x, ok := strconv.Atoi(os.Getenv("DEBUG")); ok == nil {
			object.DebugLevel = clientutils.OutputLevel(x)
		}
	}

	test.RunProviderTests(t, object, test.TestAll)
}
