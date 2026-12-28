package webplugins

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/netip"
	"net/url"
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

// HTTPService is resolved from trusted daemon settings, never the plugin manifest.
type HTTPService struct {
	endpoint string
	token    string
}

func NewHTTPService(endpoint, token string) (HTTPService, error) {
	u, err := url.Parse(endpoint)
	if err != nil || !validServiceURL(u) {
		return HTTPService{}, errors.New("url must use HTTPS or literal loopback HTTP")
	}
	if token == "" || strings.IndexFunc(token, func(r rune) bool { return r < 0x21 || r > 0x7e }) >= 0 {
		return HTTPService{}, errors.New("token_file must contain a single bearer token")
	}
	return HTTPService{endpoint: endpoint, token: token}, nil
}

func (s HTTPService) call(ctx context.Context, request []byte) ([]byte, error) {
	if s.endpoint == "" {
		return nil, ErrNotFound
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(request))
	if err != nil {
		return nil, errors.New("invalid web plugin service HTTP request")
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.token)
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
