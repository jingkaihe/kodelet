// Package panels prepares the web pages that agents write for a project, which
// run in a sandbox because the pages are not trusted.
package panels

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/pkg/errors"
	"golang.org/x/sys/unix"
)

const (
	// MaxHTMLBytes and MaxCompressedBytes bound one panel's document.
	MaxHTMLBytes       = 10 << 20
	MaxCompressedBytes = 2 << 20
	maxSites           = 10

	// Sandbox never includes allow-same-origin: without it a panel has no access
	// to Kodelet's page, cookies or storage. allow-forms only lets a panel handle
	// its own submit events; the policy still blocks real submissions.
	sandbox = "allow-scripts allow-forms"
)

//go:embed bridge.js
var bridge string

//go:embed base.css
var baseStyles string

var (
	doctypePattern = regexp.MustCompile(`(?is)^\s*(?:<!--.*?-->\s*)*<!doctype[^>]*>`)
	hostPattern    = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)
)

func checkHTML(html []byte) error {
	switch {
	case len(html) > MaxHTMLBytes:
		return errors.Errorf("the panel can have at most %d MiB", MaxHTMLBytes>>20)
	case len(bytes.TrimSpace(html)) == 0:
		return errors.New("the panel is empty")
	case !utf8.Valid(html):
		return errors.New("the panel is not UTF-8 text")
	}
	return nil
}

// ReadFile returns the original and compressed HTML within a panel's limits.
func ReadFile(path string) (html, compressed []byte, err error) {
	// Reject a pipe using its descriptor, without waiting for a writer.
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed to open the panel")
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, nil, errors.New("path must be an HTML file")
	}
	html, err = io.ReadAll(io.LimitReader(file, MaxHTMLBytes+1))
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed to read the panel")
	}
	compressed, err = Compress(html)
	return html, compressed, err
}

// Compress checks a panel's HTML against the limits and returns it compressed.
func Compress(html []byte) ([]byte, error) {
	if err := checkHTML(html); err != nil {
		return nil, err
	}
	var compressed bytes.Buffer
	writer, _ := gzip.NewWriterLevel(&compressed, gzip.BestCompression)
	_, _ = writer.Write(html)
	_ = writer.Close()
	if compressed.Len() > MaxCompressedBytes {
		return nil, errors.Errorf("the panel is %.1f MiB compressed; it can have at most %d MiB. Load large libraries from a site instead",
			float64(compressed.Len())/(1<<20), MaxCompressedBytes>>20)
	}
	return compressed.Bytes(), nil
}

// Decompress reverses Compress and applies the same limits.
func Decompress(compressed []byte) ([]byte, error) {
	if len(compressed) > MaxCompressedBytes {
		return nil, errors.New("the compressed panel is too large")
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, errors.Wrap(err, "the panel is not compressed correctly")
	}
	html, err := io.ReadAll(io.LimitReader(reader, MaxHTMLBytes+1))
	if err != nil {
		return nil, errors.Wrap(err, "the panel is not compressed correctly")
	}
	return html, checkHTML(html)
}

// NormalizeSites checks the hosts that a panel asks to reach over HTTPS.
func NormalizeSites(sites []string) ([]string, error) {
	normalized := []string{}
	for _, site := range sites {
		host := strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(site)), "https://"), "/")
		local := host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal")
		if !hostPattern.MatchString(host) || local || net.ParseIP(host) != nil {
			return nil, errors.Errorf("%q is not a site a panel can use; give a public HTTPS host such as cdn.jsdelivr.net, without a path, port or wildcard", site)
		}
		if !slices.Contains(normalized, host) {
			normalized = append(normalized, host)
		}
	}
	if len(normalized) > maxSites {
		return nil, errors.Errorf("a panel can use at most %d sites", maxSites)
	}
	slices.Sort(normalized)
	return normalized, nil
}

// Document is a panel with the bridge added, ready to show in a sandbox.
type Document struct {
	html   []byte
	policy string
}

// Fingerprint names the document that a compressed panel and its approved sites
// produce. A browser can therefore keep the document for good, and never shows
// it under an old policy or with an old bridge.
func Fingerprint(compressed []byte, approvedSites []string) string {
	digest := sha256.New()
	digest.Write([]byte(bridge + baseStyles + policy(approvedSites)))
	digest.Write(compressed)
	return hex.EncodeToString(digest.Sum(nil)[:16])
}

func policy(approvedSites []string) string {
	allowed := ""
	for _, site := range approvedSites {
		allowed += " https://" + site
	}
	connect := allowed
	if connect == "" {
		connect = " 'none'"
	}
	return "sandbox " + sandbox + "; default-src 'none'; script-src 'unsafe-inline' 'wasm-unsafe-eval'" + allowed +
		"; style-src 'unsafe-inline'" + allowed + "; img-src data: blob:" + allowed + "; font-src data:" + allowed +
		"; media-src data: blob:" + allowed + "; connect-src" + connect +
		"; worker-src blob:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"
}

// NewDocument adds the bridge to a panel that may reach the approved sites.
func NewDocument(html []byte, approvedSites []string) Document {
	// Before the panel's own content, wherever that begins. A browser moves the
	// script into the head that it then creates or continues.
	start := len(doctypePattern.Find(html))
	var page bytes.Buffer
	page.Write(html[:start])
	added := "<style>" + baseStyles + "</style><script>" + bridge + "</script>"
	page.WriteString(strings.Replace(added, "BRIDGE_LINES", strconv.Itoa(strings.Count(added, "\n")), 1))
	page.Write(html[start:])
	return Document{html: page.Bytes(), policy: policy(approvedSites)}
}

// ServeHTTP sends the document with the policy that contains it, even when its
// address is opened without the frame.
func (d Document) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	header := w.Header()
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Content-Encoding", "gzip")
	header.Set("Content-Security-Policy", d.policy)
	header.Set("Cache-Control", "private, max-age=31536000, immutable")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("X-DNS-Prefetch-Control", "off")
	header.Set("Referrer-Policy", "no-referrer")
	writer := gzip.NewWriter(w)
	_, _ = writer.Write(d.html)
	_ = writer.Close()
}
