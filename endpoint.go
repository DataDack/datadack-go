package datadack

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

// DefaultEndpoint is the DataDack Cloud API.
const DefaultEndpoint = "https://console.datadack.cloud"

// CheckEndpoint normalises an API address. Credentials travel to it, so it is
// https, or http to this machine only.
func CheckEndpoint(raw string) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("endpoint %q is not a URL such as %s", raw, DefaultEndpoint)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
		return "", errors.New("the endpoint is only a scheme and a host, such as " + DefaultEndpoint)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		host := u.Hostname()
		ip := net.ParseIP(host)
		if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return "", errors.New("the endpoint must use https (http is allowed only for localhost)")
		}
	default:
		return "", errors.New("the endpoint must use https")
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host), nil
}
