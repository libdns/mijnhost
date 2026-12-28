# Mijn Host for `libdns`

This package implements the libdns interfaces for the [Mijn Host API](https://mijn.host/api/doc/)

## Authenticating

To authenticate, you need to create an api key [here](https://mijn.host/cp/account/api/).

The key can be a personal access token (`mh_pat_...`, scope `domains:write`) or
an older API key.

## How records are changed

The operations come from
[libdns-provider](https://github.com/pbergman/libdns-provider). How its changes
are written to the zone is set with `ClientControl`, or `client_control_mode` in
JSON:

| Mode | JSON value | Writes |
| --- | --- | --- |
| `client.RecordLevelControl` (default) | `0` | Records are added (`POST`), changed (`PATCH`) and deleted (`DELETE`) one at a time. |
| `client.FullZoneControl` | `1`, `"full_zone_control"` | The whole zone is replaced with one `PUT`. |

```go
p := &mijnhost.Provider{
	ApiKey:        "***************************",
	ClientControl: client.FullZoneControl, // import "github.com/libdns/mijnhost/client"
}
```

The strings are lower case (`full_zone_control`, `full zone control`, `fullzone`
and similar). Any other string selects record level control.

With record level control, records the provider was not asked to change are not
touched. A change of value is one `PATCH`, and new values are added before old
ones are deleted, so a record set is never empty in between. A call with several
records is not atomic: when it fails, part of the changes may have been made.

Full zone control needs fewer requests, but writes every record of the zone back
as it was read. A change made by another program in the meantime is lost. So is
one made by another `Provider` in the same program, because each has its own
lock. Use it only when a single `Provider` writes the zone.

The API refuses a `PUT` without records, so when no record would be left, the
records are deleted one at a time.

In both modes:

- Adding a value that already exists is an error, except for `_acme-challenge`
  TXT records, so that an interrupted certificate request can be tried again.
- A record without a TTL keeps the TTL of its record set, or gets 3600 when the
  set is new.
- Reading a zone fails when it holds a record that `libdns` cannot parse.

## Example

Here's a minimal example of how to get all your DNS records using this `libdns` provider

```go
package main

import (
	"context"
	"fmt"
	"os"
	"text/tabwriter"
	
	"github.com/pbergman/libdns-provider"
	"github.com/libdns/mijnhost"
)

func main() { 
	var p = &mijnhost.Provider{
		ApiKey: "***************************",
    }

	zones, err := p.ListZones(context.Background())

	if err != nil {
		panic(err)
	}

	var writer = tabwriter.NewWriter(os.Stdout, 0, 0, 1, ' ', tabwriter.Debug)

	for _, zone := range zones {
		records, err := p.GetRecords(context.Background(), zone.Name)

		if err != nil {
			panic(err)
		}

		for _, record := range provider.RecordIterator(&records) {
			_, _ = fmt.Fprintf(writer, "%s\t%v\t%s\t%s\n", record.Name, record.TTL.Seconds(), record.Type, record.Data)
		}

	}

	_ = writer.Flush()
}
```

## Debugging

This library provides the ability to debug the request/response communication with the API server.

To enable debugging, simply set the `debugging` property to `true`:
```go
	var provider = &mijnhost.Provider{
		ApiKey: "***************************",
		DebugLevel: provider.OutputDebug,
    }

	zones, err := provider.ListZones(context.Background())

	if err != nil {
		panic(err)
	}

	records, err := provider.GetRecords(context.Background(), "example.nl")
```

```shell
........................
[c] GET /api/v2/domains/example.nl/dns HTTP/1.1
[c] Host: mijn.host
[c] Accept: application/json
[c] Content-Type: application/json
[c] User-Agent: libdns-client/1.0
[c] 
[s] HTTP/2.0 200 OK
[s] Connection: close
[s] Content-Security-Policy: frame-ancestors 'self';
[s] Content-Type: application/json
[s] Date: Wed, 24 Sep 2025 08:46:46 GMT
[s] Feature-Policy: autoplay 'none'; camera 'none'; encrypted-media 'self'; fullscreen 'self'; geolocation 'none'; microphone 'none'; midi 'none'; payment 'none'; vr 'none'
[s] Permissions-Policy: accelerometer=(), ambient-light-sensor=(), autoplay=(self), battery=(), camera=(), cross-origin-isolated=(self), display-capture=(self), document-domain=(self), encrypted-media=(self), execution-while-not-rendered=(self), execution-while-out-of-viewport=(self), fullscreen=(self), geolocation=(self), gyroscope=(), keyboard-map=(self), magnetometer=(), microphone=(), midi=(), navigation-override=(), payment=(self), picture-in-picture=(self), publickey-credentials-get=(self), screen-wake-lock=(), sync-xhr=(self), usb=(), web-share=(self), xr-spatial-tracking=(self), clipboard-read=(), clipboard-write=(self), gamepad=(), speaker-selection=(), conversion-measurement=(), focus-without-user-activation=(), hid=(), idle-detection=(), interest-cohort=(), serial=(), sync-script=(), trust-token-redemption=(), unload=(), window-placement=(), vertical-scroll=()
[s] Referrer-Policy: strict-origin-when-cross-origin
[s] Server: Apache/2
[s] Strict-Transport-Security: max-age=31536000
[s] Vary: User-Agent
[s] X-Content-Type-Options: nosniff
[s] X-Frame-Options: SAMEORIGIN
[s] X-Xss-Protection: 1; mode=block
[s] 
[s] {"status":200,"status_description":"Request successful","data":{"domain":"example.nl","records":.....
```

This will by default write to stdout but can set to any `io.Writer` by also setting the `DebugOut` property. 

```go
    var provider = &mijnhost.Provider{
        ApiKey: "***************************",
        DebugLevel: provider.OutputDebug,
        DebugOut: log.Writer(),
    }
```



## Testing

`go test` runs against a fake API and needs no key.

### Provider integration tests

To also run the test suite against the real API, name a zone that holds nothing
important. The suite creates and deletes records in it:

```shell
API_KEY=<MIJN_HOST_KEY> ZONE=example.nl. go test -run 'TestProvider$' -v
```

Set `DEBUG` to log the API calls: `1` for one line per request, `2` adds the
headers and `3` the bodies. The key is not logged.
