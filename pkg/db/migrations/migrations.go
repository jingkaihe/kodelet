// Package migrations contains all database migrations for kodelet.
// Migrations use Rails-style timestamp versioning (YYYYMMDDHHmmss).
package migrations

import (
	"github.com/jingkaihe/kodelet/pkg/db"
)

// All returns all registered migrations in the correct order.
// New migrations should be added to this list.
func All() []db.Migration {
	return []db.Migration{
		Migration20260204163000CreateConversations(),
		Migration20260204163001AddPerformanceIndexes(),
		Migration20260204163002AddProviderToSummaries(),
		Migration20260204163003AddBackgroundProcesses(),
		Migration20260204163004CreateACPSessionUpdates(),
		Migration20260226120000AddMetadataToSummaries(),
		Migration20260331120000AddCWDToConversations(),
		Migration20260719170000CreateSteeringMessages(),
		Migration20260806120000CreateRunnerState(),
		Migration20260807120000AddRunnerEnvironmentProfile(),
		Migration20260812120000CreateControlPlaneAuth(),
		Migration20260813120000CreateUserAPICredentials(),
		Migration20260813130000CreateRunnerDPoPReplays(),
		Migration20260906130000CreateChatTurns(),
		Migration20260906160000ScopeChildSteering(),
		Migration20260910120000CreateImageArtifacts(),
		Migration20260920120000AddCompactionHistory(),
		Migration20260924120000CreateUserRefreshTokens(),
		Migration20260929120000CreateConversationSearch(),
		Migration20261017180000CreateRealtimeTranscript(),
		Migration20261201120000AddArtifactCheckpoints(),
		Migration20261201130000CreateConversationToolResults(),
		Migration20261201140000CreateConversationMessages(),
		Migration20261212120000AddTurnErrorCode(),
		Migration20261226120000CreateProjects(),
		Migration20261227120000CreateProjectData(),
		Migration20261227130000CreateProjectPanels(),
		Migration20261228120000AddPanelSidebar(),
	}
}
