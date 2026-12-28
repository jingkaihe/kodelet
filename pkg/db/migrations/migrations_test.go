package migrations

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jingkaihe/kodelet/pkg/db"
)

func TestAll(t *testing.T) {
	migrations := All()
	require.Len(t, migrations, 28)

	versions := make([]int64, 0, len(migrations))
	for _, migration := range migrations {
		versions = append(versions, migration.Version)
		assert.NotEmpty(t, migration.Description)
		require.NotNil(t, migration.Up)
	}

	assert.Equal(t, []int64{
		20260204163000,
		20260204163001,
		20260204163002,
		20260204163003,
		20260204163004,
		20260226120000,
		20260331120000,
		20260719170000,
		20260806120000,
		20260807120000,
		20260812120000,
		20260813120000,
		20260813130000,
		20260906130000,
		20260906160000,
		20260910120000,
		20260920120000,
		20260924120000,
		20260929120000,
		20261017180000,
		20261201120000,
		20261201130000,
		20261201140000,
		20261212120000,
		20261226120000,
		20261227120000,
		20261227130000,
		20261228120000,
	}, versions)
}

func TestMigrationsCreateExpectedSchema(t *testing.T) {
	ctx := context.Background()
	database := openMigrationsTestDB(t)
	runner := db.NewMigrationRunner(database)

	require.NoError(t, runner.Run(ctx, All()))
	require.NoError(t, runner.Run(ctx, All()))

	assertTableExists(t, database.Writer.DB, "conversations")
	assertTableExists(t, database.Writer.DB, "conversation_summaries")
	assertTableExists(t, database.Writer.DB, "acp_session_updates")
	assertTableExists(t, database.Writer.DB, "steering_messages")
	assertTableExists(t, database.Writer.DB, "realtime_transcript")
	assertColumnExists(t, database.Writer.DB, "steering_messages", "source_id")
	assertColumnExists(t, database.Writer.DB, "steering_messages", "run_id")
	assertTableExists(t, database.Writer.DB, "chat_turns")
	assertColumnExists(t, database.Writer.DB, "chat_turns", "error_code")
	assertTableExists(t, database.Writer.DB, "image_artifacts")
	assertTableExists(t, database.Writer.DB, "conversation_artifacts")
	assertIndexExists(t, database.Writer.DB, "idx_conversation_artifacts_artifact")
	assertColumnExists(t, database.Writer.DB, "conversation_artifacts", "checkpointed_at")
	assertTableExists(t, database.Writer.DB, "conversation_tool_results")
	assertTableExists(t, database.Writer.DB, "conversation_messages")
	assertIndexExists(t, database.Writer.DB, "idx_chat_turns_active")
	assertTableExists(t, database.Writer.DB, "runner_registrations")
	assertTableExists(t, database.Writer.DB, "runner_runs")
	assertTableExists(t, database.Writer.DB, "conversation_runner_affinity")
	assertTableExists(t, database.Writer.DB, "projects")
	assertColumnExists(t, database.Writer.DB, "project_panel_versions", "sidebar_json")
	assertIndexExists(t, database.Writer.DB, "idx_project_items_collection")
	assertTableExists(t, database.Writer.DB, "conversation_projects")
	assertIndexExists(t, database.Writer.DB, "idx_conversation_projects_project")
	assertTableExists(t, database.Writer.DB, "web_auth_sessions")
	assertTableExists(t, database.Writer.DB, "oidc_login_transactions")
	assertTableExists(t, database.Writer.DB, "runner_credentials")
	assertTableExists(t, database.Writer.DB, "runner_enrollments")
	assertTableExists(t, database.Writer.DB, "runner_dpop_replays")
	assertTableMissing(t, database.Writer.DB, "runner_auth_challenges")
	assertTableExists(t, database.Writer.DB, "user_api_credentials")
	assertTableExists(t, database.Writer.DB, "user_login_authorizations")
	assertTableExists(t, database.Writer.DB, "user_access_tokens")
	assertTableExists(t, database.Writer.DB, "user_refresh_tokens")
	assertTableExists(t, database.Writer.DB, "conversation_search")
	assertTableExists(t, database.Writer.DB, "conversation_search_entries")
	assertTableExists(t, database.Writer.DB, "conversation_search_state")
	assertIndexExists(t, database.Writer.DB, "idx_conversation_search_entries_conversation")
	assertColumnExists(t, database.Writer.DB, "user_login_authorizations", "refresh_token_sha256")
	assertColumnExists(t, database.Writer.DB, "conversations", "background_processes")
	assertColumnExists(t, database.Writer.DB, "conversations", "cwd")
	assertColumnExists(t, database.Writer.DB, "conversations", "compaction_history")
	assertColumnExists(t, database.Writer.DB, "conversation_summaries", "provider")
	assertColumnExists(t, database.Writer.DB, "conversation_summaries", "metadata")
	assertColumnExists(t, database.Writer.DB, "conversation_summaries", "cwd")
	assertColumnExists(t, database.Writer.DB, "runner_runs", "manifest_json")
	assertColumnExists(t, database.Writer.DB, "conversation_runner_affinity", "environment_profile")
	assertColumnExists(t, database.Writer.DB, "web_auth_sessions", "token_sha256")
	assertColumnExists(t, database.Writer.DB, "web_auth_sessions", "csrf_token_sha256")
	assertColumnExists(t, database.Writer.DB, "oidc_login_transactions", "state_sha256")
	assertColumnExists(t, database.Writer.DB, "runner_credentials", "public_key_sha256")
	assertColumnExists(t, database.Writer.DB, "runner_credentials", "approved_by")
	assertColumnExists(t, database.Writer.DB, "runner_enrollments", "device_code_sha256")
	assertColumnExists(t, database.Writer.DB, "runner_enrollments", "approved_by")
	assertColumnExists(t, database.Writer.DB, "runner_enrollments", "denied_by")
	assertColumnExists(t, database.Writer.DB, "runner_dpop_replays", "jti_sha256")
	assertColumnExists(t, database.Writer.DB, "user_api_credentials", "token_sha256")
	assertColumnExists(t, database.Writer.DB, "user_api_credentials", "revoked_at")
	assertColumnExists(t, database.Writer.DB, "user_login_authorizations", "device_code_sha256")
	assertColumnExists(t, database.Writer.DB, "user_login_authorizations", "credential_id")
	assertIndexExists(t, database.Writer.DB, "idx_conversations_created_at")
	assertIndexExists(t, database.Writer.DB, "idx_summaries_provider")
	assertIndexExists(t, database.Writer.DB, "idx_acp_session_updates_session_id")
	assertIndexExists(t, database.Writer.DB, "idx_conversations_cwd_updated_at")
	assertIndexExists(t, database.Writer.DB, "idx_steering_messages_conversation_id")
	assertIndexExists(t, database.Writer.DB, "idx_runner_registrations_status")
	assertIndexExists(t, database.Writer.DB, "idx_runner_runs_conversation_created")
	assertIndexExists(t, database.Writer.DB, "idx_conversation_runner_affinity_runner")
	assertIndexExists(t, database.Writer.DB, "idx_web_auth_sessions_expiry")
	assertIndexExists(t, database.Writer.DB, "idx_web_auth_sessions_principal")
	assertIndexExists(t, database.Writer.DB, "idx_oidc_login_transactions_expiry")
	assertIndexExists(t, database.Writer.DB, "idx_runner_credentials_active_runner")
	assertIndexExists(t, database.Writer.DB, "idx_runner_enrollments_status_expiry")
	assertIndexExists(t, database.Writer.DB, "idx_runner_enrollments_public_key")
	assertIndexExists(t, database.Writer.DB, "idx_runner_dpop_replays_expiry")
	assertIndexExists(t, database.Writer.DB, "idx_user_api_credentials_expiry")
	assertIndexExists(t, database.Writer.DB, "idx_user_api_credentials_principal")
	assertIndexExists(t, database.Writer.DB, "idx_user_login_authorizations_status_expiry")

	versions, err := runner.GetAppliedVersions(ctx)
	require.NoError(t, err)
	assert.Equal(t, []int64{
		20260204163000,
		20260204163001,
		20260204163002,
		20260204163003,
		20260204163004,
		20260226120000,
		20260331120000,
		20260719170000,
		20260806120000,
		20260807120000,
		20260812120000,
		20260813120000,
		20260813130000,
		20260906130000,
		20260906160000,
		20260910120000,
		20260920120000,
		20260924120000,
		20260929120000,
		20261017180000,
		20261201120000,
		20261201130000,
		20261201140000,
		20261212120000,
		20261226120000,
		20261227120000,
		20261227130000,
		20261228120000,
	}, versions)
}

func TestPanelSidebarMigrationKeepsExistingVersions(t *testing.T) {
	ctx := t.Context()
	database := openMigrationsTestDB(t)
	runner := db.NewMigrationRunner(database)
	require.NoError(t, runner.Run(ctx, migrationsBefore(t, All(), 20261228120000)))
	_, err := database.Writer.ExecContext(ctx, `
		INSERT INTO projects (id, name, created_at, updated_at)
		VALUES ('shop', 'Shop', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP);
		INSERT INTO project_panels (id, project_id, name, title, position, version, created_at, updated_at)
		VALUES ('board', 'shop', 'board', 'Board', 0, 1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP);
		INSERT INTO project_panel_versions (panel_id, version, html_gzip, created_by, created_at)
		VALUES ('board', 1, X'0102', 'user', CURRENT_TIMESTAMP);`)
	require.NoError(t, err)

	require.NoError(t, runner.Run(ctx, All()))
	var html []byte
	var sidebar *string
	err = database.Reader.QueryRowContext(ctx, `SELECT html_gzip, sidebar_json
		FROM project_panel_versions WHERE panel_id = 'board' AND version = 1`).Scan(&html, &sidebar)
	require.NoError(t, err)
	assert.Equal(t, []byte{1, 2}, html)
	assert.Nil(t, sidebar)
}

func TestProviderMetadataAndCWDBackfillMigrations(t *testing.T) {
	ctx := context.Background()
	database := openMigrationsTestDB(t)
	runner := db.NewMigrationRunner(database)
	baseMigrations := All()[:2]

	require.NoError(t, runner.Run(ctx, baseMigrations))
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := database.Writer.ExecContext(ctx, `
		INSERT INTO conversations (id, raw_messages, provider, file_last_access, usage, summary, created_at, updated_at, metadata, tool_results)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, "conv-1", `[]`, "openai", `{}`, `{}`, "summary", now, now, `{"profile":"codex"}`, `{}`)
	require.NoError(t, err)
	_, err = database.Writer.ExecContext(ctx, `
		INSERT INTO conversation_summaries (id, message_count, first_message, summary, usage, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, "conv-1", 1, "hello", "summary", `{}`, now, now)
	require.NoError(t, err)

	require.NoError(t, runner.Run(ctx, All()[2:6]))

	var provider, metadata string
	require.NoError(t, database.Writer.QueryRowContext(ctx, `SELECT provider, metadata FROM conversation_summaries WHERE id = ?`, "conv-1").Scan(&provider, &metadata))
	assert.Equal(t, "openai", provider)
	assert.Equal(t, `{"profile":"codex"}`, metadata)

	_, err = database.Writer.ExecContext(ctx, `ALTER TABLE conversations ADD COLUMN cwd TEXT`)
	require.NoError(t, err)
	_, err = database.Writer.ExecContext(ctx, `UPDATE conversations SET cwd = ? WHERE id = ?`, "/tmp/project", "conv-1")
	require.NoError(t, err)
	require.NoError(t, runner.Run(ctx, All()[6:]))

	var cwd string
	require.NoError(t, database.Writer.QueryRowContext(ctx, `SELECT cwd FROM conversation_summaries WHERE id = ?`, "conv-1").Scan(&cwd))
	assert.Equal(t, "/tmp/project", cwd)
}

func TestColumnMigrationsAreIdempotentWhenColumnsAlreadyExist(t *testing.T) {
	ctx := context.Background()
	database := openMigrationsTestDB(t)
	runner := db.NewMigrationRunner(database)

	require.NoError(t, runner.Run(ctx, All()[:2]))
	_, err := database.Writer.ExecContext(ctx, `ALTER TABLE conversation_summaries ADD COLUMN provider TEXT`)
	require.NoError(t, err)
	_, err = database.Writer.ExecContext(ctx, `ALTER TABLE conversations ADD COLUMN background_processes TEXT`)
	require.NoError(t, err)
	_, err = database.Writer.ExecContext(ctx, `ALTER TABLE conversation_summaries ADD COLUMN metadata TEXT`)
	require.NoError(t, err)
	_, err = database.Writer.ExecContext(ctx, `ALTER TABLE conversations ADD COLUMN cwd TEXT`)
	require.NoError(t, err)
	_, err = database.Writer.ExecContext(ctx, `ALTER TABLE conversation_summaries ADD COLUMN cwd TEXT`)
	require.NoError(t, err)

	require.NoError(t, runner.Run(ctx, All()[2:]))

	assertColumnExists(t, database.Writer.DB, "conversation_summaries", "provider")
	assertColumnExists(t, database.Writer.DB, "conversations", "background_processes")
	assertColumnExists(t, database.Writer.DB, "conversation_summaries", "metadata")
	assertColumnExists(t, database.Writer.DB, "conversations", "cwd")
	assertColumnExists(t, database.Writer.DB, "conversation_summaries", "cwd")
	assertIndexExists(t, database.Writer.DB, "idx_summaries_provider")
	assertIndexExists(t, database.Writer.DB, "idx_conversations_cwd_updated_at")
}

func TestCreateMigrationsAreSafeWhenSchemaAlreadyExists(t *testing.T) {
	ctx := context.Background()
	database := openMigrationsTestDB(t)

	tx, err := database.Writer.BeginTx(ctx, nil)
	require.NoError(t, err)
	initial := Migration20260204163000CreateConversations()
	require.NoError(t, initial.Up(tx))
	require.NoError(t, initial.Up(tx))
	require.NoError(t, tx.Commit())
	assertTableExists(t, database.Writer.DB, "conversations")
	assertTableExists(t, database.Writer.DB, "conversation_summaries")

	tx, err = database.Writer.BeginTx(ctx, nil)
	require.NoError(t, err)
	acp := Migration20260204163004CreateACPSessionUpdates()
	require.NoError(t, acp.Up(tx))
	require.NoError(t, acp.Up(tx))
	require.NoError(t, tx.Commit())
	assertTableExists(t, database.Writer.DB, "acp_session_updates")
	assertIndexExists(t, database.Writer.DB, "idx_acp_session_updates_session_id")
	assertIndexExists(t, database.Writer.DB, "idx_acp_session_updates_created_at")

	tx, err = database.Writer.BeginTx(ctx, nil)
	require.NoError(t, err)
	steering := Migration20260719170000CreateSteeringMessages()
	require.NoError(t, steering.Up(tx))
	require.NoError(t, steering.Up(tx))
	require.NoError(t, tx.Commit())
	assertTableExists(t, database.Writer.DB, "steering_messages")
	assertIndexExists(t, database.Writer.DB, "idx_steering_messages_conversation_id")

	tx, err = database.Writer.BeginTx(ctx, nil)
	require.NoError(t, err)
	runnerState := Migration20260806120000CreateRunnerState()
	require.NoError(t, runnerState.Up(tx))
	require.NoError(t, tx.Commit())

	tx, err = database.Writer.BeginTx(ctx, nil)
	require.NoError(t, err)
	controlPlaneAuth := Migration20260812120000CreateControlPlaneAuth()
	require.NoError(t, controlPlaneAuth.Up(tx))
	require.NoError(t, controlPlaneAuth.Up(tx))
	require.NoError(t, tx.Commit())
	assertTableExists(t, database.Writer.DB, "web_auth_sessions")
	assertTableExists(t, database.Writer.DB, "runner_credentials")
	assertTableExists(t, database.Writer.DB, "runner_enrollments")
	assertTableExists(t, database.Writer.DB, "runner_auth_challenges")
	assertIndexExists(t, database.Writer.DB, "idx_runner_credentials_active_runner")
	assertIndexExists(t, database.Writer.DB, "idx_runner_enrollments_status_expiry")
	assertIndexExists(t, database.Writer.DB, "idx_runner_auth_challenges_credential_expiry")

	tx, err = database.Writer.BeginTx(ctx, nil)
	require.NoError(t, err)
	userCredentials := Migration20260813120000CreateUserAPICredentials()
	require.NoError(t, userCredentials.Up(tx))
	require.NoError(t, userCredentials.Up(tx))
	require.NoError(t, tx.Commit())
	assertTableExists(t, database.Writer.DB, "user_api_credentials")
	assertTableExists(t, database.Writer.DB, "user_login_authorizations")
	assertIndexExists(t, database.Writer.DB, "idx_user_api_credentials_expiry")
	assertIndexExists(t, database.Writer.DB, "idx_user_login_authorizations_status_expiry")

	tx, err = database.Writer.BeginTx(ctx, nil)
	require.NoError(t, err)
	runnerDPoP := Migration20260813130000CreateRunnerDPoPReplays()
	require.NoError(t, runnerDPoP.Up(tx))
	require.NoError(t, runnerDPoP.Up(tx))
	require.NoError(t, tx.Commit())
	assertTableExists(t, database.Writer.DB, "runner_dpop_replays")
	assertTableMissing(t, database.Writer.DB, "runner_auth_challenges")
	assertIndexExists(t, database.Writer.DB, "idx_runner_dpop_replays_expiry")
}

func TestControlPlaneAuthMigrationConstraints(t *testing.T) {
	ctx := context.Background()
	database := openMigrationsTestDB(t)
	runner := db.NewMigrationRunner(database)
	require.NoError(t, runner.Run(ctx, All()))

	now := time.Now().UTC()
	_, err := database.Writer.ExecContext(ctx, `
		INSERT INTO runner_registrations (
			id, owner_id, host_instance_id, workspace_path, workspace_name, status, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, "runner-1", "owner-1", "host-1", "/workspace", "workspace", "offline", now, now)
	require.NoError(t, err)

	publicKey := make([]byte, 32)
	firstFingerprint := make([]byte, 32)
	firstFingerprint[0] = 1
	secondFingerprint := make([]byte, 32)
	secondFingerprint[0] = 2
	_, err = database.Writer.ExecContext(ctx, `
		INSERT INTO runner_credentials (
			id, runner_id, key_algorithm, public_key, public_key_sha256, approved_by, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?)
	`, "credential-1", "runner-1", "ed25519", publicKey, firstFingerprint, "admin@example.com", now)
	require.NoError(t, err)

	_, err = database.Writer.ExecContext(ctx, `
		INSERT INTO runner_credentials (
			id, runner_id, key_algorithm, public_key, public_key_sha256, approved_by, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?)
	`, "credential-2", "runner-1", "ed25519", publicKey, secondFingerprint, "admin@example.com", now)
	require.Error(t, err)

	_, err = database.Writer.ExecContext(ctx, `UPDATE runner_credentials SET revoked_at = ? WHERE id = ?`, now, "credential-1")
	require.NoError(t, err)
	_, err = database.Writer.ExecContext(ctx, `
		INSERT INTO runner_credentials (
			id, runner_id, key_algorithm, public_key, public_key_sha256, approved_by, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?)
	`, "credential-2", "runner-1", "ed25519", publicKey, secondFingerprint, "admin@example.com", now)
	require.NoError(t, err)

	deviceCodeHash := make([]byte, 32)
	deviceCodeHash[0] = 3
	_, err = database.Writer.ExecContext(ctx, `
		INSERT INTO runner_enrollments (
			id, device_code_sha256, user_code, owner_id, status, protocol_version,
			key_algorithm, public_key, public_key_sha256, host_instance_id,
			workspace_path, workspace_name, poll_interval_seconds, created_at, expires_at,
			runner_id, credential_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, "enrollment-1", deviceCodeHash, "ABCD-EFGH", "owner-1", "approved", 1,
		"ed25519", publicKey, secondFingerprint, "host-1", "/workspace", "workspace", 5,
		now, now.Add(time.Minute), "runner-1", "credential-2")
	require.NoError(t, err)

	otherDeviceCodeHash := make([]byte, 32)
	otherDeviceCodeHash[0] = 4
	_, err = database.Writer.ExecContext(ctx, `
		INSERT INTO runner_enrollments (
			id, device_code_sha256, user_code, status, protocol_version, key_algorithm,
			public_key, public_key_sha256, host_instance_id, workspace_path,
			workspace_name, poll_interval_seconds, created_at, expires_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, "enrollment-2", otherDeviceCodeHash, "ABCD-EFGH", "pending", 1, "ed25519",
		publicKey, secondFingerprint, "host-2", "/other", "other", 5, now, now.Add(time.Minute))
	require.Error(t, err)

	jtiHash := make([]byte, 32)
	jtiHash[0] = 5
	_, err = database.Writer.ExecContext(ctx, `
		INSERT INTO runner_dpop_replays (
			credential_id, jti_sha256, created_at, expires_at
		) VALUES (?, ?, ?, ?)
	`, "credential-2", jtiHash, now, now.Add(time.Minute))
	require.NoError(t, err)
	_, err = database.Writer.ExecContext(ctx, `
		INSERT INTO runner_dpop_replays (
			credential_id, jti_sha256, created_at, expires_at
		) VALUES (?, ?, ?, ?)
	`, "credential-2", jtiHash, now, now.Add(time.Minute))
	require.Error(t, err)

	_, err = database.Writer.ExecContext(ctx, `DELETE FROM runner_registrations WHERE id = ?`, "runner-1")
	require.NoError(t, err)

	var count int
	require.NoError(t, database.Writer.QueryRowContext(ctx, `SELECT COUNT(*) FROM runner_credentials WHERE runner_id = ?`, "runner-1").Scan(&count))
	assert.Zero(t, count)
	require.NoError(t, database.Writer.QueryRowContext(ctx, `SELECT COUNT(*) FROM runner_dpop_replays`).Scan(&count))
	assert.Zero(t, count)

	var enrollmentRunnerID, enrollmentCredentialID sql.NullString
	require.NoError(t, database.Writer.QueryRowContext(ctx, `SELECT runner_id, credential_id FROM runner_enrollments WHERE id = ?`, "enrollment-1").Scan(&enrollmentRunnerID, &enrollmentCredentialID))
	assert.False(t, enrollmentRunnerID.Valid)
	assert.False(t, enrollmentCredentialID.Valid)
}

func TestMigrationFunctionsReturnTransactionErrors(t *testing.T) {
	ctx := context.Background()
	database := openMigrationsTestDB(t)

	closedTx := func(t *testing.T) *sql.Tx {
		t.Helper()
		tx, err := database.Writer.BeginTx(ctx, nil)
		require.NoError(t, err)
		require.NoError(t, tx.Rollback())
		return tx
	}

	for _, tt := range []struct {
		name string
		run  func(*sql.Tx) error
	}{
		{"create conversations up", Migration20260204163000CreateConversations().Up},
		{"create conversations down", Migration20260204163000CreateConversations().Down},
		{"performance indexes up", Migration20260204163001AddPerformanceIndexes().Up},
		{"performance indexes down", Migration20260204163001AddPerformanceIndexes().Down},
		{"provider up", Migration20260204163002AddProviderToSummaries().Up},
		{"provider down", Migration20260204163002AddProviderToSummaries().Down},
		{"background processes up", Migration20260204163003AddBackgroundProcesses().Up},
		{"acp session updates up", Migration20260204163004CreateACPSessionUpdates().Up},
		{"acp session updates down", Migration20260204163004CreateACPSessionUpdates().Down},
		{"metadata up", Migration20260226120000AddMetadataToSummaries().Up},
		{"cwd up", Migration20260331120000AddCWDToConversations().Up},
		{"cwd down", Migration20260331120000AddCWDToConversations().Down},
		{"steering messages up", Migration20260719170000CreateSteeringMessages().Up},
		{"steering messages down", Migration20260719170000CreateSteeringMessages().Down},
		{"runner state up", Migration20260806120000CreateRunnerState().Up},
		{"runner state down", Migration20260806120000CreateRunnerState().Down},
		{"runner environment profile up", Migration20260807120000AddRunnerEnvironmentProfile().Up},
		{"runner environment profile down", Migration20260807120000AddRunnerEnvironmentProfile().Down},
		{"control plane auth up", Migration20260812120000CreateControlPlaneAuth().Up},
		{"control plane auth down", Migration20260812120000CreateControlPlaneAuth().Down},
		{"user API credentials up", Migration20260813120000CreateUserAPICredentials().Up},
		{"user API credentials down", Migration20260813120000CreateUserAPICredentials().Down},
		{"runner DPoP replays up", Migration20260813130000CreateRunnerDPoPReplays().Up},
		{"runner DPoP replays down", Migration20260813130000CreateRunnerDPoPReplays().Down},
		{"chat turns up", Migration20260906130000CreateChatTurns().Up},
		{"chat turns down", Migration20260906130000CreateChatTurns().Down},
		{"child steering up", Migration20260906160000ScopeChildSteering().Up},
		{"child steering down", Migration20260906160000ScopeChildSteering().Down},
		{"image artifacts up", Migration20260910120000CreateImageArtifacts().Up},
		{"image artifacts down", Migration20260910120000CreateImageArtifacts().Down},
		{"compaction history up", Migration20260920120000AddCompactionHistory().Up},
		{"compaction history down", Migration20260920120000AddCompactionHistory().Down},
		{"user refresh tokens up", Migration20260924120000CreateUserRefreshTokens().Up},
		{"user refresh tokens down", Migration20260924120000CreateUserRefreshTokens().Down},
		{"conversation search up", Migration20260929120000CreateConversationSearch().Up},
		{"conversation search down", Migration20260929120000CreateConversationSearch().Down},
		{"realtime transcript up", Migration20261017180000CreateRealtimeTranscript().Up},
		{"realtime transcript down", Migration20261017180000CreateRealtimeTranscript().Down},
		{"artifact checkpoints up", Migration20261201120000AddArtifactCheckpoints().Up},
		{"artifact checkpoints down", Migration20261201120000AddArtifactCheckpoints().Down},
		{"conversation tool results up", Migration20261201130000CreateConversationToolResults().Up},
		{"conversation tool results down", Migration20261201130000CreateConversationToolResults().Down},
		{"conversation messages up", Migration20261201140000CreateConversationMessages().Up},
		{"conversation messages down", Migration20261201140000CreateConversationMessages().Down},
		{"turn error code up", Migration20261212120000AddTurnErrorCode().Up},
		{"turn error code down", Migration20261212120000AddTurnErrorCode().Down},
		{"projects up", Migration20261226120000CreateProjects().Up},
		{"projects down", Migration20261226120000CreateProjects().Down},
		{"project data up", Migration20261227120000CreateProjectData().Up},
		{"project data down", Migration20261227120000CreateProjectData().Down},
		{"project panels up", Migration20261227130000CreateProjectPanels().Up},
		{"project panels down", Migration20261227130000CreateProjectPanels().Down},
		{"panel sidebar up", Migration20261228120000AddPanelSidebar().Up},
		{"panel sidebar down", Migration20261228120000AddPanelSidebar().Down},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.run(closedTx(t))

			require.Error(t, err)
		})
	}
}

func TestMigrationsDownFunctions(t *testing.T) {
	ctx := context.Background()
	database := openMigrationsTestDB(t)
	runner := db.NewMigrationRunner(database)
	require.NoError(t, runner.Run(ctx, All()))

	require.NoError(t, runner.Rollback(ctx, All()))
	assertColumnMissing(t, database.Writer.DB, "project_panel_versions", "sidebar_json")
	assertIndexMissing(t, database.Writer.DB, "idx_project_items_collection")

	require.NoError(t, runner.Rollback(ctx, All()))
	assertTableMissing(t, database.Writer.DB, "project_panel_versions")
	assertTableMissing(t, database.Writer.DB, "project_panels")

	require.NoError(t, runner.Rollback(ctx, All()))
	for _, table := range []string{"project_collections", "project_items", "project_item_history"} {
		assertTableMissing(t, database.Writer.DB, table)
	}
	assertColumnMissing(t, database.Writer.DB, "projects", "revision")

	require.NoError(t, runner.Rollback(ctx, All()))
	assertTableMissing(t, database.Writer.DB, "conversation_projects")
	assertTableMissing(t, database.Writer.DB, "projects")
	assertTableExists(t, database.Writer.DB, "conversations")

	// Error-code rollback leaves existing receipt diagnostics intact.
	require.NoError(t, runner.Rollback(ctx, All()))
	assertColumnMissing(t, database.Writer.DB, "chat_turns", "error_code")
	assertColumnExists(t, database.Writer.DB, "chat_turns", "error")

	// Message rollback packs rows back into the legacy columns.
	now := time.Now()
	_, err := database.Writer.ExecContext(ctx, `INSERT INTO conversations
		(id, raw_messages, provider, usage, created_at, updated_at, compaction_history)
		VALUES ('paged', X'5B5D', 'openai', '{}', ?, ?, ?), ('flat', X'5B5D', 'openai', '{}', ?, ?, NULL)`,
		now, now, []byte(`{"segments":[{"rawMessages":[],"marker":{"id":"one"}}],"activeDisplayStart":1}`), now, now)
	require.NoError(t, err)
	_, err = database.Writer.ExecContext(ctx, `INSERT INTO conversation_messages
		(conversation_id, segment, position, digest, item) VALUES
		('paged', 0, 0, X'00', '{"role":"user","content":"old"}'),
		('paged', 1, 1, X'00', '{"role":"assistant","content":"b"}'),
		('paged', 1, 0, X'00', '{"role":"user","content":"a"}'),
		('flat', 0, 0, X'00', '{"role":"user","content":"only"}')`)
	require.NoError(t, err)
	require.NoError(t, runner.Rollback(ctx, All()))
	assertTableMissing(t, database.Writer.DB, "conversation_messages")
	var restored []struct {
		RawType string  `db:"raw_type"`
		Raw     string  `db:"raw"`
		History *string `db:"history"`
	}
	require.NoError(t, database.Writer.SelectContext(ctx, &restored, `SELECT typeof(raw_messages) AS raw_type,
		CAST(raw_messages AS TEXT) AS raw, CAST(compaction_history AS TEXT) AS history
		FROM conversations WHERE id IN ('flat', 'paged') ORDER BY id`))
	require.Len(t, restored, 2)
	assert.Equal(t, "blob", restored[0].RawType)
	assert.JSONEq(t, `[{"role":"user","content":"only"}]`, restored[0].Raw)
	assert.Nil(t, restored[0].History)
	assert.JSONEq(t, `[{"role":"user","content":"a"},{"role":"assistant","content":"b"}]`, restored[1].Raw)
	require.NotNil(t, restored[1].History)
	assert.JSONEq(t, `{"segments":[{"rawMessages":[{"role":"user","content":"old"}],"marker":{"id":"one"}}],"activeDisplayStart":1}`,
		*restored[1].History)
	_, err = database.Writer.ExecContext(ctx, `DELETE FROM conversations WHERE id IN ('flat', 'paged')`)
	require.NoError(t, err)

	// Tool result rollback packs rows back into the legacy column.
	_, err = database.Writer.ExecContext(ctx, `INSERT INTO conversations
		(id, raw_messages, provider, usage, created_at, updated_at, tool_results)
		VALUES ('moved', '[]', 'openai', '{}', ?, ?, NULL), ('legacy', '[]', 'openai', '{}', ?, ?, '{"old":{}}')`,
		time.Now(), time.Now(), time.Now(), time.Now())
	require.NoError(t, err)
	_, err = database.Writer.ExecContext(ctx, `INSERT INTO conversation_tool_results (conversation_id, tool_call_id, result)
		VALUES ('moved', 'call-1', '{"toolName":"bash","success":true}')`)
	require.NoError(t, err)
	require.NoError(t, runner.Rollback(ctx, All()))
	assertTableMissing(t, database.Writer.DB, "conversation_tool_results")
	var packed []string
	require.NoError(t, database.Writer.SelectContext(ctx, &packed,
		`SELECT coalesce(json_extract(tool_results, '$."call-1".toolName'), tool_results) FROM conversations ORDER BY id`))
	assert.Equal(t, []string{`{"old":{}}`, "bash"}, packed)

	// Checkpoint rollback keeps the references themselves.
	require.NoError(t, runner.Rollback(ctx, All()))
	assertColumnMissing(t, database.Writer.DB, "conversation_artifacts", "checkpointed_at")
	assertColumnExists(t, database.Writer.DB, "conversation_artifacts", "artifact_id")

	require.NoError(t, runner.Rollback(ctx, All()))
	assertTableMissing(t, database.Writer.DB, "realtime_transcript")
	assertColumnMissing(t, database.Writer.DB, "steering_messages", "source_id")

	require.NoError(t, runner.Rollback(ctx, All()))
	assertTableMissing(t, database.Writer.DB, "conversation_search")
	assertTableMissing(t, database.Writer.DB, "conversation_search_entries")
	assertTableMissing(t, database.Writer.DB, "conversation_search_state")
	assertTableExists(t, database.Writer.DB, "conversations")

	// Refresh rollback leaves legacy families intact but removes the token tables.
	require.NoError(t, runner.Rollback(ctx, All()))
	assertTableMissing(t, database.Writer.DB, "user_access_tokens")
	assertTableMissing(t, database.Writer.DB, "user_refresh_tokens")
	assertTableExists(t, database.Writer.DB, "user_api_credentials")
	assertColumnMissing(t, database.Writer.DB, "user_login_authorizations", "refresh_token_sha256")

	// Removing the display archive leaves active model context and artifacts intact.
	require.NoError(t, runner.Rollback(ctx, All()))
	assertColumnMissing(t, database.Writer.DB, "conversations", "compaction_history")
	assertColumnExists(t, database.Writer.DB, "conversations", "raw_messages")
	assertTableExists(t, database.Writer.DB, "image_artifacts")

	// Image metadata rollback leaves conversation history intact.
	require.NoError(t, runner.Rollback(ctx, All()))
	assertTableMissing(t, database.Writer.DB, "conversation_artifacts")
	assertTableMissing(t, database.Writer.DB, "image_artifacts")
	assertTableExists(t, database.Writer.DB, "conversations")

	// Receipt rollback leaves ordinary conversations and runner history intact.
	require.NoError(t, runner.Rollback(ctx, All()))
	assertColumnMissing(t, database.Writer.DB, "steering_messages", "run_id")
	require.NoError(t, runner.Rollback(ctx, All()))
	assertTableMissing(t, database.Writer.DB, "chat_turns")
	assertTableExists(t, database.Writer.DB, "conversations")

	// DPoP rollback restores the legacy challenge table for the preceding migration.
	require.NoError(t, runner.Rollback(ctx, All()))
	assertTableMissing(t, database.Writer.DB, "runner_dpop_replays")
	assertTableExists(t, database.Writer.DB, "runner_auth_challenges")

	// User-credential rollback drops non-browser login state.
	require.NoError(t, runner.Rollback(ctx, All()))
	assertTableMissing(t, database.Writer.DB, "user_api_credentials")
	assertTableMissing(t, database.Writer.DB, "user_login_authorizations")

	// Control-plane-auth rollback drops web and runner authentication state.
	require.NoError(t, runner.Rollback(ctx, All()))
	assertTableMissing(t, database.Writer.DB, "web_auth_sessions")
	assertTableMissing(t, database.Writer.DB, "oidc_login_transactions")
	assertTableMissing(t, database.Writer.DB, "runner_credentials")
	assertTableMissing(t, database.Writer.DB, "runner_enrollments")
	assertTableMissing(t, database.Writer.DB, "runner_auth_challenges")

	// Runner-environment-profile rollback removes the affinity column.
	require.NoError(t, runner.Rollback(ctx, All()))
	assertColumnMissing(t, database.Writer.DB, "conversation_runner_affinity", "environment_profile")

	// Runner-state rollback drops durable runner tables.
	require.NoError(t, runner.Rollback(ctx, All()))
	assertTableMissing(t, database.Writer.DB, "runner_registrations")
	assertTableMissing(t, database.Writer.DB, "runner_runs")
	assertTableMissing(t, database.Writer.DB, "conversation_runner_affinity")

	// Steering rollback drops its queue table.
	require.NoError(t, runner.Rollback(ctx, All()))
	assertTableMissing(t, database.Writer.DB, "steering_messages")

	// The last migration drops only indexes, because SQLite cannot drop columns cheaply.
	require.NoError(t, runner.Rollback(ctx, All()))
	assertIndexMissing(t, database.Writer.DB, "idx_conversations_cwd_updated_at")
	assertIndexMissing(t, database.Writer.DB, "idx_summaries_cwd_updated_at")

	// Metadata migration intentionally has no rollback work, but should remove the migration record.
	require.NoError(t, runner.Rollback(ctx, All()))
	versions, err := runner.GetAppliedVersions(ctx)
	require.NoError(t, err)
	assert.NotContains(t, versions, int64(20260226120000))

	// ACPSession rollback drops its table.
	require.NoError(t, runner.Rollback(ctx, All()))
	assertTableMissing(t, database.Writer.DB, "acp_session_updates")

	// Background process and provider migrations leave columns in place but still roll back cleanly.
	require.NoError(t, runner.Rollback(ctx, All()))
	require.NoError(t, runner.Rollback(ctx, All()))

	// Performance index rollback removes its indexes.
	require.NoError(t, runner.Rollback(ctx, All()))
	assertIndexMissing(t, database.Writer.DB, "idx_conversations_created_at")

	// Initial migration rollback drops the conversation tables.
	require.NoError(t, runner.Rollback(ctx, All()))
	assertTableMissing(t, database.Writer.DB, "conversations")
	assertTableMissing(t, database.Writer.DB, "conversation_summaries")
}

func TestUserRefreshTokenMigrationPreservesLegacyCredentials(t *testing.T) {
	database := openMigrationsTestDB(t)
	runner := db.NewMigrationRunner(database)
	migrations := All()
	require.NoError(t, runner.Run(t.Context(), migrationsBefore(t, migrations, 20260924120000)))
	now := time.Now().UTC().Truncate(time.Second)
	for index, state := range []string{"active", "expired", "revoked"} {
		hash := make([]byte, 32)
		hash[0] = byte(index)
		expiry := now.Add(time.Hour)
		if state == "expired" {
			expiry = now.Add(-time.Minute)
		}
		var revokedAt any
		if state == "revoked" {
			revokedAt = now
		}
		_, err := database.Writer.ExecContext(t.Context(), `
			INSERT INTO user_api_credentials (id, token_sha256, issuer, subject, created_at, expires_at, revoked_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)
		`, state, hash, "issuer", "subject", now.Add(-time.Hour), expiry, revokedAt)
		require.NoError(t, err)
	}
	require.NoError(t, runner.Run(t.Context(), migrationsThrough(t, migrations, 20260924120000)))
	var copied, unchangedRevocations, refreshTokens int
	require.NoError(t, database.Writer.GetContext(t.Context(), &copied, `
		SELECT COUNT(*) FROM user_access_tokens a JOIN user_api_credentials c ON c.id = a.credential_id
		WHERE a.token_sha256 = c.token_sha256 AND a.created_at = c.created_at AND a.expires_at = c.expires_at
	`))
	assert.Equal(t, 3, copied)
	require.NoError(t, database.Writer.GetContext(t.Context(), &unchangedRevocations, `SELECT COUNT(*) FROM user_api_credentials WHERE revoked_at IS NOT NULL`))
	assert.Equal(t, 1, unchangedRevocations)
	require.NoError(t, database.Writer.GetContext(t.Context(), &refreshTokens, `SELECT COUNT(*) FROM user_refresh_tokens`))
	assert.Zero(t, refreshTokens)

	for index, name := range []string{"legacy-pending", "refresh-pending"} {
		hash := make([]byte, 32)
		hash[0] = byte(index)
		var refreshHash any
		if name == "refresh-pending" {
			refreshHash = hash
		}
		_, err := database.Writer.ExecContext(t.Context(), `
			INSERT INTO user_login_authorizations (
				id, device_code_sha256, user_code, token_sha256, refresh_token_sha256, status,
				client_name, client_os, client_arch, kodelet_version, poll_interval_seconds, created_at, expires_at
			) VALUES (?, ?, ?, ?, ?, 'pending', 'kodelet', 'linux', 'amd64', 'test', 5, ?, ?)
		`, name, hash, name, hash, refreshHash, now, now.Add(time.Minute))
		require.NoError(t, err)
	}

	// Rollback must not turn an initial short access token back into a long-lived bearer.
	_, err := database.Writer.ExecContext(t.Context(), `
		INSERT INTO user_refresh_tokens (token_sha256, credential_id, created_at)
		VALUES (?, 'active', ?)
	`, make([]byte, 32), now)
	require.NoError(t, err)
	require.NoError(t, runner.Rollback(t.Context(), migrations))
	var reason string
	require.NoError(t, database.Writer.GetContext(t.Context(), &reason, `SELECT revoke_reason FROM user_api_credentials WHERE id = 'active' AND revoked_at IS NOT NULL`))
	assert.Equal(t, "token schema rollback", reason)
	var pending, expired int
	require.NoError(t, database.Writer.GetContext(t.Context(), &pending, `SELECT COUNT(*) FROM user_login_authorizations WHERE id = 'legacy-pending' AND status = 'pending'`))
	assert.Equal(t, 1, pending)
	require.NoError(t, database.Writer.GetContext(t.Context(), &expired, `SELECT COUNT(*) FROM user_login_authorizations WHERE id = 'refresh-pending' AND status = 'expired'`))
	assert.Equal(t, 1, expired)
}

// migrationsBefore returns the prefix applied before version, so upgrade tests
// stay pinned to their migration when later migrations are added.
func migrationsBefore(t *testing.T, migrations []db.Migration, version int64) []db.Migration {
	t.Helper()

	for index, migration := range migrations {
		if migration.Version == version {
			return migrations[:index]
		}
	}
	require.FailNowf(t, "migration not found", "version %d", version)
	return nil
}

func migrationsThrough(t *testing.T, migrations []db.Migration, version int64) []db.Migration {
	t.Helper()

	return migrations[:len(migrationsBefore(t, migrations, version))+1]
}

func openMigrationsTestDB(t *testing.T) *db.DB {
	t.Helper()

	database, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "migrations.db"))
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, database.Close())
	})
	return database
}

func assertTableExists(t *testing.T, database *sql.DB, name string) {
	t.Helper()

	var exists bool
	require.NoError(t, database.QueryRow(`SELECT COUNT(*) > 0 FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&exists))
	assert.True(t, exists, "table %s should exist", name)
}

func assertTableMissing(t *testing.T, database *sql.DB, name string) {
	t.Helper()

	var exists bool
	require.NoError(t, database.QueryRow(`SELECT COUNT(*) > 0 FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&exists))
	assert.False(t, exists, "table %s should not exist", name)
}

func assertColumnExists(t *testing.T, database *sql.DB, table, column string) {
	t.Helper()

	var exists bool
	require.NoError(t, database.QueryRow(`SELECT COUNT(*) > 0 FROM pragma_table_info(?1) WHERE name = ?2`, table, column).Scan(&exists))
	assert.True(t, exists, "column %s.%s should exist", table, column)
}

func assertColumnMissing(t *testing.T, database *sql.DB, table, column string) {
	t.Helper()

	var exists bool
	require.NoError(t, database.QueryRow(`SELECT COUNT(*) > 0 FROM pragma_table_info(?1) WHERE name = ?2`, table, column).Scan(&exists))
	assert.False(t, exists, "column %s.%s should not exist", table, column)
}

func assertIndexExists(t *testing.T, database *sql.DB, name string) {
	t.Helper()

	var exists bool
	require.NoError(t, database.QueryRow(`SELECT COUNT(*) > 0 FROM sqlite_master WHERE type = 'index' AND name = ?`, name).Scan(&exists))
	assert.True(t, exists, "index %s should exist", name)
}

func assertIndexMissing(t *testing.T, database *sql.DB, name string) {
	t.Helper()

	var exists bool
	require.NoError(t, database.QueryRow(`SELECT COUNT(*) > 0 FROM sqlite_master WHERE type = 'index' AND name = ?`, name).Scan(&exists))
	assert.False(t, exists, "index %s should not exist", name)
}
