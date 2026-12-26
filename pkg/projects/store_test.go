package projects_test

import (
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/conversations/sqlite"
	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/jingkaihe/kodelet/pkg/db/dbtest"
	"github.com/jingkaihe/kodelet/pkg/projects"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// saveConversation saves a conversation that ran on a runner in a folder.
func saveConversation(t *testing.T, database *db.DB, id, parentID, runnerID, cwd string) {
	t.Helper()
	record := convtypes.NewConversationRecord(id)
	record.CWD = cwd
	if parentID != "" {
		record.Metadata[convtypes.ParentConversationIDMetadataKey] = parentID
	}
	require.NoError(t, sqlite.NewStore(database).Save(t.Context(), record))
	if runnerID == "" {
		return
	}
	now := time.Now().UTC()
	_, err := database.Writer.ExecContext(t.Context(), `INSERT INTO conversation_runner_affinity
		(conversation_id, runner_id, created_at, updated_at) VALUES (?, ?, ?, ?)`, id, runnerID, now, now)
	require.NoError(t, err)
}

func registerRunner(t *testing.T, database *db.DB, id string) {
	t.Helper()
	now := time.Now().UTC()
	_, err := database.Writer.ExecContext(t.Context(), `INSERT INTO runner_registrations (
		id, owner_id, host_instance_id, workspace_path, workspace_name, status, created_at, updated_at
	) VALUES (?, 'local', ?, '/work', 'work', 'offline', ?, ?)`, id, "host-"+id, now, now)
	require.NoError(t, err)
}

func membership(t *testing.T, store *projects.Store, conversationID string) string {
	t.Helper()
	projectID, _, err := store.Membership(t.Context(), conversationID)
	require.NoError(t, err)
	return projectID
}

func TestStoreCreateListUpdate(t *testing.T) {
	database := dbtest.OpenTemp(t)
	registerRunner(t, database, "mac")
	store := projects.NewStore(database)
	list, err := store.List(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []projects.Project{}, list, "an empty list must encode as an array")

	webshop, err := store.Create(t.Context(), projects.CreateRequest{Settings: projects.Settings{
		Name:               "webshop",
		RunnerID:           "mac",
		CWD:                "/src/webshop",
		Profile:            "work",
		EnvironmentProfile: "gpu",
	}})
	require.NoError(t, err)
	api, err := store.Create(t.Context(), projects.CreateRequest{Settings: projects.Settings{Name: "API"}})
	require.NoError(t, err)
	list, err = store.List(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []projects.Project{api, webshop}, list)

	settings := webshop.Settings()
	settings.Name, settings.Profile = "Shop", ""
	updated, err := store.Update(t.Context(), webshop.ID, settings)
	require.NoError(t, err)
	assert.Equal(t, settings, updated.Settings())
	assert.Equal(t, webshop.CreatedAt, updated.CreatedAt)

	_, err = store.Update(t.Context(), "missing", settings)
	require.ErrorIs(t, err, projects.ErrNotFound)
	_, err = store.Get(t.Context(), "missing")
	require.ErrorIs(t, err, projects.ErrNotFound)
	_, err = store.Update(t.Context(), webshop.ID, projects.Settings{})
	assert.ErrorContains(t, err, "needs a name")
}

func TestStoreCreateAddsFolderConversationsOnRequest(t *testing.T) {
	database := dbtest.OpenTemp(t)
	registerRunner(t, database, "mac")
	registerRunner(t, database, "linux")
	store := projects.NewStore(database)
	other, err := store.Create(t.Context(), projects.CreateRequest{Settings: projects.Settings{Name: "Other"}})
	require.NoError(t, err)
	saveConversation(t, database, "same-folder", "", "mac", "/src/webshop")
	saveConversation(t, database, "other-runner", "", "linux", "/src/webshop")
	saveConversation(t, database, "other-folder", "", "mac", "/src/api")
	saveConversation(t, database, "other-project", "", "mac", "/src/webshop")
	require.NoError(t, store.Assign(t.Context(), "other-project", other.ID))

	settings := projects.Settings{Name: "Webshop", RunnerID: "mac", CWD: "/src/webshop"}
	empty, err := store.Create(t.Context(), projects.CreateRequest{Settings: settings})
	require.NoError(t, err)
	assert.Zero(t, empty.ConversationCount, "conversations join only when asked")

	webshop, err := store.Create(t.Context(), projects.CreateRequest{Settings: settings, IncludeFolderConversations: true})
	require.NoError(t, err)
	assert.Equal(t, 1, webshop.ConversationCount)
	assert.Equal(t, webshop.ID, membership(t, store, "same-folder"))
	assert.Empty(t, membership(t, store, "other-runner"))
	assert.Empty(t, membership(t, store, "other-folder"))
	assert.Equal(t, other.ID, membership(t, store, "other-project"))
}

func TestStoreAssignMovesChildren(t *testing.T) {
	database := dbtest.OpenTemp(t)
	store := projects.NewStore(database)
	first, err := store.Create(t.Context(), projects.CreateRequest{Settings: projects.Settings{Name: "First"}})
	require.NoError(t, err)
	second, err := store.Create(t.Context(), projects.CreateRequest{Settings: projects.Settings{Name: "Second"}})
	require.NoError(t, err)
	saveConversation(t, database, "parent", "", "", "")
	saveConversation(t, database, "child", "parent", "", "")
	saveConversation(t, database, "grandchild", "child", "", "")
	saveConversation(t, database, "unrelated", "", "", "")

	for _, projectID := range []string{first.ID, second.ID, ""} {
		require.NoError(t, store.Assign(t.Context(), "parent", projectID))
		for _, id := range []string{"parent", "child", "grandchild"} {
			assert.Equal(t, projectID, membership(t, store, id))
		}
		assert.Empty(t, membership(t, store, "unrelated"))
	}

	require.NoError(t, store.Assign(t.Context(), "parent", first.ID))
	require.ErrorIs(t, store.Assign(t.Context(), "parent", "missing"), projects.ErrNotFound)
	assert.Equal(t, first.ID, membership(t, store, "parent"), "a failed change keeps the project")
	require.ErrorIs(t, store.Assign(t.Context(), "missing", first.ID), projects.ErrConversationNotFound)
	require.ErrorIs(t, store.Assign(t.Context(), "missing", ""), projects.ErrConversationNotFound)
}

func TestStoreDeleteKeepsConversationsAndWaitsForRuns(t *testing.T) {
	database := dbtest.OpenTemp(t)
	store := projects.NewStore(database)
	project, err := store.Create(t.Context(), projects.CreateRequest{Settings: projects.Settings{Name: "Webshop"}})
	require.NoError(t, err)
	saveConversation(t, database, "chat", "", "", "")
	require.NoError(t, store.Assign(t.Context(), "chat", project.ID))
	now := time.Now().UTC()
	_, err = database.Writer.ExecContext(t.Context(), `INSERT INTO chat_turns
		(conversation_id, turn_id, request_hash, run_id, status, created_at, updated_at)
		VALUES ('chat', 'turn', '', '', 'running', ?, ?)`, now, now)
	require.NoError(t, err)

	require.ErrorIs(t, store.Delete(t.Context(), project.ID), projects.ErrActive)
	assert.Equal(t, project.ID, membership(t, store, "chat"))

	_, err = database.Writer.ExecContext(t.Context(), "UPDATE chat_turns SET status = 'succeeded'")
	require.NoError(t, err)
	require.NoError(t, store.Delete(t.Context(), project.ID))
	projectID, saved, err := store.Membership(t.Context(), "chat")
	require.NoError(t, err)
	assert.True(t, saved)
	assert.Empty(t, projectID)
	require.ErrorIs(t, store.Delete(t.Context(), project.ID), projects.ErrNotFound)
}

func TestJoinRequiresAnExistingProject(t *testing.T) {
	database := dbtest.OpenTemp(t)
	store := projects.NewStore(database)
	project, err := store.Create(t.Context(), projects.CreateRequest{Settings: projects.Settings{Name: "Webshop"}})
	require.NoError(t, err)
	tx, err := database.Writer.BeginTxx(t.Context(), nil)
	require.NoError(t, err)
	require.ErrorIs(t, projects.Join(t.Context(), tx, "new", "missing"), projects.ErrNotFound)
	require.NoError(t, projects.Join(t.Context(), tx, "new", project.ID))
	require.NoError(t, tx.Commit())

	projectID, saved, err := store.Membership(t.Context(), "new")
	require.NoError(t, err)
	assert.False(t, saved, "membership is recorded before the conversation is saved")
	assert.Equal(t, project.ID, projectID)
	project, err = store.Get(t.Context(), project.ID)
	require.NoError(t, err)
	assert.Zero(t, project.ConversationCount)
}
