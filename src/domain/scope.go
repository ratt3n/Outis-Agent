package domain

import (
	"fmt"
	"net/url"
	"strings"
)

type Scope struct {
	TargetHost string `json:"target_host"`
}

func NewScope(targetHost string) (Scope, error) {
	host := normalizeHost(targetHost)
	if host == "" || strings.ContainsAny(host, "/?# @*") {
		return Scope{}, fmt.Errorf("invalid target host %q", targetHost)
	}
	return Scope{TargetHost: host}, nil
}

func (s Scope) AllowsURL(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("parse URL: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("unsupported URL scheme %q", parsed.Scheme)
	}
	if parsed.User != nil {
		return fmt.Errorf("URL userinfo is not allowed")
	}
	if parsed.Hostname() == "" {
		return fmt.Errorf("URL has no host")
	}
	if normalizeHost(parsed.Hostname()) != s.TargetHost {
		return fmt.Errorf("host %q is outside exact target host %q", parsed.Hostname(), s.TargetHost)
	}
	return nil
}

func normalizeHost(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	host = strings.TrimSuffix(host, ".")
	return host
}
