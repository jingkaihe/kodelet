package panels

import (
	"compress/gzip"
	"io"
	"math/rand/v2"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCompressAppliesLimits(t *testing.T) {
	html := []byte("<!doctype html><p>Board</p>")
	compressed, err := Compress(html)
	require.NoError(t, err)
	restored, err := Decompress(compressed)
	require.NoError(t, err)
	assert.Equal(t, html, restored)

	noise := make([]byte, 4<<20)
	random := rand.NewChaCha8([32]byte{})
	_, _ = random.Read(noise)
	for i := range noise {
		noise[i] = '0' + noise[i]%64
	}
	for want, html := range map[string][]byte{
		"is empty":       []byte(" \n"),
		"is not UTF-8":   {0xff, 0xfe},
		"at most 10 MiB": []byte(strings.Repeat("a", 11<<20)),
		"compressed; it": noise,
	} {
		_, err := Compress(html)
		assert.ErrorContains(t, err, want)
	}
	_, err = Decompress([]byte("not compressed"))
	assert.ErrorContains(t, err, "not compressed correctly")
}

func TestNormalizeSites(t *testing.T) {
	sites, err := NormalizeSites([]string{"https://Unpkg.com/", "cdn.jsdelivr.net", "unpkg.com"})
	require.NoError(t, err)
	assert.Equal(t, []string{"cdn.jsdelivr.net", "unpkg.com"}, sites)
	for _, site := range []string{
		"http://example.com", "*.example.com", "*", "localhost", "app.localhost", "printer.local", "metadata.google.internal",
		"127.0.0.1", "[::1]", "example.com:8443", "example.com/path", "https://user@example.com", "example", "",
		"example.com; script-src *", "example.com 'unsafe-eval'",
	} {
		_, err := NormalizeSites([]string{site})
		assert.Error(t, err, site)
	}
	many := make([]string, 11)
	for i := range many {
		many[i] = strings.Repeat("a", i+1) + ".example.com"
	}
	_, err = NormalizeSites(many)
	assert.ErrorContains(t, err, "at most 10")
}

func TestDocumentIsContained(t *testing.T) {
	html := []byte("<!-- made by an agent -->\n<!DOCTYPE html>\n<html><body>Board</body></html>")
	document := NewDocument(html, []string{"cdn.jsdelivr.net"})
	recorder := httptest.NewRecorder()
	document.ServeHTTP(recorder, nil)
	reader, err := gzip.NewReader(recorder.Body)
	require.NoError(t, err)
	page, err := io.ReadAll(reader)
	require.NoError(t, err)
	before, after, found := strings.Cut(string(page), "<style>")
	require.True(t, found)
	assert.Equal(t, "<!-- made by an agent -->\n<!DOCTYPE html>", before, "standards mode needs the doctype first")
	assert.True(t, strings.HasSuffix(after, "</script>\n<html><body>Board</body></html>"))

	policy := recorder.Header().Get("Content-Security-Policy")
	assert.True(t, strings.HasPrefix(policy, "sandbox allow-scripts allow-forms; default-src 'none';"))
	assert.NotContains(t, policy, "allow-same-origin")
	assert.NotContains(t, policy, "'unsafe-eval'")
	assert.Contains(t, policy, "connect-src https://cdn.jsdelivr.net;")
	assert.Contains(t, policy, "form-action 'none'; frame-ancestors 'self'")
	assert.Equal(t, "nosniff", recorder.Header().Get("X-Content-Type-Options"))

	// An address never serves other content, or the same content under another policy.
	fingerprint := Fingerprint(html, []string{"cdn.jsdelivr.net"})
	assert.Equal(t, fingerprint, Fingerprint(html, []string{"cdn.jsdelivr.net"}))
	assert.NotEqual(t, fingerprint, Fingerprint(html, nil))
	assert.NotEqual(t, fingerprint, Fingerprint(append(html, ' '), []string{"cdn.jsdelivr.net"}))
	assert.Contains(t, NewDocument(html, nil).policy, "connect-src 'none'")
}
