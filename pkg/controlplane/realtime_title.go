package controlplane

import (
	"context"

	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/logger"
)

// spokenTitle names a conversation that has no messages yet, only speech. It
// prefers the user's first full sentence to a greeting.
func (s *Server) spokenTitle(ctx context.Context, conversationID string) string {
	if s.turns == nil {
		return ""
	}
	var text string
	err := s.turns.db.Reader.GetContext(ctx, &text, `SELECT COALESCE((
		SELECT text FROM realtime_transcript WHERE conversation_id = ? AND role = 'user' AND text <> ''
		ORDER BY LENGTH(text) < 40, sequence LIMIT 1), '')`, conversationID)
	if err != nil {
		logger.G(ctx).WithError(err).WithField("conversation_id", conversationID).Warn("failed to name the spoken conversation")
	}
	return conversations.ConversationTitle(nil, text)
}
