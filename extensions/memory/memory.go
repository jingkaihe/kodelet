package main

import (
	"context"
	"strings"
	"time"

	"github.com/pkg/errors"

	"github.com/jingkaihe/kodelet/sdk/go/agent"
	"github.com/jingkaihe/kodelet/sdk/go/extension"
	"github.com/jingkaihe/kodelet/sdk/go/taskprogress"
)

const (
	searchToolName = "memory_search"
	queryToolName  = "memory_query"
	recallToolName = "memory_recall"

	defaultQueryRows      = 50
	maxQueryRows          = 500
	defaultQueryCellChars = 2000
	maxQueryCellChars     = 20_000

	queryToolTimeout  = 45 * time.Second
	recallToolTimeout = 5 * time.Minute
	recallTimeout     = recallToolTimeout - 15*time.Second
	defaultRecallTurn = 12

	recallProfileName = "memory-recall"
)

// querier runs read-only SQL against the daemon's conversation event log.
type querier interface {
	QueryConversations(ctx context.Context, sql string, opts agent.QueryConversationsOptions) (agent.ConversationQueryResult, error)
}

// recallRequest is one memory_recall run.
type recallRequest struct {
	Goal     string
	MaxTurns int
	Profile  string
	Call     extension.CallInfo
	Progress *taskprogress.Progress
}

// recaller answers a recall goal, normally with a child agent session.
type recaller func(ctx context.Context, request recallRequest) (string, error)

type memory struct {
	querier querier
	recall  recaller
	// profile names the recall agent's model profile; empty uses the
	// daemon's default profile.
	profile string
}

type queryInput struct {
	SQL          string `json:"sql" jsonschema:"One read-only SQLite SELECT, WITH, or VALUES statement over the conversations, events, and events_fts tables"`
	MaxRows      int    `json:"max_rows,omitempty" jsonschema:"Maximum rows to return, 1-500; defaults to 50"`
	MaxCellChars int    `json:"max_cell_chars,omitempty" jsonschema:"Maximum characters per text value, 1-20000; defaults to 2000"`
}

type searchInput struct {
	Query          string   `json:"query" jsonschema:"A few distinctive words or \"exact phrases\""`
	CWD            string   `json:"cwd,omitempty" jsonschema:"Only conversations saved with this exact absolute working directory"`
	Kinds          []string `json:"kinds,omitempty" jsonschema:"Only these event kinds: text, thinking, tool-use, tool-result, compaction, notice; defaults to all but thinking"`
	IncludeCurrent bool     `json:"include_current,omitempty" jsonschema:"Also search this conversation's latest messages and the agents it started; its history from before compaction is always searched"`
	Limit          int      `json:"limit,omitempty" jsonschema:"Maximum conversations to return, 1-25; defaults to 8"`
}

type recallInput struct {
	Goal     string `json:"goal" jsonschema:"What to find out from past conversations, with any names, dates, directories, or conversation IDs you already know"`
	MaxTurns int    `json:"max_turns,omitempty" jsonschema:"Advisory number of research turns; defaults to 12"`
}

func newExtension(client querier, recall recaller) *extension.Extension {
	m := &memory{querier: client, recall: recall}
	ext := extension.New(extension.Metadata{Name: "memory", Version: version})
	// memory_recall is opt-in: agents in evals always answered with
	// memory_search and memory_query, which are faster and cheaper.
	ext.OnInitialize(func(_ context.Context, params extension.InitializeParams) error {
		return m.configure(ext, params.Extension.Config)
	})
	extension.RegisterTool(ext, extension.Tool[searchInput]{
		Name:         searchToolName,
		Description:  searchDescription,
		Short:        searchShort,
		OutputSchema: searchOutputSchema,
		Timeout:      queryToolTimeout,
		Execute:      m.search,
	})
	extension.RegisterTool(ext, extension.Tool[queryInput]{
		Name:         queryToolName,
		Description:  queryDescription,
		Short:        queryShort,
		OutputSchema: queryOutputSchema,
		Timeout:      queryToolTimeout,
		Execute:      m.query,
	})
	return ext
}

// configure registers memory_recall and, optionally, its agent's profile
// from extensions.config, for example:
//
//	extensions:
//	  config:
//	    memory:
//	      recall: true
//	      profile:
//	        provider: openai
//	        model: gpt-6-luna
//	        reasoning_effort: low
func (m *memory) configure(ext *extension.Extension, config map[string]any) error {
	host, err := configuredHost(config)
	if err != nil {
		return err
	}
	ext.SetMetadata(extension.Metadata{Name: "memory", Version: version, Host: host})
	recall := false
	if raw, ok := config["recall"]; ok && raw != nil {
		enabled, ok := raw.(bool)
		if !ok {
			return errors.New("memory config.recall must be true or false")
		}
		recall = enabled
	}
	raw, hasProfile := config["profile"]
	hasProfile = hasProfile && raw != nil
	if hasProfile && !recall {
		return errors.New("memory config.profile configures memory_recall; set memory config.recall to true to enable it")
	}
	if hasProfile && host == extension.HostDaemon {
		return errors.New("memory config.profile needs memory config.host: runner, because daemon extensions cannot register profiles")
	}
	if !recall {
		return nil
	}
	extension.RegisterTool(ext, extension.Tool[recallInput]{
		Name:        recallToolName,
		Description: recallDescription,
		Short:       recallShort,
		Timeout:     recallToolTimeout,
		Execute:     m.recallTool,
	})
	if !hasProfile {
		return nil
	}
	profile, ok := raw.(map[string]any)
	if !ok {
		return errors.New("memory config.profile must be a mapping with provider and model")
	}
	registration := extension.ProfileRegistration{Name: recallProfileName, Hidden: true, Settings: map[string]any{}}
	for key, value := range profile {
		switch key {
		case "provider", "model":
			text, ok := value.(string)
			if !ok || strings.TrimSpace(text) == "" {
				return errors.Errorf("memory config.profile.%s must be a non-empty string", key)
			}
			if key == "provider" {
				registration.Provider = strings.TrimSpace(text)
			} else {
				registration.Model = strings.TrimSpace(text)
			}
		case "allowed_tools", "enable_fs_search_tools", "skills", "code_mode":
			// The recall agent's tools are fixed: memory_search and memory_query.
			return errors.Errorf("memory config.profile.%s is not configurable; the recall agent only searches and queries memory", key)
		default:
			registration.Settings[key] = value
		}
	}
	if registration.Provider == "" || registration.Model == "" {
		return errors.New("memory config.profile needs provider and model")
	}
	m.profile = ext.RegisterProfile(registration)
	return nil
}

// configuredHost runs memory in the daemon, beside the event log, unless
// config.host says otherwise or a recall profile needs a runner.
func configuredHost(config map[string]any) (extension.Host, error) {
	raw, ok := config["host"]
	if !ok || raw == nil {
		if config["profile"] != nil {
			return extension.HostRunner, nil
		}
		return extension.HostDaemon, nil
	}
	switch host, _ := raw.(string); extension.Host(host) {
	case extension.HostDaemon, extension.HostRunner:
		return extension.Host(host), nil
	}
	return "", errors.New("memory config.host must be daemon or runner")
}

// source answers queries in the daemon directly, and elsewhere through kodelet acp.
func (m *memory) source(tc *extension.ToolContext) querier {
	if tc.CanQueryConversations() {
		return tc
	}
	return m.querier
}

func (m *memory) query(ctx context.Context, in queryInput, tc *extension.ToolContext) (extension.ToolResult, error) {
	sql := strings.TrimSpace(in.SQL)
	if sql == "" {
		return failure("sql must be a non-empty SELECT, WITH, or VALUES statement"), nil
	}
	failed := func(result extension.ToolResult) (extension.ToolResult, error) {
		result.Data = presentationData(failedQueryPresentation(sql))
		return result, nil
	}
	maxRows, err := bounded("max_rows", in.MaxRows, defaultQueryRows, maxQueryRows)
	if err != nil {
		return failed(failure(err.Error()))
	}
	maxCellChars, err := bounded("max_cell_chars", in.MaxCellChars, defaultQueryCellChars, maxQueryCellChars)
	if err != nil {
		return failed(failure(err.Error()))
	}
	result, err := m.source(tc).QueryConversations(ctx, sql, agent.QueryConversationsOptions{MaxRows: maxRows, MaxCellChars: maxCellChars})
	if err != nil {
		return failed(queryFailure(err))
	}
	return extension.ToolResult{
		Content: formatQueryResult(result, tc.ConversationID, maxRows, maxCellChars),
		Data:    presentationData(queryPresentation(sql, result)),
		StructuredContent: map[string]any{
			"columns":                 result.Columns,
			"rows":                    result.Rows,
			"truncated":               result.Truncated,
			"truncated_cells":         result.TruncatedCells,
			"index_pending":           result.IndexPending,
			"current_conversation_id": tc.ConversationID,
		},
	}, nil
}

func (m *memory) search(ctx context.Context, in searchInput, tc *extension.ToolContext) (extension.ToolResult, error) {
	request, err := newSearchRequest(in, tc.ConversationID)
	if err != nil {
		return failure(err.Error()), nil
	}
	source := m.source(tc)
	hits, err := runSearch(ctx, source, request, false)
	if err != nil {
		return queryFailure(err), nil
	}
	anyTerm := false
	if len(hits.Conversations) == 0 && len(request.Terms) > 1 {
		if hits, err = runSearch(ctx, source, request, true); err != nil {
			return queryFailure(err), nil
		}
		anyTerm = true
	}
	return extension.ToolResult{
		Content:           formatSearchResult(request, hits, anyTerm),
		StructuredContent: searchStructuredContent(request, hits, anyTerm),
	}, nil
}

func runSearch(ctx context.Context, source querier, request searchRequest, anyTerm bool) (searchHits, error) {
	result, err := source.QueryConversations(ctx, request.SQL(anyTerm), agent.QueryConversationsOptions{
		MaxRows:      request.Limit*maxHitsPerConversation + 1,
		MaxCellChars: 600,
	})
	if err != nil {
		return searchHits{}, err
	}
	return parseSearchHits(result)
}

func (m *memory) recallTool(ctx context.Context, in recallInput, tc *extension.ToolContext) (extension.ToolResult, error) {
	goal := strings.TrimSpace(in.Goal)
	if goal == "" {
		return failure("goal must describe what to find out"), nil
	}
	maxTurns := in.MaxTurns
	if maxTurns <= 0 {
		maxTurns = defaultRecallTurn
	}
	if tc.RunnerID == "" || tc.ConversationID == "" {
		return failure(recallToolName + " requires a runner-backed conversation"), nil
	}
	progress := taskprogress.New(tc, taskprogress.Options{
		Kind:             recallToolName,
		Task:             goal,
		CWD:              tc.CWD,
		RunningTitle:     "Recalling past work",
		CompletedTitle:   "Recalled past work",
		FailedTitle:      "Recall failed",
		RespondingDetail: "writing findings",
		Logger:           tc.Log,
	})
	_ = progress.Start(ctx)
	content, err := m.recall(ctx, recallRequest{
		Goal:     goal,
		MaxTurns: maxTurns,
		Profile:  m.profile,
		Call:     tc.CallInfo,
		Progress: progress,
	})
	content = strings.TrimSpace(content)
	if err == nil && content == "" {
		err = errors.New("the recall agent returned an empty answer")
	}
	if err != nil {
		message := recallToolName + " failed: " + err.Error()
		if errors.Is(err, context.DeadlineExceeded) {
			message = recallToolName + " timed out; narrow the goal or use memory_search and memory_query directly"
		}
		snapshot := progress.Finish(context.WithoutCancel(ctx), false, message)
		return extension.ToolResult{Content: message, Error: message, Data: map[string]any{"taskRun": snapshot}}, nil
	}
	snapshot := progress.Finish(ctx, true, "")
	return extension.ToolResult{Content: content, StructuredContent: content, Data: map[string]any{"taskRun": snapshot}}, nil
}

func bounded(name string, value, fallback, limit int) (int, error) {
	if value == 0 {
		return fallback, nil
	}
	if value < 1 || value > limit {
		return 0, errors.Errorf("%s must be between 1 and %d", name, limit)
	}
	return value, nil
}

func failure(message string) extension.ToolResult {
	return extension.ToolResult{Content: message, Error: message}
}

// queryFailure explains a failed query so the agent can fix and retry it.
func queryFailure(err error) extension.ToolResult {
	var rpcErr *agent.RPCError
	switch {
	case errors.Is(err, agent.ErrConversationQueryUnsupported), errors.Is(err, agent.ErrConversationsUnsupported):
		return failure("This Kodelet daemon cannot query conversations. Update Kodelet and restart the daemon.")
	case errors.As(err, &rpcErr):
		return failure("The query failed: " + rpcErr.Message + "\nFix the SQL and retry; the tables and columns are listed in the memory_query description.")
	case errors.Is(err, context.Canceled):
		return failure("The query was cancelled.")
	default:
		return failure("The query failed: " + err.Error())
	}
}
