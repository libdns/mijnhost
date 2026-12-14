package client

import (
	"slices"
	"strconv"
	"strings"

	"github.com/libdns/libdns"
)

func isServiceBinding(rtype string) bool {
	return rtype == "HTTPS" || rtype == "SVCB"
}

// Canonical returns the value of an HTTPS or SVCB record in one fixed spelling,
// to send to the API and to compare values with. Values of other types, and
// values that cannot be parsed, are returned as they are.
func Canonical(rtype, data string) string {

	if isServiceBinding(rtype) {
		if value, ok := formatServiceBinding(data); ok {
			return value
		}
	}

	return data
}

// svcParamKeys are the registered SvcParamKey numbers of RFC 9460.
var svcParamKeys = map[string]int{
	"mandatory":       0,
	"alpn":            1,
	"no-default-alpn": 2,
	"port":            3,
	"ipv4hint":        4,
	"ech":             5,
	"ipv6hint":        6,
}

func svcParamNumber(key string) int {

	if number, ok := svcParamKeys[key]; ok {
		return number
	}

	if number, err := strconv.Atoi(strings.TrimPrefix(key, "key")); err == nil {
		return number
	}

	return 1 << 16
}

// formatServiceBinding writes the value of an HTTPS or SVCB record with the
// parameters in key order and the ech value quoted. libdns writes them in random
// order, and mijn.host refuses a record with parameters out of order (see
// libdns/mijnhost issue 8).
func formatServiceBinding(data string) (string, bool) {

	priority, rest, ok := strings.Cut(strings.TrimSpace(data), " ")

	if !ok {
		return "", false
	}

	target, rest, _ := strings.Cut(strings.TrimSpace(rest), " ")
	params, err := libdns.ParseSvcParams(rest)

	if err != nil {
		return "", false
	}

	var keys = make([]string, 0, len(params))

	for key := range params {
		keys = append(keys, key)
	}

	slices.SortFunc(keys, func(a, b string) int {
		if x := svcParamNumber(a) - svcParamNumber(b); x != 0 {
			return x
		}
		return strings.Compare(a, b)
	})

	var parts = []string{priority, target}

	for _, key := range keys {
		var values = make([]string, len(params[key]))

		for i, value := range params[key] {
			values[i] = strings.NewReplacer(`"`, `\"`, `,`, `\,`).Replace(value)
		}

		value := strings.Join(values, ",")

		if value == "" {
			parts = append(parts, key)
			continue
		}

		if key == "ech" || strings.ContainsAny(value, `" `) {
			value = `"` + value + `"`
		}

		parts = append(parts, key+"="+value)
	}

	return strings.Join(parts, " "), true
}
