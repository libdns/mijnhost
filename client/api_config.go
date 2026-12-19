package client

import (
	"net/url"

	provider "github.com/pbergman/libdns-provider"
)

type ApiClientConfig interface {
	GetApiKey() string
	GetBaseUri() *url.URL
	GetUserAgent() string
	GetFlags() provider.ClientFlag
}
