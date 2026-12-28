package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jingkaihe/kodelet/pkg/agentenv"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	runnerregistry "github.com/jingkaihe/kodelet/pkg/runner/registry"
	"github.com/jingkaihe/kodelet/pkg/telemetry/telemetrytest"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// wireLog records actual JSON-RPC frames in both directions, not just mocks of
// the tool API.
type wireLog struct {
	mu     sync.Mutex
	frames [][]byte
}

func (w *wireLog) relay(source, destination *websocket.Conn) {
	defer source.Close()
	defer destination.Close()
	for {
		kind, body, err := source.ReadMessage()
		if err != nil {
			return
		}
		w.mu.Lock()
		w.frames = append(w.frames, body)
		w.mu.Unlock()
		if err := destination.WriteMessage(kind, body); err != nil {
			return
		}
	}
}

func (w *wireLog) snapshot() [][]byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([][]byte(nil), w.frames...)
}

type scriptLoopback struct {
	*agentenv.ControlPlaneEnvironment
	registry *runnerregistry.Registry
	service  *Service
	peer     *protocol.Peer
	identity runnerregistry.UIRequestIdentity
	wire     *wireLog
}

func newScriptLoopback(t *testing.T) *scriptLoopback {
	t.Helper()
	workspace := t.TempDir()
	registry, err := runnerregistry.New(t.Context(), runnerregistry.Options{
		HeartbeatInterval: time.Hour, HeartbeatTimeout: 2 * time.Hour,
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, registry.Close()) })
	wire := &wireLog{}
	upgrader := websocket.Upgrader{Subprotocols: []string{protocol.Subprotocol}}
	dialer := websocket.Dialer{Subprotocols: []string{protocol.Subprotocol}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		if r.URL.Path == "/relay" {
			central, response, err := dialer.DialContext(r.Context(), "ws://"+r.Host+"/central", nil)
			if response != nil && response.Body != nil {
				_ = response.Body.Close()
			}
			if err != nil {
				_ = conn.Close()
				return
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				wire.relay(conn, central)
			}()
			wire.relay(central, conn)
			<-done
			return
		}
		session := runnerregistry.NewSession(registry, nil)
		peer, err := protocol.NewPeer(conn, protocol.PeerConfig{
			RequestPrefix: "central", Handler: session, Notifications: session,
		})
		if err != nil {
			_ = conn.Close()
			return
		}
		session.Attach(peer)
		if err := peer.Start(r.Context()); err != nil {
			_ = peer.Close()
			return
		}
		<-peer.Done()
		session.Detach(peer.Err())
	}))
	t.Cleanup(server.Close)
	runtime := extensions.EmptyRuntime()
	t.Cleanup(func() { require.NoError(t, runtime.Close()) })
	service := newRegisteredTestService(t, workspace, ServiceOptions{
		RuntimeProvider: staticRuntimeProvider{runtime: runtime},
		ConfigLoader: func(string) (llmtypes.Config, error) {
			return llmtypes.Config{CodeMode: "only", AllowedTools: []string{"code_execute", "file_read", "web_fetch", "bash"}}, nil
		},
	})
	conn, response, err := dialer.DialContext(t.Context(), "ws"+strings.TrimPrefix(server.URL, "http")+"/relay", nil)
	if response != nil && response.Body != nil {
		_ = response.Body.Close()
	}
	require.NoError(t, err)
	peer, err := protocol.NewPeer(conn, protocol.PeerConfig{
		RequestPrefix: "runner", Handler: service, Notifications: service,
	})
	require.NoError(t, err)
	service.Attach(peer)
	require.NoError(t, peer.Start(t.Context()))
	t.Cleanup(func() { require.NoError(t, peer.Close()) })
	var registration protocol.RegisterResult
	require.NoError(t, peer.Call(t.Context(), protocol.MethodRunnerRegister, protocol.RegisterParams{
		ProtocolVersions: []int{protocol.Version},
		Host:             protocol.Host{InstanceID: "code-host", Hostname: "runner", OS: "linux", Arch: "amd64"},
		Workspace:        protocol.Workspace{Path: workspace, Name: "code workspace"},
	}, &registration))
	require.NoError(t, service.SetRegistration(registration))
	require.NoError(t, peer.Notify(t.Context(), protocol.MethodRunnerHeartbeat, protocol.HeartbeatParams{
		RunnerID: registration.RunnerID, Generation: registration.Generation, State: protocol.RunnerStateIdle,
	}))
	require.Eventually(t, func() bool {
		runner, ok := registry.Runner(registration.RunnerID)
		return ok && runner.Status == runnerregistry.RunnerStatusIdle
	}, time.Second, time.Millisecond)
	environment := agentenv.NewControlPlaneEnvironment(
		agentenv.NewRemoteEnvironment(registry, registration.RunnerID, agentenv.WithRemoteRunIDGenerator(func() (string, error) { return "script-run", nil })),
		agentenv.ControlPlaneOptions{},
	)
	_, err = environment.Open(t.Context(), agentenv.RunSpec{ConversationID: "script-conversation"})
	require.NoError(t, err)
	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	return &scriptLoopback{
		ControlPlaneEnvironment: environment,
		registry:                registry,
		service:                 service,
		peer:                    peer,
		wire:                    wire,
		identity:                runnerregistry.UIRequestIdentity{RunnerID: runner.ID, Generation: runner.Generation, ConnectionID: runner.ConnectionID},
	}
}

// run executes one script that may call every offered tool.
func (l *scriptLoopback) run(ctx context.Context, t *testing.T, code string, updates agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
	return l.ExecuteTool(ctx, agentenv.ToolRequest{
		Name: "code_execute", ToolCallID: "parent", Input: string(mustJSON(t, map[string]string{"code": code})),
		CallableTools: new([]string{"bash", "file_read", "web_fetch"}),
	}, updates)
}

// messages returns the parameters of every request with one method.
func (l *scriptLoopback) messages(t *testing.T, method string) []json.RawMessage {
	t.Helper()
	var found []json.RawMessage
	for _, frame := range l.wire.snapshot() {
		var message protocol.Message
		require.NoError(t, json.Unmarshal(frame, &message))
		if message.Method == method {
			found = append(found, message.Params)
		}
	}
	return found
}

func TestScriptLoopbackShowsLiveBash(t *testing.T) {
	loop := newScriptLoopback(t)
	updates := make(chan tooltypes.CodeExecutionMetadata, 64)
	done := make(chan agentenv.ToolExecution, 1)
	go func() {
		result, err := loop.run(t.Context(), t, `
const reply = await tools.bash({
  command: "while [ ! -e start ]; do sleep 0.01; done; printf 'streamed output'; while [ ! -e finish ]; do sleep 0.01; done",
  description: "Wait quietly then print output", timeout: 10
});
if ("input" in reply || "result" in reply) throw new Error("UI details entered JavaScript");
return "selected";
`, func(update agentenv.ToolUpdate) {
			updates <- update.StructuredResult.Metadata.(tooltypes.CodeExecutionMetadata)
		})
		assert.NoError(t, err)
		done <- result
	}()
	waitFor := func(output string) tooltypes.CodeExecutionCall {
		t.Helper()
		timeout := time.After(5 * time.Second)
		for {
			select {
			case meta := <-updates:
				if len(meta.Calls) == 1 && meta.Calls[0].Result != nil && meta.Calls[0].Result.Metadata.(tooltypes.BashMetadata).Output == output {
					return meta.Calls[0]
				}
			case <-timeout:
				t.Fatalf("the script did not show %q", output)
			}
		}
	}
	workspace := loop.Manifest().WorkingDirectory
	silent := waitFor("")
	assert.Contains(t, string(silent.Input), "Wait quietly then print output", "a silent command still shows what it runs")
	assert.Equal(t, "running", silent.Status)
	require.NoError(t, os.WriteFile(filepath.Join(workspace, "start"), nil, 0o600))
	waitFor("streamed output")
	require.NoError(t, os.WriteFile(filepath.Join(workspace, "finish"), nil, 0o600))
	select {
	case result := <-done:
		assert.Contains(t, result.Result.AssistantFacing(), "selected")
		assert.NotContains(t, result.Result.AssistantFacing(), "streamed output")
	case <-time.After(5 * time.Second):
		t.Fatal("the script did not finish")
	}
}

func TestScriptLoopbackUsesCentralServices(t *testing.T) {
	collectMetrics := telemetrytest.NewMetricsRecorder(t)
	loop := newScriptLoopback(t)
	const secret = "visible-to-user-not-model"
	filePath := filepath.Join(loop.Manifest().WorkingDirectory, "private.txt")
	require.NoError(t, os.WriteFile(filePath, []byte(secret), 0o600))
	page := newScriptTestPage(t)
	ctx := tooltypes.ContextWithModelHelper(t.Context(), func(_ context.Context, request tooltypes.ModelHelperRequest) (string, error) {
		assert.Contains(t, request.Content, "document for extraction")
		return "extracted selection", nil
	})
	webInput := string(mustJSON(t, map[string]string{"url": page, "prompt": "extract"}))
	direct, err := loop.ExecuteTool(ctx, agentenv.ToolRequest{Name: "web_fetch", ToolCallID: "direct", Input: webInput}, nil)
	require.NoError(t, err)
	assert.Contains(t, direct.Result.AssistantFacing(), "extracted selection")

	result, err := loop.run(ctx, t, `
const [description, file, web] = await Promise.all([
  catalog.describe("file_read"),
  tools.file_read(`+string(mustJSON(t, map[string]string{"file_path": filePath}))+`),
  tools.web_fetch(`+webInput+`)
]);
return [description.inputSchema.type, file.data.lines.length, web.text.includes("extracted selection")];`, nil)
	require.NoError(t, err)
	metadata := result.StructuredResult.Metadata.(tooltypes.CodeExecutionMetadata)
	require.Len(t, metadata.Items, 1, result.Result.GetError())
	assert.JSONEq(t, `["object",1,true]`, string(metadata.Items[0].Value))
	assert.NotContains(t, result.Result.AssistantFacing(), secret)
	assert.Contains(t, string(mustJSON(t, metadata)), secret, "the UI still shows what the script read")
	assert.Len(t, loop.messages(t, protocol.MethodToolExecute), 3, "each call takes one request")
	assert.Len(t, loop.messages(t, runnerpayload.MethodModelHelperExecute), 2)

	counts := map[bool]map[string]int64{false: {}, true: {}}
	for _, point := range collectMetrics()["kodelet.tool.executions"].Data.(metricdata.Sum[int64]).DataPoints {
		name, _ := point.Attributes.Value("gen_ai.tool.name")
		nested, _ := point.Attributes.Value("kodelet.tool.nested")
		counts[nested.AsBool()][name.AsString()] += point.Value
	}
	assert.Equal(t, map[string]int64{"web_fetch": 1, "code_execute": 1}, counts[false])
	assert.Equal(t, map[string]int64{"file_read": 1, "web_fetch": 1}, counts[true])
	for _, call := range metadata.Calls {
		_, _, err := loop.registry.ArtifactToolContext(loop.identity, "script-run", call.CallID)
		require.Error(t, err, "a finished call has no authority left")
	}
}

func TestScriptLoopbackCancellation(t *testing.T) {
	for _, mode := range []string{"script", "run", "disconnect", "close"} {
		t.Run(mode, func(t *testing.T) {
			loop := newScriptLoopback(t)
			started, stopped := make(chan struct{}), make(chan struct{})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx = tooltypes.ContextWithModelHelper(ctx, func(ctx context.Context, _ tooltypes.ModelHelperRequest) (string, error) {
				close(started)
				defer close(stopped)
				<-ctx.Done()
				return "", ctx.Err()
			})
			loop.service.mu.Lock()
			run := loop.service.runs["script-run"]
			loop.service.mu.Unlock()
			wait := func(signal <-chan struct{}) {
				t.Helper()
				select {
				case <-signal:
				case <-time.After(5 * time.Second):
					t.Fatal("the script's call did not start or stop")
				}
			}
			finished, drained := make(chan struct{}), make(chan struct{})
			code := "return await tools.web_fetch(" + string(mustJSON(t, map[string]string{"url": newScriptTestPage(t), "prompt": "extract"})) + ")"
			go func() {
				defer close(finished)
				_, _ = loop.run(ctx, t, code, nil)
			}()
			wait(started)
			switch mode {
			case "script":
				cancel()
			case "run":
				require.NoError(t, loop.registry.CancelRun(t.Context(), "script-run", "cancel test"))
			case "disconnect":
				require.NoError(t, loop.peer.Close())
			case "close":
				require.NoError(t, loop.registry.CloseRun(t.Context(), "script-run", runnerregistry.RunStatusCanceled, nil))
			}
			wait(finished)
			wait(stopped)
			go func() { run.ops.Wait(); close(drained) }()
			wait(drained)
		})
	}
}

func newScriptTestPage(t *testing.T) string {
	t.Helper()
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<p>document for extraction</p>"))
	}))
	t.Cleanup(page.Close)
	return page.URL
}
