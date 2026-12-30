// Package pageerrors remembers what panels and web plugins reported from their
// users' pages, so that an agent can fix them.
package pageerrors

import (
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	maxReports       = 20
	maxMessageLength = 1000
)

// Report is a problem that users met, and how often.
type Report struct {
	Message  string    `json:"message"`
	Count    int       `json:"count"`
	LastSeen time.Time `json:"last_seen"`
}

// Log keeps the latest reports in memory. Its zero value is ready to use.
type Log struct {
	mu      sync.Mutex
	entries map[string]*entry
}

type entry struct {
	version string
	reports []Report
}

// Add records a problem with one version of something. A new version starts again.
func (l *Log) Add(id, version, message string) {
	if len(message) > maxMessageLength {
		message = strings.ToValidUTF8(message[:maxMessageLength], "")
	}
	if message = strings.TrimSpace(message); message == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.entries == nil {
		l.entries = make(map[string]*entry)
	}
	e := l.entries[id]
	if e == nil || e.version != version {
		e = &entry{version: version}
		l.entries[id] = e
	}
	now := time.Now().UTC()
	for i := range e.reports {
		if e.reports[i].Message == message {
			e.reports[i].Count++
			e.reports[i].LastSeen = now
			return
		}
	}
	e.reports = append(e.reports, Report{Message: message, Count: 1, LastSeen: now})
	e.reports = e.reports[max(0, len(e.reports)-maxReports):]
}

// List returns what was reported for a version, or nothing for any other.
func (l *Log) List(id, version string) []Report {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e := l.entries[id]; e != nil && e.version == version {
		return slices.Clone(e.reports)
	}
	return nil
}
