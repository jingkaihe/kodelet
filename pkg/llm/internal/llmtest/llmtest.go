// Package llmtest provides isolated storage fixtures for LLM provider tests.
package llmtest

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/jingkaihe/kodelet/pkg/db/migrations"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
)

// Run gives the test process a disposable, migrated default database.
func Run(m *testing.M) int {
	basePath, err := os.MkdirTemp("", "kodelet-llm-test-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to create test base path: %v\n", err)
		return 1
	}
	defer os.RemoveAll(basePath)
	if err := os.Setenv("KODELET_BASE_PATH", basePath); err != nil {
		fmt.Fprintf(os.Stderr, "failed to configure test base path: %v\n", err)
		return 1
	}
	if err := db.RunMigrations(context.Background(), migrations.All()); err != nil {
		fmt.Fprintf(os.Stderr, "failed to migrate test database: %v\n", err)
		return 1
	}
	return m.Run()
}

// Store records every attempted save, including failures. LoadedRecord can
// simulate a pre-existing conversation or an external rename.
type Store struct {
	conversations.ConversationStore
	SavedRecords []convtypes.ConversationRecord
	LoadedRecord *convtypes.ConversationRecord
	SaveErr      error
}

func (s *Store) Save(_ context.Context, record convtypes.ConversationRecord) error {
	s.SavedRecords = append(s.SavedRecords, record)
	return s.SaveErr
}

func (s *Store) Load(_ context.Context, id string) (convtypes.ConversationRecord, error) {
	if s.LoadedRecord != nil {
		return *s.LoadedRecord, nil
	}
	for _, record := range s.SavedRecords {
		if record.ID == id {
			return record, nil
		}
	}
	return convtypes.ConversationRecord{}, convtypes.ErrConversationNotFound
}
