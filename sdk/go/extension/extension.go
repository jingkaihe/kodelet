package extension

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jingkaihe/kodelet/sdk/go/internal/jsonrpc"
)

// Metadata names an extension. An empty Name defaults to the extension ID
// assigned by Kodelet.
type Metadata struct {
	Name    string
	Version string
	// Host is where Kodelet runs the extension; empty means HostRunner.
	Host Host
}

// Host is the side of Kodelet that runs an extension.
type Host string

const (
	// HostRunner extensions run beside a workspace and may register anything.
	HostRunner Host = "runner"
	// HostDaemon extensions run once in the Kodelet server, for every
	// conversation, if they are installed there. They can
	// register only tools, and cannot assume that a conversation's files are on
	// the same machine.
	HostDaemon Host = "daemon"
)

// ConfiguredHost reads the user's choice of host from an extension's setting
// "host", for extensions that work on either. Declare the result with
// SetMetadata in an OnInitialize handler.
func ConfiguredHost(config map[string]any, fallback Host) (Host, error) {
	value := config["host"]
	if value == nil {
		return fallback, nil
	}
	name, _ := value.(string)
	if host := Host(name); host == HostRunner || host == HostDaemon {
		return host, nil
	}
	return "", fmt.Errorf("config.host must be %s or %s", HostDaemon, HostRunner)
}

// Extension holds an extension's registrations. It is safe to serve one
// Extension from multiple runtimes, for example across inline SDK sessions;
// state captured by handlers is shared by all of them.
type Extension struct {
	mu              sync.RWMutex
	metadata        Metadata
	profiles        []ProfileDeclaration
	panelTemplates  []PanelTemplate
	tools           []*registeredTool
	toolCards       []ToolCard
	commands        []*registeredCommand
	composerButtons []ComposerButton
	shortcuts       []*registeredShortcut
	handlers        []*registeredHandler
	toolByName      map[string]*registeredTool
	commandByName   map[string]*registeredCommand

	initHooks []func(context.Context, InitializeParams) error
	initOnce  sync.Once
	initErr   error
}

type registeredTool struct {
	declaration ToolDeclaration
	schema      *inputSchema
	execute     func(context.Context, json.RawMessage, *ToolContext) (ToolResult, error)
}

type registeredCommand struct {
	declaration CommandDeclaration
	execute     func(context.Context, json.RawMessage, *CommandContext) (CommandResult, error)
}

type registeredShortcut struct {
	key      string
	shortcut Shortcut
}

type registeredHandler struct {
	event    string
	priority int
	timeout  *float64
	order    int
	invoke   func(context.Context, map[string]any, *EventContext) (EventResult, error)
}

// New creates an extension.
func New(metadata Metadata) *Extension {
	return &Extension{metadata: metadata, commandByName: make(map[string]*registeredCommand)}
}

// SetMetadata replaces the non-empty metadata fields.
func (e *Extension) SetMetadata(metadata Metadata) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if metadata.Name != "" {
		e.metadata.Name = metadata.Name
	}
	if metadata.Version != "" {
		e.metadata.Version = metadata.Version
	}
	if metadata.Host != "" {
		e.metadata.Host = metadata.Host
	}
}

// ToolHandler executes a tool with validated, decoded input.
type ToolHandler[In any] func(ctx context.Context, input In, tc *ToolContext) (ToolResult, error)

// Tool describes a model-callable tool whose input decodes into In.
type Tool[In any] struct {
	Name        string
	Description string
	// InputSchema optionally replaces the schema inferred from In. A raw schema
	// is advertised unchanged and input is decoded into In without validation.
	InputSchema map[string]any
	// OutputSchema optionally describes StructuredContent, not presentation data.
	OutputSchema map[string]any
	// Group is the catalog group; the host defaults it to the extension.
	Group string
	// Short is a one-line summary for compact code-mode listings.
	Short string
	// Timeout overrides the host timeout; NoTimeout disables it.
	Timeout time.Duration
	Execute ToolHandler[In]
}

// RegisterTool registers a tool. Without an explicit InputSchema, the schema is
// inferred from In; map[string]any, json.RawMessage, and any accept any object.
// It panics if the registration is invalid or the name is already registered.
func RegisterTool[In any](e *Extension, tool Tool[In]) {
	if tool.Name == "" {
		panic("extension: tool name is required")
	}
	if tool.Execute == nil {
		panic(fmt.Sprintf("extension: tool %q has no Execute handler", tool.Name))
	}
	var schema *inputSchema
	inputType := reflect.TypeFor[In]()
	switch {
	case tool.InputSchema != nil:
		schema = &inputSchema{document: mustCloneMap(tool.InputSchema)}
	case isRawInputType(inputType):
		schema = &inputSchema{document: map[string]any{"type": "object", "additionalProperties": true}}
	default:
		inferred, err := inferInputSchema(inputType)
		if err != nil {
			panic(fmt.Sprintf("extension: tool %q input schema: %v", tool.Name, err))
		}
		schema = inferred
	}
	handler := tool.Execute
	registered := &registeredTool{
		declaration: ToolDeclaration{
			Name:         tool.Name,
			Description:  tool.Description,
			OutputSchema: mustCloneMap(tool.OutputSchema),
			Group:        tool.Group,
			Short:        tool.Short,
			TimeoutInSec: timeoutSeconds(tool.Timeout),
		},
		schema: schema,
		execute: func(ctx context.Context, raw json.RawMessage, tc *ToolContext) (ToolResult, error) {
			if err := schema.validate(raw); err != nil {
				return ToolResult{}, fmt.Errorf("invalid input for tool %s: %w", tool.Name, err)
			}
			input, err := decodeInput[In](raw)
			if err != nil {
				return ToolResult{}, fmt.Errorf("invalid input for tool %s: %w", tool.Name, err)
			}
			return handler(ctx, input, tc)
		},
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.toolByName[tool.Name] != nil {
		panic("extension: duplicate tool registration: " + tool.Name)
	}
	if e.toolByName == nil {
		e.toolByName = make(map[string]*registeredTool)
	}
	e.toolByName[tool.Name] = registered
	e.tools = append(e.tools, registered)
}

// RegisterToolCard registers a card for an existing tool. It panics if the
// card is invalid, the tool is unknown, or it already has a card.
func (e *Extension) RegisterToolCard(card ToolCard) {
	if strings.TrimSpace(card.Tool) == "" {
		panic("extension: tool card needs a tool name")
	}
	if len(card.HTML) > 64*1024 || !utf8.ValidString(card.HTML) || strings.TrimSpace(card.HTML) == "" {
		panic("extension: tool card HTML must be nonempty UTF-8 and at most 64 KiB")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.toolByName[card.Tool] == nil {
		panic("extension: tool card requires a tool registered by this extension: " + card.Tool)
	}
	if slices.ContainsFunc(e.toolCards, func(existing ToolCard) bool { return existing.Tool == card.Tool }) {
		panic("extension: duplicate tool card: " + card.Tool)
	}
	e.toolCards = append(e.toolCards, card)
}

// CommandKind distinguishes ordinary commands from dynamic recipes.
type CommandKind string

// Command kinds.
const (
	CommandKindCommand CommandKind = "command"
	CommandKindRecipe  CommandKind = "recipe"
)

// CommandHandler executes a command. A zero CommandResult passes the prompt on.
type CommandHandler[In any] func(ctx context.Context, input In, cc *CommandContext) (CommandResult, error)

// Command describes a slash command whose structured input decodes into In.
type Command[In any] struct {
	Name        string
	Aliases     []string
	Description string
	Kind        CommandKind
	// Timeout overrides the host timeout; NoTimeout disables it.
	Timeout time.Duration
	Execute CommandHandler[In]
}

// RegisterCommand registers a command. For struct inputs, a schema is inferred
// and input that fails validation passes the prompt to the next route. Use
// map[string]any to receive the raw input without advertising a schema.
// It panics if the registration is invalid or any name is already registered.
func RegisterCommand[In any](e *Extension, command Command[In]) {
	primary := normalizeCommandName(command.Name)
	if primary == "" {
		panic("extension: command name is required")
	}
	if command.Execute == nil {
		panic(fmt.Sprintf("extension: command %q has no Execute handler", command.Name))
	}
	names := []string{primary}
	for _, alias := range command.Aliases {
		if name := normalizeCommandName(alias); name != "" && name != primary {
			if slices.Contains(names, name) {
				panic("extension: duplicate command registration: " + command.Name)
			}
			names = append(names, name)
		}
	}
	var schema *inputSchema
	inputType := reflect.TypeFor[In]()
	if !isRawInputType(inputType) {
		inferred, err := inferInputSchema(inputType)
		if err != nil {
			panic(fmt.Sprintf("extension: command %q input schema: %v", command.Name, err))
		}
		schema = inferred
	}
	handler := command.Execute
	registered := &registeredCommand{
		declaration: CommandDeclaration{
			Name:         command.Name,
			Aliases:      slices.Clone(command.Aliases),
			Description:  command.Description,
			Kind:         command.Kind,
			TimeoutInSec: timeoutSeconds(command.Timeout),
		},
		execute: func(ctx context.Context, raw json.RawMessage, cc *CommandContext) (CommandResult, error) {
			if !jsonrpc.HasValue(raw) {
				raw = json.RawMessage("{}")
			}
			if err := schema.validate(raw); err != nil {
				return Pass(), nil
			}
			input, err := decodeInput[In](raw)
			if err != nil {
				return Pass(), nil
			}
			return handler(ctx, input, cc)
		},
	}
	if schema != nil {
		registered.declaration.InputSchema = schema.document
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, name := range names {
		if e.commandByName[name] != nil {
			panic("extension: duplicate command registration: " + name)
		}
	}
	for _, name := range names {
		e.commandByName[name] = registered
	}
	e.commands = append(e.commands, registered)
}

func validDisplayText(text string, limit int) bool {
	return strings.TrimSpace(text) != "" && utf8.ValidString(text) && utf8.RuneCountInString(text) <= limit
}

// RegisterComposerButton registers a button for an existing primary command.
// It panics if the button is invalid, the command is unknown or an alias, or
// the command already has a button.
func (e *Extension) RegisterComposerButton(button ComposerButton) {
	if button.Command == "" || strings.Contains(button.Command, "/") || strings.ContainsFunc(button.Command, unicode.IsSpace) {
		panic("extension: composer button needs a command name without / or arguments")
	}
	if button.Command == "rename" || button.Command == "reload" {
		panic("extension: composer button cannot target a built-in command: " + button.Command)
	}
	if !validDisplayText(button.Title, 40) {
		panic("extension: composer button title must be 1–40 characters")
	}
	switch button.Icon {
	case "", "check", "play", "sparkles", "search", "terminal", "wand":
	default:
		panic("extension: unsupported composer button icon: " + button.Icon)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	command := e.commandByName[button.Command]
	if command == nil || normalizeCommandName(command.declaration.Name) != button.Command {
		panic("extension: composer button requires a primary command registered by this extension: " + button.Command)
	}
	if slices.ContainsFunc(e.composerButtons, func(existing ComposerButton) bool { return existing.Command == button.Command }) {
		panic("extension: duplicate composer button: " + button.Command)
	}
	e.composerButtons = append(e.composerButtons, button)
}

// ShortcutHandler runs a native TUI shortcut. Return Submit to send a message,
// or the zero ShortcutResult for no follow-up.
type ShortcutHandler func(ctx context.Context, sc *ShortcutContext) (ShortcutResult, error)

// Shortcut describes a native TUI shortcut.
type Shortcut struct {
	Description string
	Handler     ShortcutHandler
}

// RegisterShortcut registers a shortcut such as "ctrl+g", "alt+1",
// "ctrl+alt+k", or "f5". It panics if the key is unsupported or duplicated.
func (e *Extension) RegisterShortcut(key string, shortcut Shortcut) {
	normalized, err := normalizeShortcutKey(key)
	if err != nil {
		panic("extension: " + err.Error())
	}
	if shortcut.Handler == nil {
		panic(fmt.Sprintf("extension: shortcut %q has no handler", normalized))
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if slices.ContainsFunc(e.shortcuts, func(existing *registeredShortcut) bool { return existing.key == normalized }) {
		panic("extension: duplicate shortcut registration: " + normalized)
	}
	e.shortcuts = append(e.shortcuts, &registeredShortcut{key: normalized, shortcut: shortcut})
}

// ProfileRegistration declares a self-contained model profile. Settings holds
// additional native snake_case configuration such as max_tokens,
// reasoning_effort, or an openai/anthropic block. Registration grants no
// credentials; the daemon resolves and authorizes profiles.
type ProfileRegistration struct {
	Name     string
	Provider string
	Model    string
	// Hidden hides the profile from ordinary pickers; it is not access control.
	Hidden   bool
	Settings map[string]any
}

var profileNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// RegisterProfile registers a profile and returns its name for use in
// agent.SessionOptions.Profile. Hosts must advertise remote profile support.
// It panics if the registration is invalid or duplicated.
func (e *Extension) RegisterProfile(profile ProfileRegistration) string {
	options, err := profileOptions(profile)
	if err != nil {
		panic("extension: " + err.Error())
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if slices.ContainsFunc(e.profiles, func(existing ProfileDeclaration) bool { return existing.Name == profile.Name }) {
		panic("extension: duplicate profile registration: " + profile.Name)
	}
	e.profiles = append(e.profiles, ProfileDeclaration{Name: profile.Name, Options: options, Hidden: profile.Hidden})
	return profile.Name
}

func profileOptions(profile ProfileRegistration) (map[string]any, error) {
	if !profileNamePattern.MatchString(profile.Name) {
		return nil, errors.New("profile names must be ASCII slugs matching [A-Za-z0-9][A-Za-z0-9._-]* (1-128 characters)")
	}
	if profile.Provider != "openai" && profile.Provider != "anthropic" && profile.Provider != "google" {
		return nil, fmt.Errorf("profile %s provider must be openai, anthropic or google", profile.Name)
	}
	if strings.TrimSpace(profile.Model) == "" || strings.ContainsRune(profile.Model, 0) {
		return nil, fmt.Errorf("profile %s model must be nonempty and contain no NUL", profile.Name)
	}
	options, err := cloneJSON(profile.Settings)
	if err != nil {
		return nil, fmt.Errorf("profile %s settings must be JSON: %w", profile.Name, err)
	}
	if options == nil {
		options = map[string]any{}
	}
	for _, reserved := range []string{"name", "hidden", "provider", "model"} {
		if _, exists := options[reserved]; exists {
			return nil, fmt.Errorf("profile %s settings must not set %q; use the ProfileRegistration field", profile.Name, reserved)
		}
	}
	options["provider"] = profile.Provider
	options["model"] = profile.Model
	return options, nil
}

var panelNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// RegisterPanelTemplate offers a panel for projects to copy. It panics if the
// template is invalid or duplicated.
func (e *Extension) RegisterPanelTemplate(template PanelTemplate) {
	switch {
	case !panelNamePattern.MatchString(template.Name):
		panic(fmt.Sprintf("extension: panel template name %q must have up to 63 lowercase letters, numbers and dashes", template.Name))
	case strings.TrimSpace(template.Title) == "" || strings.TrimSpace(template.HTML) == "":
		panic(fmt.Sprintf("extension: panel template %q needs a Title and HTML", template.Name))
	}
	for _, collection := range template.Collections {
		if collection.Name == "" || collection.Description == "" || len(collection.Schema) == 0 {
			panic(fmt.Sprintf("extension: panel template %q collections need a Name, Description and Schema", template.Name))
		}
	}
	if sidebar := template.Sidebar; sidebar != nil {
		switch {
		case !validDisplayText(sidebar.Title, 60):
			panic("extension: panel sidebar title must be 1–60 characters")
		case !panelNamePattern.MatchString(sidebar.Collection):
			panic("extension: invalid panel sidebar collection: " + sidebar.Collection)
		case !validDisplayText(sidebar.Label, 80):
			panic("extension: panel sidebar label must be 1–80 characters")
		}
	}
	copied, err := cloneJSON(template)
	if err != nil {
		panic(fmt.Sprintf("extension: panel template %q must be JSON: %v", template.Name, err))
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if slices.ContainsFunc(e.panelTemplates, func(existing PanelTemplate) bool { return existing.Name == template.Name }) {
		panic("extension: duplicate panel template: " + template.Name)
	}
	e.panelTemplates = append(e.panelTemplates, copied)
}

// OnInitialize runs fn once, at the first initialization and before
// registrations are declared, so fn can register from params.Extension.Config.
// An error or panic fails every initialization.
func (e *Extension) OnInitialize(fn func(ctx context.Context, params InitializeParams) error) {
	if fn == nil {
		panic("extension: OnInitialize requires a function")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.initHooks = append(e.initHooks, fn)
}

func (e *Extension) runInitHooks(ctx context.Context, params InitializeParams) error {
	e.initOnce.Do(func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				e.initErr = fmt.Errorf("extension: initialize hook panicked: %v", recovered)
			}
		}()
		e.mu.RLock()
		hooks := slices.Clone(e.initHooks)
		e.mu.RUnlock()
		for _, hook := range hooks {
			if err := hook(ctx, params); err != nil {
				e.initErr = err
				return
			}
		}
	})
	return e.initErr
}

func (e *Extension) initialize(ctx context.Context, params InitializeParams) (InitializeResult, error) {
	if err := e.runInitHooks(ctx, params); err != nil {
		return InitializeResult{}, err
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if len(e.profiles) > 0 && !capabilityTrue(params.Capabilities, "profiles", "remote") {
		return InitializeResult{}, errors.New("remote extension profiles are not supported by this host; update the Kodelet daemon and runner (capabilities.profiles.remote is required)")
	}
	name := e.metadata.Name
	if name == "" {
		name = params.Extension.ID
	}
	result := InitializeResult{
		Name:            name,
		Version:         e.metadata.Version,
		Host:            e.metadata.Host,
		Tools:           make([]ToolDeclaration, 0, len(e.tools)),
		Commands:        make([]CommandDeclaration, 0, len(e.commands)),
		Shortcuts:       make([]ShortcutDeclaration, 0, len(e.shortcuts)),
		Subscriptions:   e.subscriptions(),
		PanelTemplates:  slices.Clone(e.panelTemplates),
		ToolCards:       slices.Clone(e.toolCards),
		ComposerButtons: slices.Clone(e.composerButtons),
	}
	for _, profile := range e.profiles {
		profile.Options = mustCloneMap(profile.Options)
		result.Profiles = append(result.Profiles, profile)
	}
	for _, tool := range e.tools {
		declaration := tool.declaration
		declaration.InputSchema = mustCloneMap(tool.schema.document)
		declaration.OutputSchema = mustCloneMap(declaration.OutputSchema)
		result.Tools = append(result.Tools, declaration)
	}
	for _, command := range e.commands {
		declaration := command.declaration
		declaration.InputSchema = mustCloneMap(declaration.InputSchema)
		result.Commands = append(result.Commands, declaration)
	}
	for _, shortcut := range e.shortcuts {
		result.Shortcuts = append(result.Shortcuts, ShortcutDeclaration{Key: shortcut.key, Description: shortcut.shortcut.Description})
	}
	return result, nil
}

func (e *Extension) subscriptions() []SubscriptionDeclaration {
	subscriptions := make([]SubscriptionDeclaration, 0)
	index := make(map[string]int)
	for _, handler := range e.handlers {
		position, exists := index[handler.event]
		if !exists {
			index[handler.event] = len(subscriptions)
			subscriptions = append(subscriptions, SubscriptionDeclaration{Event: handler.event, Priority: handler.priority, TimeoutInSec: handler.timeout})
			continue
		}
		existing := &subscriptions[position]
		existing.Priority = max(existing.Priority, handler.priority)
		existing.TimeoutInSec = mergeTimeout(existing.TimeoutInSec, handler.timeout)
	}
	return subscriptions
}

func (e *Extension) executeTool(ctx context.Context, env *callEnv, params executeToolParams) (ToolResult, error) {
	e.mu.RLock()
	tool := e.toolByName[params.Name]
	e.mu.RUnlock()
	if tool == nil {
		return ToolResult{}, fmt.Errorf("unknown extension tool: %s", params.Name)
	}
	return tool.execute(ctx, params.Input, &ToolContext{CallContext: env.callContext(params.Context)})
}

func (e *Extension) executeCommand(ctx context.Context, env *callEnv, params executeCommandParams) (CommandResult, error) {
	e.mu.RLock()
	command := e.commandByName[normalizeCommandName(params.Name)]
	e.mu.RUnlock()
	if command == nil {
		return CommandResult{}, fmt.Errorf("unknown extension command: %s", params.Name)
	}
	result, err := command.execute(ctx, params.Input, &CommandContext{CallContext: env.callContext(params.Context), Invocation: params.Invocation})
	if err != nil {
		return CommandResult{}, err
	}
	if result.Action == "" {
		result.Action = ActionPass
	}
	return result, nil
}

// executeShortcut runs a shortcut; a zero result means no follow-up.
func (e *Extension) executeShortcut(ctx context.Context, env *callEnv, params executeShortcutParams) (ShortcutResult, error) {
	key, err := normalizeShortcutKey(params.Key)
	if err != nil {
		return ShortcutResult{}, err
	}
	e.mu.RLock()
	index := slices.IndexFunc(e.shortcuts, func(shortcut *registeredShortcut) bool { return shortcut.key == key })
	var shortcut *registeredShortcut
	if index >= 0 {
		shortcut = e.shortcuts[index]
	}
	e.mu.RUnlock()
	if shortcut == nil {
		return ShortcutResult{}, fmt.Errorf("unknown extension shortcut: %s", key)
	}
	result, err := shortcut.shortcut.Handler(ctx, &ShortcutContext{CallContext: env.callContext(params.Context)})
	if err != nil {
		return ShortcutResult{}, err
	}
	if result.Action != "" && !capabilityTrue(env.capabilities(), "shortcuts", "submit") {
		return ShortcutResult{}, errors.New("shortcut submit results are not supported by this host")
	}
	return result, nil
}

func (e *Extension) handleEvent(ctx context.Context, env *callEnv, params handleEventParams) (*EventResult, error) {
	e.mu.RLock()
	handlers := make([]*registeredHandler, 0, len(e.handlers))
	for _, handler := range e.handlers {
		if handler.event == params.Event {
			handlers = append(handlers, handler)
		}
	}
	e.mu.RUnlock()
	slices.SortStableFunc(handlers, func(a, b *registeredHandler) int {
		if a.priority != b.priority {
			return b.priority - a.priority
		}
		return a.order - b.order
	})

	payload := map[string]any{}
	if jsonrpc.HasValue(params.Payload) {
		if err := unmarshalPreservingNumbers(params.Payload, &payload); err != nil {
			return nil, fmt.Errorf("invalid payload for event %s: %w", params.Event, err)
		}
		if payload == nil {
			payload = map[string]any{}
		}
	}
	payload["id"] = params.ID
	payload["event"] = params.Event
	ec := &EventContext{CallContext: env.callContext(params.Context)}
	aggregate := &EventResult{}
	for _, handler := range handlers {
		result, err := handler.invoke(ctx, payload, ec)
		if err != nil {
			return nil, err
		}
		if result.Input != nil {
			input, err := toJSONValue(result.Input)
			if err != nil {
				return nil, fmt.Errorf("invalid input result for event %s: %w", params.Event, err)
			}
			aggregate.Input = input
			setNestedToolField(payload, "input", input)
		}
		if result.Output != nil {
			output, err := toJSONValue(result.Output)
			if err != nil {
				return nil, fmt.Errorf("invalid output result for event %s: %w", params.Event, err)
			}
			if record, ok := output.(map[string]any); ok && (params.Event == EventToolResult.name || params.Event == EventToolUpdate.name) {
				// A redactor may replace display output while copying the original
				// result. Clear its machine copy before subsequent hooks run.
				copied := make(map[string]any, len(record))
				for key, value := range record {
					if key != "data" {
						copied[key] = value
					}
				}
				output = copied
			}
			aggregate.Output = output
			setNestedToolField(payload, "output", output)
		}
		if result.Message != nil {
			aggregate.Message = result.Message
		}
		if result.SystemPrompt != nil {
			aggregate.SystemPrompt = result.SystemPrompt
		}
		if result.Tools != nil {
			aggregate.Tools = &ToolListPatch{
				Disable: append(slices.Clone(toolPatchField(aggregate.Tools, true)), result.Tools.Disable...),
				Enable:  append(slices.Clone(toolPatchField(aggregate.Tools, false)), result.Tools.Enable...),
			}
		}
		if result.FollowUpMessages != nil {
			aggregate.FollowUpMessages = append(aggregate.FollowUpMessages, result.FollowUpMessages...)
		}
		aggregate.FollowUps = append(aggregate.FollowUps, result.FollowUps...)
		if result.Resources != nil {
			aggregate.Resources = result.Resources
		}
		if result.Block != nil {
			aggregate.Block = result.Block
			return aggregate, nil
		}
	}
	return aggregate, nil
}

func toolPatchField(patch *ToolListPatch, disable bool) []string {
	if patch == nil {
		return nil
	}
	if disable {
		return patch.Disable
	}
	return patch.Enable
}

func setNestedToolField(payload map[string]any, field string, value any) {
	if tool, ok := payload["tool"].(map[string]any); ok {
		tool[field] = value
	}
}

func toJSONValue(value any) (any, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var decoded any
	err = unmarshalPreservingNumbers(data, &decoded)
	return decoded, err
}

// unmarshalPreservingNumbers decodes like json.Unmarshal but keeps numbers as
// json.Number, so integers above 2^53 survive a round trip through any.
func unmarshalPreservingNumbers(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("invalid data after the top-level JSON value")
	}
	return nil
}

func normalizeCommandName(name string) string {
	return strings.TrimLeft(strings.TrimSpace(name), "/")
}
