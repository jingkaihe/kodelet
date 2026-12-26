// Package projects groups saved conversations and supplies defaults for new ones.
package projects

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/pkg/errors"
)

// Unassigned filters conversations that belong to no project.
const Unassigned = "none"

const maxNameLength = 100

var (
	// ErrNotFound reports an unknown project.
	ErrNotFound = errors.New("project not found")
	// ErrConversationNotFound reports a conversation that has not been saved.
	ErrConversationNotFound = errors.New("conversation not found")
	// ErrActive reports a project with a running conversation.
	ErrActive = errors.New("a conversation in this project is running; wait for it to finish or stop it first")
)

// Project is a named group of conversations. Its settings are defaults for new
// conversations, not constraints: each conversation keeps its own.
type Project struct {
	ID                 string    `db:"id" json:"id"`
	Name               string    `db:"name" json:"name"`
	RunnerID           string    `db:"runner_id" json:"runnerId,omitempty"`
	CWD                string    `db:"cwd" json:"cwd,omitempty"`
	Profile            string    `db:"profile" json:"profile,omitempty"`
	EnvironmentProfile string    `db:"environment_profile" json:"environmentProfile,omitempty"`
	ConversationCount  int       `db:"conversation_count" json:"conversationCount"`
	CreatedAt          time.Time `db:"created_at" json:"createdAt"`
	UpdatedAt          time.Time `db:"updated_at" json:"updatedAt"`
}

// Settings are the values a user chooses for a project. A folder and an
// environment profile belong to a runner, so both require RunnerID.
type Settings struct {
	Name               string `json:"name"`
	RunnerID           string `json:"runnerId,omitempty"`
	CWD                string `json:"cwd,omitempty"`
	Profile            string `json:"profile,omitempty"`
	EnvironmentProfile string `json:"environmentProfile,omitempty"`
}

// CreateRequest creates a project.
type CreateRequest struct {
	Settings
	// IncludeFolderConversations adds saved conversations that use the project's
	// runner and folder and are in no other project.
	IncludeFolderConversations bool `json:"includeFolderConversations,omitempty"`
}

// UpdateRequest changes the given settings and leaves the others alone.
type UpdateRequest struct {
	Name               *string `json:"name,omitempty"`
	RunnerID           *string `json:"runnerId,omitempty"`
	CWD                *string `json:"cwd,omitempty"`
	Profile            *string `json:"profile,omitempty"`
	EnvironmentProfile *string `json:"environmentProfile,omitempty"`
}

// Settings returns the project's current settings.
func (p Project) Settings() Settings {
	return Settings{
		Name:               p.Name,
		RunnerID:           p.RunnerID,
		CWD:                p.CWD,
		Profile:            p.Profile,
		EnvironmentProfile: p.EnvironmentProfile,
	}
}

// Apply returns settings changed by the request. A different runner drops the
// previous runner's folder and environment profile unless new ones are given.
func (r UpdateRequest) Apply(settings Settings) Settings {
	if r.RunnerID != nil && strings.TrimSpace(*r.RunnerID) != settings.RunnerID {
		settings.CWD, settings.EnvironmentProfile = "", ""
	}
	for value, target := range map[*string]*string{
		r.Name:               &settings.Name,
		r.RunnerID:           &settings.RunnerID,
		r.CWD:                &settings.CWD,
		r.Profile:            &settings.Profile,
		r.EnvironmentProfile: &settings.EnvironmentProfile,
	} {
		if value != nil {
			*target = *value
		}
	}
	return settings
}

// Normalize trims settings and reports invalid ones.
func (s Settings) Normalize() (Settings, error) {
	s.Name = strings.TrimSpace(s.Name)
	s.RunnerID = strings.TrimSpace(s.RunnerID)
	s.CWD = strings.TrimSpace(s.CWD)
	s.Profile = strings.TrimSpace(s.Profile)
	s.EnvironmentProfile = strings.TrimSpace(s.EnvironmentProfile)
	switch {
	case s.Name == "":
		return s, errors.New("a project needs a name")
	case utf8.RuneCountInString(s.Name) > maxNameLength:
		return s, errors.Errorf("a project name can have at most %d characters", maxNameLength)
	case strings.ContainsFunc(s.Name, unicode.IsControl):
		return s, errors.New("a project name cannot contain control characters")
	case s.RunnerID == "" && (s.CWD != "" || s.EnvironmentProfile != ""):
		return s, errors.New("choose a runner for the project's folder and runner profile")
	}
	return s, nil
}
