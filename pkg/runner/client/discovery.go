package client

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	"github.com/pkg/errors"
)

func (s *Service) workspaceCWDHints(ctx context.Context, params protocol.WorkspaceCWDHintsParams) (protocol.WorkspaceCWDHintsResult, error) {
	if s == nil {
		return protocol.WorkspaceCWDHintsResult{}, errors.New("runner service is required")
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return protocol.WorkspaceCWDHintsResult{}, errors.New("runner service is closed")
	}
	base, err := s.instanceProvider.ResolveWorkingDirectory(ctx, params.CWD)
	if err != nil {
		return protocol.WorkspaceCWDHintsResult{}, err
	}
	if _, err := s.loadConfig(base, params.Profile, params.EnvironmentProfile); err != nil {
		return protocol.WorkspaceCWDHintsResult{}, err
	}
	query := strings.TrimSpace(params.Query)
	if len(query) > 4096 {
		return protocol.WorkspaceCWDHintsResult{}, errors.New("directory query exceeds 4096 bytes")
	}
	searchBase, filter := base, query
	if query != "" {
		if strings.HasSuffix(query, "/") || query == "~" {
			searchBase, filter = query, ""
		} else {
			searchBase, filter = filepath.Dir(query), filepath.Base(query)
		}
		if !filepath.IsAbs(searchBase) && !strings.HasPrefix(searchBase, "~") {
			searchBase = filepath.Join(base, searchBase)
		}
	}
	searchBase, err = s.instanceProvider.ResolveWorkingDirectory(ctx, searchBase)
	if err != nil {
		return protocol.WorkspaceCWDHintsResult{}, err
	}
	bases := []string{searchBase}
	if query != "" && !strings.ContainsAny(query, "/~") && filepath.Dir(base) != searchBase {
		bases = append(bases, filepath.Dir(base))
	}
	filter = strings.ToLower(filter)
	matches := []directoryMatch{}
	seen := map[string]bool{}
	for _, directory := range bases {
		entries, err := os.ReadDir(directory)
		if err != nil {
			if directory == searchBase {
				return protocol.WorkspaceCWDHintsResult{}, errors.Wrap(err, "failed to read runner suggestion directory")
			}
			continue
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return protocol.WorkspaceCWDHintsResult{}, err
			}
			if !entry.IsDir() {
				continue
			}
			rank, ok := directoryMatchRank(entry.Name(), filter)
			if !ok {
				continue
			}
			resolved, err := s.instanceProvider.ResolveWorkingDirectory(ctx, filepath.Join(directory, entry.Name()))
			if err == nil && !seen[resolved] {
				seen[resolved] = true
				matches = append(matches, directoryMatch{
					path:   resolved,
					name:   strings.ToLower(entry.Name()),
					rank:   rank,
					hidden: strings.HasPrefix(entry.Name(), ".") && !strings.HasPrefix(filter, "."),
				})
			}
		}
	}
	slices.SortFunc(matches, compareDirectoryMatches)
	hints := []protocol.DirectoryHint{}
	for _, match := range matches[:min(len(matches), 20)] {
		hints = append(hints, protocol.DirectoryHint{Path: match.path})
	}
	return protocol.WorkspaceCWDHintsResult{BaseDir: searchBase, Query: query, Hints: hints}, nil
}

// Directory match ranks, best first. A bare name still finds hidden
// directories, but below visible ones: "kode" prefers kodelet to .kodelet.
const (
	directoryMatchExact = iota
	directoryMatchPrefix
	directoryMatchHiddenPrefix
	directoryMatchSubstring
	directoryMatchSubsequence
)

type directoryMatch struct {
	path   string
	name   string
	rank   int
	hidden bool
}

// compareDirectoryMatches orders by rank, then visible before hidden, then name.
func compareDirectoryMatches(a, b directoryMatch) int {
	hidden := func(match directoryMatch) int {
		if match.hidden {
			return 1
		}
		return 0
	}
	return cmp.Or(
		cmp.Compare(a.rank, b.rank),
		cmp.Compare(hidden(a), hidden(b)),
		cmp.Compare(a.name, b.name),
		cmp.Compare(a.path, b.path),
	)
}

// directoryMatchRank reports whether name matches the lower-case filter and how closely.
func directoryMatchRank(name, filter string) (int, bool) {
	name = strings.ToLower(name)
	switch {
	case name == filter:
		return directoryMatchExact, true
	case strings.HasPrefix(name, filter):
		return directoryMatchPrefix, true
	case strings.HasPrefix(strings.TrimPrefix(name, "."), filter):
		return directoryMatchHiddenPrefix, true
	case strings.Contains(name, filter):
		return directoryMatchSubstring, true
	case matchesDirectoryQuery(name, filter):
		return directoryMatchSubsequence, true
	}
	return 0, false
}

func matchesDirectoryQuery(name, filter string) bool {
	wanted := []rune(filter)
	for _, char := range strings.ToLower(name) {
		if len(wanted) == 0 {
			return true
		}
		if char == wanted[0] {
			wanted = wanted[1:]
		}
	}
	return len(wanted) == 0
}
