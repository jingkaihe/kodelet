// Package steer provides persistent user steering for autonomous conversations.
package steer

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/jingkaihe/kodelet/pkg/osutil"
	"github.com/jmoiron/sqlx"
	"github.com/pkg/errors"
)

const MaxMessageLength = 10000

// FormatPendingNotice renders the user-facing notice shown when queued steering is injected.
func FormatPendingNotice(content string, imageCount int) string {
	if imageCount > 0 {
		return fmt.Sprintf("🗣️ User steering: %s (%d image%s)", content, imageCount, pluralSuffix(imageCount))
	}
	return fmt.Sprintf("🗣️ User steering: %s", content)
}

func pluralSuffix(count int) string {
	if count == 1 {
		return ""
	}
	return "s"
}

// Message represents a queued steering message.
type Message struct {
	SourceID  string    `json:"sourceId,omitempty"`
	Role      string    `json:"role"`
	Content   string    `json:"content"`
	Images    []string  `json:"images,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// Store manages the steering queue in Kodelet's shared SQLite database.
type Store struct {
	db      *db.DB
	mu      sync.Mutex
	waiters map[string]map[chan struct{}]struct{}
}

// NewStore returns a steering queue backed by database, which the caller
// owns and closes after the store. Migrations must have been applied.
func NewStore(database *db.DB) *Store {
	return &Store{db: database, waiters: make(map[string]map[chan struct{}]struct{})}
}

// Enqueue appends a steering message and reports whether messages were already queued.
func (s *Store) Enqueue(ctx context.Context, conversationID, content string, images []string) (bool, error) {
	return s.EnqueueWithSource(ctx, conversationID, content, images, "")
}

// EnqueueWithSource also associates the message with its originating handoff.
func (s *Store) EnqueueWithSource(ctx context.Context, conversationID, content string, images []string, sourceID string) (bool, error) {
	normalizedImages, err := normalizeImageInputs(images)
	if err != nil {
		return false, err
	}
	if normalizedImages == nil {
		normalizedImages = []string{}
	}

	imagesJSON, err := json.Marshal(normalizedImages)
	if err != nil {
		return false, errors.Wrap(err, "failed to marshal steering images")
	}

	tx, err := s.db.Writer.BeginTxx(ctx, nil)
	if err != nil {
		return false, errors.Wrap(err, "failed to begin steering enqueue transaction")
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO steering_messages (conversation_id, content, images_json, created_at, source_id)
		VALUES (?, ?, ?, ?, ?)
	`, conversationID, content, string(imagesJSON), time.Now().UTC(), sourceID); err != nil {
		return false, errors.Wrap(err, "failed to enqueue steering message")
	}

	var count int
	if err := tx.GetContext(ctx, &count, `
		SELECT COUNT(*) FROM steering_messages WHERE conversation_id = ? AND run_id=''
	`, conversationID); err != nil {
		return false, errors.Wrap(err, "failed to count queued steering messages")
	}

	if err := tx.Commit(); err != nil {
		return false, errors.Wrap(err, "failed to commit steering message")
	}

	s.notify(conversationID)
	return count > 1, nil
}

// WatchPending signals current or newly queued steering without consuming it.
// The caller must stop watching when the tool batch finishes.
func (s *Store) WatchPending(ctx context.Context, conversationID string) (<-chan struct{}, func(), error) {
	// Subscribe before reading SQLite so a concurrent commit cannot be lost.
	ready := make(chan struct{})
	s.mu.Lock()
	if s.waiters[conversationID] == nil {
		s.waiters[conversationID] = make(map[chan struct{}]struct{})
	}
	s.waiters[conversationID][ready] = struct{}{}
	s.mu.Unlock()
	stop := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.waiters[conversationID], ready)
		if len(s.waiters[conversationID]) == 0 {
			delete(s.waiters, conversationID)
		}
	}
	pending, err := s.HasPending(ctx, conversationID)
	if err != nil {
		stop()
		return nil, nil, err
	}
	if pending {
		s.notify(conversationID)
	}
	return ready, stop, nil
}

func (s *Store) notify(conversationID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ready := range s.waiters[conversationID] {
		close(ready)
	}
	delete(s.waiters, conversationID)
}

// Peek returns pending steering messages without consuming them.
func (s *Store) Peek(ctx context.Context, conversationID string) ([]Message, error) {
	rows, err := s.db.Reader.QueryxContext(ctx, `
		SELECT id, content, images_json, created_at, source_id
		FROM steering_messages
		WHERE conversation_id = ? AND run_id=''
		ORDER BY id ASC
	`, conversationID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to query pending steering messages")
	}
	defer rows.Close()

	messages, err := scanMessages(rows)
	if err != nil {
		return nil, err
	}
	return messages, nil
}

// Consume atomically removes and returns pending ordinary steering messages.
// Legacy run-scoped rows remain stored but must never reach an unrelated turn.
func (s *Store) Consume(ctx context.Context, conversationID string) ([]Message, error) {
	tx, err := s.db.Writer.BeginTxx(ctx, nil)
	if err != nil {
		return nil, errors.Wrap(err, "failed to begin steering consume transaction")
	}
	defer tx.Rollback()

	rows, err := tx.QueryxContext(ctx, `
		DELETE FROM steering_messages
		WHERE conversation_id = ? AND run_id=''
		RETURNING id, content, images_json, created_at, source_id
	`, conversationID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to consume pending steering messages")
	}

	messages, scanErr := scanMessages(rows)
	closeErr := rows.Close()
	if scanErr != nil {
		return nil, scanErr
	}
	if closeErr != nil {
		return nil, errors.Wrap(closeErr, "failed to close consumed steering rows")
	}

	if err := tx.Commit(); err != nil {
		return nil, errors.Wrap(err, "failed to commit consumed steering messages")
	}

	return messages, nil
}

// HasPending reports whether a conversation has queued steering messages.
func (s *Store) HasPending(ctx context.Context, conversationID string) (bool, error) {
	var pending bool
	if err := s.db.Reader.GetContext(ctx, &pending, `
		SELECT EXISTS(
			SELECT 1 FROM steering_messages WHERE conversation_id = ? AND run_id=''
		)
	`, conversationID); err != nil {
		return false, errors.Wrap(err, "failed to check pending steering messages")
	}
	return pending, nil
}

type messageRow struct {
	sourceID   string
	id         int64
	content    string
	imagesJSON string
	createdAt  time.Time
}

func scanMessages(rows *sqlx.Rows) ([]Message, error) {
	messageRows := make([]messageRow, 0)
	for rows.Next() {
		var row messageRow
		if err := rows.Scan(&row.id, &row.content, &row.imagesJSON, &row.createdAt, &row.sourceID); err != nil {
			return nil, errors.Wrap(err, "failed to scan steering message")
		}
		messageRows = append(messageRows, row)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Wrap(err, "failed to iterate steering messages")
	}

	sort.Slice(messageRows, func(i, j int) bool {
		return messageRows[i].id < messageRows[j].id
	})

	messages := make([]Message, 0, len(messageRows))
	for _, row := range messageRows {
		var images []string
		if err := json.Unmarshal([]byte(row.imagesJSON), &images); err != nil {
			return nil, errors.Wrap(err, "failed to unmarshal steering images")
		}
		messages = append(messages, Message{
			SourceID:  row.sourceID,
			Role:      "user",
			Content:   row.content,
			Images:    images,
			Timestamp: row.createdAt,
		})
	}

	return messages, nil
}

func normalizeImageInputs(images []string) ([]string, error) {
	if len(images) == 0 {
		return nil, nil
	}

	normalized := make([]string, 0, len(images))
	for _, image := range images {
		image = strings.TrimSpace(image)
		if image == "" {
			continue
		}

		if strings.HasPrefix(image, "https://") || strings.HasPrefix(image, "data:") {
			normalized = append(normalized, image)
			continue
		}

		filePath := image
		if path, ok := strings.CutPrefix(filePath, "file://"); ok {
			filePath = path
		}

		absPath, err := filepath.Abs(filePath)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to normalize image path %s", image)
		}
		absPath = osutil.CanonicalizePath(absPath)
		normalized = append(normalized, absPath)
	}

	return normalized, nil
}
