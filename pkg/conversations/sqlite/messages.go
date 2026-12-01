package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"

	"github.com/jmoiron/sqlx"
	"github.com/pkg/errors"

	"github.com/jingkaihe/kodelet/pkg/types/conversations"
)

// Messages are stored one row per provider item. Segments number the
// compaction archive first, then the active history.

// archiveMarkers keeps the archive's markers; its messages are saved as rows.
func archiveMarkers(history *conversations.CompactionHistory) *conversations.CompactionHistory {
	if history == nil {
		return nil
	}
	markers := &conversations.CompactionHistory{
		ActiveDisplayStart: history.ActiveDisplayStart,
		Segments:           make([]conversations.CompactedSegment, len(history.Segments)),
	}
	for i, segment := range history.Segments {
		markers.Segments[i] = conversations.CompactedSegment{RawMessages: json.RawMessage(`[]`), Marker: segment.Marker}
	}
	return markers
}

// messageSegments lists the archived segments, then the active history.
func messageSegments(record conversations.ConversationRecord) []json.RawMessage {
	var segments []json.RawMessage
	if record.CompactionHistory != nil {
		for _, segment := range record.CompactionHistory.Segments {
			segments = append(segments, segment.RawMessages)
		}
	}
	return append(segments, record.RawMessages)
}

// storesMessagesAsRows reports whether every segment reloads byte for byte from
// rows; anything else, such as null or indented JSON, stays in the legacy columns.
func storesMessagesAsRows(record conversations.ConversationRecord) bool {
	for _, raw := range messageSegments(record) {
		if !joinsExactly(raw) {
			return false
		}
	}
	return true
}

// joinsExactly reports whether raw is "[" + its items joined by "," + "]".
func joinsExactly(raw json.RawMessage) bool {
	size, count := 0, 0
	err := conversations.EachJSONArrayItem(raw, func(_ int, item json.RawMessage) error {
		size += len(item)
		count++
		return nil
	})
	return err == nil && len(raw) == 2+size+max(count-1, 0)
}

// saveMessages writes rows whose content changed and removes rows past the history's end.
func saveMessages(ctx context.Context, tx *sqlx.Tx, record conversations.ConversationRecord, asRows bool) error {
	if !asRows {
		_, err := tx.ExecContext(ctx, `DELETE FROM conversation_messages WHERE conversation_id = ?`, record.ID)
		return errors.Wrap(err, "failed to clear saved messages")
	}
	var stored []struct {
		Segment  int    `db:"segment"`
		Position int    `db:"position"`
		Digest   []byte `db:"digest"`
	}
	if err := tx.SelectContext(ctx, &stored, `SELECT segment, position, digest
		FROM conversation_messages WHERE conversation_id = ?`, record.ID); err != nil {
		return errors.Wrap(err, "failed to list saved messages")
	}
	digests := make(map[[2]int][]byte, len(stored))
	for _, row := range stored {
		digests[[2]int{row.Segment, row.Position}] = row.Digest
	}
	segments := messageSegments(record)
	for segment, raw := range segments {
		count := 0
		err := conversations.EachJSONArrayItem(raw, func(position int, item json.RawMessage) error {
			count++
			digest := sha256.Sum256(item)
			if bytes.Equal(digests[[2]int{segment, position}], digest[:]) {
				return nil
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO conversation_messages
				(conversation_id, segment, position, digest, item) VALUES (?, ?, ?, ?, ?)
				ON CONFLICT (conversation_id, segment, position) DO UPDATE SET digest = excluded.digest, item = excluded.item`,
				record.ID, segment, position, digest[:], string(item))
			return errors.Wrap(err, "failed to save message")
		})
		if err != nil {
			return errors.Wrapf(err, "failed to save message segment %d", segment)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM conversation_messages
			WHERE conversation_id = ? AND segment = ? AND position >= ?`, record.ID, segment, count); err != nil {
			return errors.Wrap(err, "failed to remove trailing messages")
		}
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM conversation_messages WHERE conversation_id = ? AND segment >= ?`,
		record.ID, len(segments))
	return errors.Wrap(err, "failed to remove stale segments")
}

// loadMessages replaces the legacy columns with message rows, if there are any.
func loadMessages(ctx context.Context, tx *sqlx.Tx, record *conversations.ConversationRecord) error {
	rows, err := tx.QueryContext(ctx, `SELECT segment, item FROM conversation_messages
		WHERE conversation_id = ? ORDER BY segment, position`, record.ID)
	if err != nil {
		return errors.Wrap(err, "failed to load messages")
	}
	defer rows.Close()
	archived := 0
	if record.CompactionHistory != nil {
		archived = len(record.CompactionHistory.Segments)
	}
	segments := make([]json.RawMessage, archived+1)
	found := false
	for rows.Next() {
		var segment int
		var item sql.RawBytes
		if err := rows.Scan(&segment, &item); err != nil {
			return errors.Wrap(err, "failed to read message")
		}
		if segment < 0 || segment > archived {
			return errors.Errorf("message row for unknown segment %d", segment)
		}
		found = true
		separator := byte(',')
		if len(segments[segment]) == 0 {
			separator = '['
		}
		segments[segment] = append(append(segments[segment], separator), item...)
	}
	if err := rows.Err(); err != nil {
		return errors.Wrap(err, "failed to load messages")
	}
	if !found {
		return nil
	}
	for i := range segments {
		if len(segments[i]) == 0 {
			segments[i] = json.RawMessage(`[]`)
		} else {
			segments[i] = append(segments[i], ']')
		}
	}
	for i := range archived {
		record.CompactionHistory.Segments[i].RawMessages = segments[i]
	}
	record.RawMessages = segments[archived]
	return nil
}
