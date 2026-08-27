package domain

import (
	"fmt"
	"net/url"
	"strings"
)

type Scope struct {
	TargetHost string `json:"target_host"`
}

// NewScope 创建只允许精确主机名的目标范围；通配符、路径和用户信息会被拒绝。
func NewScope(targetHost string) (Scope, error) {
	host := normalizeHost(targetHost)
	if host == "" || strings.ContainsAny(host, "/?# @*") {
		return Scope{}, fmt.Errorf("invalid target host %q", targetHost)
	}
	return Scope{TargetHost: host}, nil
}

// AllowsURL 校验 URL 使用 HTTP(S) 且主机与目标完全相等，明确阻止子域名和跨站跳转。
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

// normalizeHost 统一大小写、空白和末尾点，供精确主机比较使用，不改变主机层级。
func normalizeHost(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	host = strings.TrimSuffix(host, ".")
	return host
}
