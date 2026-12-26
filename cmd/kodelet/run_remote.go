package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	llmbase "github.com/jingkaihe/kodelet/pkg/llm/base"
	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/jingkaihe/kodelet/pkg/runner/localstate"
	"github.com/jingkaihe/kodelet/pkg/tools/renderers"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/pkg/errors"
	"github.com/spf13/cobra"
)

func addRemoteRunFlags(cmd *cobra.Command) {
	cmd.Flags().String("server", defaultRunnerServer, "Server URL (or KODELET_SERVER)")
	cmd.Flags().String("auth-token", "", "API authentication token (or KODELET_AUTH_TOKEN)")
	cmd.Flags().String("runner", "", "Workspace runner ID, ID prefix, or display name")
	cmd.Flags().String("runner-profile", "", "Runner environment profile")
}

// addCodeModeFlag adds a per-run code mode override to commands that start agent runs.
func addCodeModeFlag(cmd *cobra.Command) {
	cmd.Flags().String("code-mode", "", "Code mode for this run: off, on, or only (defaults to the runner's code_mode)")
}

func runControlPlaneCommand(cmd *cobra.Command, args []string) error {
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	request, resultOnly, err := remoteRunRequest(cmd, args)
	if err != nil {
		return err
	}
	server, token, err := prepareClientServer(ctx, cmd)
	if err != nil {
		return err
	}
	runner, err := prepareOneShotRunner(ctx, cmd, server, token, &request)
	if err != nil {
		return errors.Wrap(err, "could not start the query")
	}
	if !resultOnly {
		ctx = extensions.ContextWithUIInputBroker(ctx, extensions.NewTerminalUIInputBroker(os.Stdin, cmd.ErrOrStderr()))
	}
	return executeRemoteRun(ctx, runner, request, resultOnly, cmd.OutOrStdout(), cmd.ErrOrStderr())
}

func remoteRunRequest(cmd *cobra.Command, args []string) (chat.ChatRequest, bool, error) {
	var request chat.ChatRequest
	// Every unsupported explicit flag fails before attachment reads or submission.
	// These runner/provider installation settings must not be silently forwarded.
	for _, name := range []string{"fragment-dirs", "sysprompt", "sysprompt-arg", "allowed-domains-file", "anthropic-api-access", "account", "tool-mode", "context-patterns", "compact-ratio", "enable-openai-search"} {
		if cmd.Flags().Changed(name) {
			return request, false, errors.Errorf("--%s cannot be set for an individual query; set it in the server or runner configuration", name)
		}
	}
	if cmd.Flags().Changed("no-save") {
		return request, false, errors.New("--no-save is no longer supported; all conversations are saved automatically")
	}
	request.ConversationID, _ = cmd.Flags().GetString("resume")
	request.ConversationID = strings.TrimSpace(request.ConversationID)
	follow, _ := cmd.Flags().GetBool("follow")
	if follow && request.ConversationID != "" {
		return request, false, errors.New("--follow and --resume cannot be used together")
	}
	if cmd.Flags().Changed("project") && (follow || request.ConversationID != "") {
		return request, false, errProjectNewConversations
	}
	request.CWD, _ = cmd.Flags().GetString("cwd")
	request.CWD = strings.TrimSpace(request.CWD)
	if selector, _ := cmd.Flags().GetString("runner"); follow && request.CWD == "" && strings.TrimSpace(selector) == "" {
		return request, false, errors.New("--follow requires --runner or --cwd to choose which conversation history to search")
	}
	request.EnvironmentProfile, _ = cmd.Flags().GetString("runner-profile")
	if cmd.Flags().Changed("profile") {
		request.Profile, _ = cmd.Flags().GetString("profile")
	}
	options, err := remoteRunExecutionOptions(cmd)
	if err != nil {
		return request, false, err
	}
	request.Options = options
	query, err := getQueryFromStdinOrArgs(args)
	recipe, _ := cmd.Flags().GetString("recipe")
	images, _ := cmd.Flags().GetStringSlice("image")
	if err != nil && recipe == "" && len(images) == 0 {
		return request, false, err
	}
	if recipe != "" {
		arguments, _ := cmd.Flags().GetStringToString("arg")
		query = strings.TrimSpace("/" + strings.TrimPrefix(recipe, "/") + " " + formatFragmentDisplayArgs(arguments) + " " + query)
	} else if cmd.Flags().Changed("arg") {
		return request, false, errors.New("--arg requires --recipe")
	}
	request.Message = query
	for _, image := range images {
		block, err := remoteRunImage(image)
		if err != nil {
			return request, false, err
		}
		request.Content = append(request.Content, block)
	}
	if _, _, err := chat.NormalizeRequest(request); err != nil {
		return request, false, err
	}
	if strings.TrimSpace(query) == "" && len(request.Content) == 0 {
		return request, false, errors.New("no query provided")
	}
	resultOnly, _ := cmd.Flags().GetBool("result-only")
	return request, resultOnly, nil
}

func remoteRunImage(input string) (chat.ChatContentBlock, error) {
	input = strings.TrimSpace(input)
	if strings.HasPrefix(input, "https://") || strings.HasPrefix(input, "data:") {
		return chat.ChatContentBlock{Type: "image", ImageURL: &chat.ChatImageURLSource{URL: input}}, nil
	}
	if strings.Contains(input, "://") && !strings.HasPrefix(input, "file://") {
		return chat.ChatContentBlock{}, errors.New("image URLs must use HTTPS")
	}
	data, err := llmbase.ReadImageFileAsDataURL(strings.TrimPrefix(input, "file://"))
	if err != nil {
		return chat.ChatContentBlock{}, errors.Wrap(err, "failed to read the image attachment")
	}
	return chat.ChatContentBlock{Type: "image", ImageURL: &chat.ChatImageURLSource{URL: data}}, nil
}

func remoteRunExecutionOptions(cmd *cobra.Command) (*llmtypes.ExecutionOptions, error) {
	options := &llmtypes.ExecutionOptions{}
	for flag, target := range map[string]**string{
		"provider": &options.Provider, "model": &options.Model,
		"weak-model": &options.WeakModel, "reasoning-effort": &options.ReasoningEffort,
		"code-mode": &options.CodeMode,
	} {
		if cmd.Flags().Changed(flag) {
			value, err := cmd.Flags().GetString(flag)
			if err != nil {
				return nil, err
			}
			*target = &value
		}
	}
	for flag, target := range map[string]**int{
		"max-tokens": &options.MaxTokens, "weak-model-max-tokens": &options.WeakModelMaxTokens,
		"thinking-budget-tokens": &options.ThinkingBudgetTokens, "max-turns": &options.MaxTurns,
	} {
		if cmd.Flags().Changed(flag) {
			value, err := cmd.Flags().GetInt(flag)
			if err != nil {
				return nil, err
			}
			*target = &value
		}
	}
	for flag, target := range map[string]**bool{
		"use-weak-model": &options.UseWeakModel, "no-tools": &options.NoTools,
		"no-extensions": &options.NoExtensions, "no-skills": &options.NoSkills,
		"enable-fs-search-tools": &options.EnableFSSearchTools,
	} {
		if cmd.Flags().Changed(flag) {
			value, err := cmd.Flags().GetBool(flag)
			if err != nil {
				return nil, err
			}
			*target = &value
		}
	}
	if cmd.Flags().Changed("allowed-tools") {
		value, err := cmd.Flags().GetStringSlice("allowed-tools")
		if err != nil {
			return nil, err
		}
		// Encode an explicit empty list as [], never null (which is rejected).
		value = append([]string{}, value...)
		options.AllowedTools = &value
	}
	return options, options.Validate()
}

func prepareOneShotRunner(ctx context.Context, cmd *cobra.Command, server, token string, request *chat.ChatRequest) (*chat.Client, error) {
	httpClient, err := controlPlaneHTTPClient(cmd, server, &http.Client{})
	if err != nil {
		return nil, err
	}
	selector, _ := cmd.Flags().GetString("runner")
	var runner *chat.Client
	var defaultCWD string
	if strings.TrimSpace(selector) != "" {
		runner, defaultCWD, err = prepareRemoteChatRunner(ctx, &ChatConfig{Server: server, AuthToken: token, Runner: selector, HTTPClient: httpClient})
	} else {
		runner, err = chat.NewClient(server, token, "", chat.WithHTTPClient(httpClient))
	}
	if err != nil {
		return nil, err
	}
	follow, _ := cmd.Flags().GetBool("follow")
	if follow {
		if strings.TrimSpace(selector) == "" && request.CWD == "" {
			return nil, errors.New("--follow requires --runner or --cwd to choose which conversation history to search")
		}
		cwd := request.CWD
		if cwd == "" {
			cwd = defaultCWD
		}
		if strings.TrimSpace(selector) == "" {
			settings, err := runner.ChatSettingsBootstrap(ctx)
			if err != nil {
				return nil, err
			}
			if settings.DefaultRunnerID == "" || !settings.DefaultRunnerReady {
				return nil, errors.New("the default runner is unavailable; check 'kodelet runner list' and the server logs, or select another runner with --runner")
			}
			request.RunnerID = settings.DefaultRunnerID
		}
		target, err := runner.DiscoverWorkspace(ctx, chat.WorkspaceTarget{
			RunnerID: request.RunnerID, CWD: cwd, Profile: request.Profile,
			EnvironmentProfile: request.EnvironmentProfile, Options: request.Options.Restrictions(),
		})
		if err != nil {
			return nil, err
		}
		if target.CWD == "" {
			return nil, errors.New("the runner did not return a working directory; check the directory and runner logs")
		}
		request.CWD = target.CWD
		history, err := runner.ListConversationsInCWD(ctx, 1, target.CWD)
		if err != nil {
			return nil, err
		}
		if len(history) == 0 {
			return nil, errors.New("no conversation found for the selected runner or directory; omit --follow to start one")
		}
		request.ConversationID = history[0].ID
	}
	if request.ConversationID != "" {
		history, err := runner.LoadConversation(ctx, request.ConversationID)
		if err != nil {
			return nil, err
		}
		if history.RunnerID == "" {
			return nil, errors.New("this older conversation has no saved runner; use 'kodelet conversation move <conversation-id> <runner-id>[:<cwd>]' before continuing, or start a new conversation")
		}
		// Omitted CWD stays omitted: the server validates the stored affinity.
		request.RunnerID = history.RunnerID
	} else {
		var project projects.Project
		if cmd.Flags().Changed("project") {
			query, _ := cmd.Flags().GetString("project")
			if project, err = findProject(ctx, runner, query); err != nil {
				return nil, err
			}
			request.ProjectID = project.ID
		}
		// The server fills in omitted settings from a project that has a runner,
		// so the invoking directory must not take the place of its folder.
		if strings.TrimSpace(selector) == "" && project.RunnerID == "" {
			settings, err := runner.ChatSettingsBootstrap(ctx)
			if err != nil {
				return nil, err
			}
			if settings.DefaultRunnerID == "" || !settings.DefaultRunnerReady {
				return nil, errors.New("the default runner is unavailable; check 'kodelet runner list' and the server logs, or select another runner with --runner")
			}
			request.RunnerID = settings.DefaultRunnerID
			if request.CWD == "" {
				request.CWD, err = sameHostDefaultCWD(settings)
				if err != nil {
					return nil, err
				}
			}
		}
		request.ConversationID = convtypes.GenerateID()
	}
	request.TurnID = convtypes.GenerateID()
	return runner, nil
}

func sameHostDefaultCWD(settings chat.ControlPlaneChatSettings) (string, error) {
	if settings.DefaultRunnerID == "" || settings.DefaultRunnerHostID == "" {
		return "", nil
	}
	identity, err := localstate.LoadDefaultHostIdentity()
	if err != nil || identity.InstanceID != settings.DefaultRunnerHostID {
		// Missing/unreadable state is normal for a remote-only client. An HTTP
		// loopback address, including a forwarded port, proves nothing about CWD.
		return "", nil
	}
	cwd, err := os.Getwd()
	return cwd, errors.Wrap(err, "failed to determine the current working directory")
}

type remoteOneShotClient interface {
	Run(context.Context, chat.ChatRequest, chat.ChatEventSink) (string, error)
	StopConversationTurn(context.Context, string, string) error
}

func executeRemoteRun(ctx context.Context, runner remoteOneShotClient, request chat.ChatRequest, resultOnly bool, output, diagnostics io.Writer) error {
	sink := &remoteRunSink{output: output, diagnostics: diagnostics, resultOnly: resultOnly}
	return executeRemoteRunWithSink(ctx, runner, request, sink)
}

func executeRemoteRunWithSink(ctx context.Context, runner remoteOneShotClient, request chat.ChatRequest, sink *remoteRunSink) error {
	_, err := runner.Run(ctx, request, sink)
	if ctx.Err() != nil {
		// Detaching the stream does not cancel daemon-owned work. Use a fresh,
		// bounded request and the exact turn identity, including during admission.
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if stopErr := runner.StopConversationTurn(stopCtx, request.ConversationID, request.TurnID); stopErr != nil {
			return errors.Wrapf(ctx.Err(), "could not confirm cancellation; conversation %s may still be running: %v", request.ConversationID, stopErr)
		}
		return errors.Wrap(ctx.Err(), "the query was stopped")
	}
	if err != nil {
		return errors.Wrapf(err, "the query failed or the connection was interrupted; before sending it again, check 'kodelet conversation turn %s %s'", request.ConversationID, request.TurnID)
	}
	if sink.cancelled {
		return errors.Wrap(context.Canceled, "the query was canceled")
	}
	if sink.resultOnly {
		if sink.result == nil {
			return errors.New("no final result was returned; update the server before using --result-only")
		}
		_, err = fmt.Fprintln(sink.output, *sink.result)
		return err
	}
	if sink.usage != nil {
		if _, err := fmt.Fprintf(sink.diagnostics, "Usage: %d input tokens, %d output tokens\n", sink.usage.InputTokens, sink.usage.OutputTokens); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(sink.diagnostics, "Conversation: %s\n", request.ConversationID)
	return err
}

type remoteRunSink struct {
	output      io.Writer
	diagnostics io.Writer
	resultOnly  bool
	result      *string
	usage       *llmtypes.Usage
	cancelled   bool
	streamed    bool
}

func (s *remoteRunSink) Send(event chat.ChatEvent) error {
	switch event.Kind {
	case "result":
		s.result = event.Result
	case "usage":
		s.usage = event.Usage
	case "done":
		s.cancelled = event.Cancelled
	}
	if s.resultOnly {
		return nil
	}
	var err error
	switch event.Kind {
	case "resources-reloaded", "resource-reload-refused":
		if event.ResourceReloadID != "" {
			text, _ := event.Content.(string)
			if strings.TrimSpace(text) == "" {
				text = "Resources reloaded"
			}
			_, err = fmt.Fprintln(s.output, "\n"+strings.TrimSpace(text))
		}
	case "text-delta":
		s.streamed = true
		_, err = fmt.Fprint(s.output, event.Delta)
	case "text":
		if !s.streamed {
			if text, ok := event.Content.(string); ok {
				_, err = fmt.Fprintln(s.output, text)
			}
		}
	case "content-end":
		if s.streamed {
			_, err = fmt.Fprintln(s.output)
		}
		s.streamed = false
	case "tool-use":
		_, err = fmt.Fprintf(s.diagnostics, "Using tool: %s\n%s\n", event.ToolName, event.Input)
	case "tool-result":
		result := event.ToolOutput
		if event.ToolResult != nil {
			result = renderers.NewRendererRegistry().Render(*event.ToolResult)
		}
		_, err = fmt.Fprintln(s.diagnostics, result)
	}
	return err
}
