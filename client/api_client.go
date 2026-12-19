package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/pbergman/http-client-utils"
	"github.com/pbergman/libdns-provider"
)

// ControleMode is how changes are written to a zone.
type ControleMode uint8

func (c *ControleMode) UnmarshalJSON(b []byte) error {
	var x int

	if err := json.Unmarshal(b, &x); err == nil {
		*c = ControleMode(x)
		return nil
	}

	var z string

	if err := json.Unmarshal(b, &z); err != nil {
		return errors.New("invalid controle mode")
	}

	if regexp.MustCompile(`full(_|\s)?zone((_|\s)?control)?`).Match([]byte(z)) {
		*c = FullZoneControl
	}

	return nil
}

const (
	// RecordLevelControl adds, changes and deletes records one at a time.
	RecordLevelControl ControleMode = iota
	// FullZoneControl replaces the whole zone in a single call.
	FullZoneControl
)

func NewApiClient(config ApiClientConfig, mode ControleMode) *ApiClient {

	// The key is added below the debug transport, so that it is not logged.
	var transport http.RoundTripper = clientutils.NewTransportHandler(
		http.DefaultTransport,
		clientutils.HeadersModifier(map[string][]string{
			"Api-Key": {config.GetApiKey()},
		}),
	)

	// Is nil when config has no debug settings, which turns logging off.
	debug, _ := config.(clientutils.DebugConfig)

	if debug != nil {
		transport = clientutils.NewDebugTransport(transport, debug)
	}

	transport = clientutils.NewRetryTransport(
		timeoutTransport{inner: transport, timeout: requestTimeout},
		retryConfig{},
		clientutils.NewDebugLogger(debug, clientutils.OutputVerbose),
		retryAfter,
	)

	var pool = clientutils.NewBufferPool()

	return &ApiClient{
		buffer:  pool,
		control: mode,
		flags:   config.GetFlags(),
		client: clientutils.SetBufferPool(&http.Client{
			Transport: clientutils.NewTransportHandler(
				transport,
				clientutils.BaseURIModifier(config.GetBaseUri()),
				clientutils.UserAgentModifier[ApiClient](config.GetUserAgent()),
				clientutils.HeadersModifier(map[string][]string{
					"Content-Type": {"application/json"},
					"Accept":       {"application/json"},
				}),
			),
			// A redirected request goes through the transport again, which
			// would send the API key to the target, even on another host.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}, pool),
	}
}

type ApiClient struct {
	client  *http.Client
	flags   provider.ClientFlag
	buffer  *clientutils.BufferPool
	control ControleMode
}

func (a *ApiClient) Flags() provider.ClientFlag {
	return a.flags
}

func (a *ApiClient) toDnsPath(domain string) string {
	return fmt.Sprintf("domains/%s/dns", url.PathEscape(strings.TrimSuffix(domain, ".")))
}

// fetch sends one API request. When object is not nil the response body is
// decoded into it.
func (a *ApiClient) fetch(ctx context.Context, path string, method string, body io.Reader, object any) error {

	request, err := http.NewRequestWithContext(ctx, method, path, body)

	if err != nil {
		return err
	}

	response, err := a.client.Do(request)

	if err != nil {
		return err
	}

	defer response.Body.Close()

	data, err := io.ReadAll(response.Body)

	if err != nil {
		return err
	}

	var result status

	if !strings.HasPrefix(response.Header.Get("Content-Type"), "application/json") || json.Unmarshal(data, &result) != nil {
		return &APIError{Code: response.StatusCode, Description: "unexpected response of type " + response.Header.Get("Content-Type")}
	}

	if response.StatusCode != http.StatusOK || result.Status != http.StatusOK {
		code := response.StatusCode

		if code == http.StatusOK {
			code = result.Status
		}

		return &APIError{Code: code, Description: result.StatusDescription}
	}

	// The API answers 200 as well when adding a value that already exists.
	if method == http.MethodPost && isExistsMessage(result.StatusDescription) {
		return &APIError{Code: http.StatusConflict, Description: result.StatusDescription}
	}

	if object == nil {
		return nil
	}

	return json.Unmarshal(data, object)
}
