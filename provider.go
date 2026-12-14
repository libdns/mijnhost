// Package mijnhost implements the libdns interfaces for the mijn.host API.
//
// By default records are changed one at a time (POST, PATCH and DELETE), so
// records the provider was not asked to change are not touched. With
// client.FullZoneControl the whole zone is replaced in one call instead. In
// both modes a call with several records that fails returns no records, and with
// record level control part of the changes may have been made.
package mijnhost

import (
	"context"
	"io"
	"os"
	"sync"

	"github.com/libdns/libdns"
	"github.com/libdns/mijnhost/client"
	"github.com/pbergman/http-client-utils"
	"github.com/pbergman/libdns-provider"
)

type Client interface {
	provider.Client
	provider.ZoneAwareClient
	provider.FlagAwareClient
}

type Provider struct {
	// ApiKey used for authenticating the mijn.host api, either a personal access
	// token or an older API key, see:
	// https://mijn.host/api/doc/doc-343216
	ApiKey string `json:"api_key"`
	// BaseUri used for the api calls and will default to https://mijn.host/api/v2/
	BaseUri *ApiBaseUri `json:"base_uri"`

	// DebugLevel sets the verbosity for logging API requests and responses.
	DebugLevel clientutils.OutputLevel `json:"debug_level"`
	// DebugOut defines the output destination for debug logs.
	// Defaults to standard output (STDOUT).
	DebugOut io.Writer `json:"-"`

	// UserAgent identifies this client so it is easily distinguishable
	// among connected agents in the API panel.
	UserAgent string `json:"user_agent"`

	// ClientFlags controls optional client behavior, including strict record
	// normalization. Defaults to StrictServiceBinding when unset (zero).
	// Set to -1 to disable all strict normalization flags.
	// See ClientFlag documentation for available flags:
	// https://github.com/pbergman/libdns-provider/blob/master/client.go#L11
	ClientFlags int32 `json:"client_flags"`

	// ClientControl has two modes:
	// - RecordLevelControl (default): updates records individually.
	// - FullZoneControl: replaces the entire zone in a single call.
	//   While this is much faster, it can encounter race conditions if
	//   another program or Provider modifies the zone simultaneously, as
	//   updates may be overwritten.
	ClientControl client.ControleMode `json:"client_control_mode"`

	client Client
	mutex  sync.RWMutex
	once   sync.Once
}

func (p *Provider) init() {

	if nil == p.BaseUri {
		p.BaseUri = DefaultApiBaseUri()
	}

	if nil == p.DebugOut {
		p.DebugOut = os.Stdout
	}

	switch p.ClientFlags {
	case -1:
		p.ClientFlags = 0
	case 0:
		p.ClientFlags = int32(provider.StrictServiceBinding)
	}

	if "" == p.UserAgent {
		p.UserAgent = clientutils.DefaultUserAgent[Provider]()
	}
}

func (p *Provider) getClient() Client {

	p.once.Do(func() {
		p.init()
		p.client = client.NewApiClient(p, p.ClientControl)
	})

	return p.client
}

func (p *Provider) GetRecords(ctx context.Context, zone string) ([]libdns.Record, error) {
	return provider.GetRecords(ctx, &p.mutex, p.getClient(), zone)
}

// AppendRecords adds the records to the zone and returns them.
//
// Adding a value that is already there is an error, except for a TXT record
// named _acme-challenge.
func (p *Provider) AppendRecords(ctx context.Context, zone string, recs []libdns.Record) ([]libdns.Record, error) {

	ret, err := parseAll(recs)

	if err != nil {
		return nil, err
	}

	// The library leaves a leftover challenge out of its result, but certmagic
	// expects it back. Without an error all input records are in the zone.
	if _, err := provider.AppendRecords(ctx, &p.mutex, p.getClient(), zone, normalize(zone, ret)); err != nil {
		return nil, err
	}

	return ret, nil
}

func (p *Provider) SetRecords(ctx context.Context, zone string, recs []libdns.Record) ([]libdns.Record, error) {
	return provider.SetRecords(ctx, &p.mutex, p.getClient(), zone, normalize(zone, recs))
}

func (p *Provider) DeleteRecords(ctx context.Context, zone string, recs []libdns.Record) ([]libdns.Record, error) {
	return provider.DeleteRecords(ctx, &p.mutex, p.getClient(), zone, normalize(zone, recs))
}

func (p *Provider) ListZones(ctx context.Context) ([]libdns.Zone, error) {
	return provider.ListZones(ctx, &p.mutex, p.getClient())
}

// Interface guards
var (
	_ client.ApiClientConfig = (*Provider)(nil)
	_ libdns.RecordGetter    = (*Provider)(nil)
	_ libdns.RecordAppender  = (*Provider)(nil)
	_ libdns.RecordSetter    = (*Provider)(nil)
	_ libdns.RecordDeleter   = (*Provider)(nil)
	_ libdns.ZoneLister      = (*Provider)(nil)
)
