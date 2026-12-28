package webplugins

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"

	"github.com/pkg/errors"
)

// Use RoundTrip directly: no redirects, proxy from the environment, cookie
// jar or connection reuse for a subsequent non-idempotent operation.
var serviceTransport = &http.Transport{
	DisableKeepAlives:      true,
	DisableCompression:     true,
	MaxResponseHeaderBytes: 64 << 10,
}

func validServiceURL(u *url.URL) bool {
	if u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	addr, err := netip.ParseAddr(u.Hostname())
	return u.Scheme == "http" && err == nil && addr.Zone() == "" && addr.IsLoopback()
}

func serviceHTTP(ctx context.Context, name string, request []byte) ([]byte, error) {
	prefix := "KODELET_WEB_SERVICE_" + strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
	endpoint := os.Getenv(prefix + "_URL")
	token := strings.TrimSpace(os.Getenv(prefix + "_TOKEN"))
	if endpoint == "" || token == "" {
		return nil, errors.Errorf("%s_URL and %s_TOKEN are required", prefix, prefix)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(request))
	if err != nil || !validServiceURL(req.URL) {
		return nil, errors.Errorf("%s_URL must use HTTPS or loopback HTTP", prefix)
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := serviceTransport.RoundTrip(req)
	if err != nil {
		// Neither the configured endpoint nor the token is browser-facing.
		return nil, errors.New("web plugin service HTTP request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errors.Errorf("web plugin service returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxServiceMessage+1))
	if err != nil {
		return nil, errors.New("reading web plugin service HTTP response failed")
	}
	if len(data) > maxServiceMessage {
		return nil, errors.New("web plugin service response exceeds 1 MiB")
	}
	return data, nil
}
