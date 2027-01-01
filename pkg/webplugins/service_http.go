package webplugins

import (
	"bytes"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"github.com/jingkaihe/kodelet/pkg/pluginrpc"
	"github.com/pkg/errors"
	"golang.org/x/sync/errgroup"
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

// HTTP has one response per POST. A service can return a JSON-RPC batch of
// independent calls; the next authenticated POST carries the array of replies.
func (s *serviceSession) exchangeHTTP(ctx context.Context, post func(context.Context, []byte) ([]byte, error), request []byte) (json.RawMessage, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, err := post(ctx, request)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return nil, err
		}
		if bytes.HasPrefix(bytes.TrimSpace(data), []byte("[")) {
			request, err = s.batch(ctx, data)
		} else {
			reply, parseErr := s.parse(data)
			if parseErr != nil {
				return nil, parseErr
			}
			if reply.ID == s.id {
				return reply.result()
			}
			request, err = s.answer(ctx, 0, reply)
		}
		if err != nil {
			return nil, err
		}
	}
}

func (s *serviceSession) batch(ctx context.Context, data []byte) ([]byte, error) {
	var frames []json.RawMessage
	if err := jsonv2.Unmarshal(data, &frames); err != nil || len(frames) == 0 || len(frames) > pluginrpc.RunnerConcurrency {
		return nil, errors.New("invalid web plugin runner batch")
	}
	// Validate the entire batch before starting any operation.
	calls := make([]serviceReply, len(frames))
	for i, raw := range frames {
		call, err := s.parse(raw)
		if err != nil || call.ID == s.id {
			return nil, errors.New("invalid web plugin runner batch member")
		}
		calls[i] = call
	}
	var group errgroup.Group
	for i, call := range calls {
		group.Go(func() error {
			result, err := s.answer(ctx, i, call)
			frames[i] = result
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	result, err := jsonv2.Marshal(frames)
	if len(result) > maxServiceMessage {
		return nil, errors.New("web plugin runner batch exceeds 1 MiB")
	}
	return result, err
}
