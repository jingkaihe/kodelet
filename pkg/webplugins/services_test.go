package webplugins

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/pluginrpc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

type helperRequest struct {
	Version string          `json:"jsonrpc"`
	ID      string          `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type helperReply struct {
	PID     int
	Count   int
	Name    string
	Dir     string
	Args    []string
	Request helperRequest
}

const runServiceHelper = "-test.run=^TestServiceHelper$"

// Run the test binary as the plugin so tests need neither a shell nor Node.
func TestServiceHelper(t *testing.T) {
	if len(os.Args) < 4 || os.Args[1] != runServiceHelper || os.Args[2] != "--" {
		return
	}
	dir := os.Getenv("KODELET_PLUGIN_DATA_DIR")
	if os.Args[3] == "descendant" {
		// The lock, unlike a PID check, also works if init is slow to reap
		// orphaned zombies. Inherit the RPC pipes to exercise group cleanup.
		f, err := os.Create(filepath.Join(dir, "lock"))
		require.NoError(t, err)
		defer f.Close()
		require.NoError(t, unix.Flock(int(f.Fd()), unix.LOCK_EX))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "ready"), nil, 0o600))
		time.Sleep(30 * time.Second)
		return
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(nil, maxServiceMessage+1)
	out := json.NewEncoder(os.Stdout)
	for n := 1; scanner.Scan(); n++ {
		var req helperRequest
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &req))
		result := helperReply{
			PID: os.Getpid(), Count: n, Name: os.Getenv("KODELET_PLUGIN_NAME"),
			Dir: dir, Args: os.Args[4:], Request: req,
		}
		reply := map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}
		switch req.Method {
		case "read", "early", "flood":
			send := func(i int) {
				fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","id":"%s:%d","method":"rpc.runner.call","params":{"method":"files.read","input":%d}}`+"\n", req.ID, i, i)
			}
			send(1)
			if req.Method == "early" {
				break
			}
			if req.Method == "flood" {
				for i := 2; i <= pluginrpc.RunnerConcurrency+1; i++ {
					send(i)
				}
				break
			}
			require.JSONEq(t, `{"context":{"userId":"alice","roles":["terminal"],"plugin":"worker","runner":true,"runnerConcurrency":4},"input":{}}`, string(req.Params))
			// Keep the first call pending until all later requests are sent.
			for i := 2; i < 40; i++ {
				send(i)
				require.True(t, scanner.Scan())
				require.JSONEq(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":"%s:%d","result":%d}`, req.ID, i, i), scanner.Text())
			}
			send(40)
			last := map[string]string{req.ID + ":1": "[9007199254740993,null]", req.ID + ":40": "40"}
			for range 2 {
				require.True(t, scanner.Scan())
				var response struct {
					ID     string
					Result json.RawMessage
				}
				require.NoError(t, json.Unmarshal(scanner.Bytes(), &response))
				require.Equal(t, last[response.ID], string(response.Result))
				delete(last, response.ID)
			}
			require.Empty(t, last)
			reply["result"] = true
		case "conflict":
			delete(reply, "result")
			reply["error"] = RPCError{Code: -32009, Message: "changed"}
		case "wrongID":
			reply["id"] = "other"
		case "unterminated":
			fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","id":%q,"result":null}`, req.ID)
			os.Exit(0)
		case "crash":
			f, err := os.OpenFile(filepath.Join(dir, "attempts"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
			require.NoError(t, err)
			_, err = f.WriteString("x")
			require.NoError(t, err)
			require.NoError(t, f.Close())
			os.Exit(1)
		case "oversize":
			_, _ = io.WriteString(os.Stdout, strings.Repeat("x", maxServiceMessage+1))
			time.Sleep(30 * time.Second) // no newline
		case "block":
			child := exec.Command(os.Args[0], runServiceHelper, "--", "descendant")
			child.Stdin, child.Stdout = os.Stdin, os.Stdout
			require.NoError(t, child.Run())
		}
		require.NoError(t, out.Encode(reply))
		switch req.Method {
		case "stall":
			time.Sleep(30 * time.Second) // never read the next request
		case "exit":
			os.Exit(0)
		}
	}
	os.Exit(0)
}

func helperUpload(t *testing.T, name string) InstallRequest {
	t.Helper()
	command, err := os.Executable()
	require.NoError(t, err)
	request := testUpload(name, "// browser")
	request.TrustService = true
	request.Manifest.Service = &ServiceConfig{
		Transport: "stdio", Command: command,
		Args: []string{runServiceHelper, "--", "service", "$HOME ; *", "arg=server.mjs"},
	}
	return request
}

func installTestService(t *testing.T, upload InstallRequest) (*Services, *Store, Installation) {
	t.Helper()
	store, _ := newTestStore(t)
	services := &Services{}
	t.Cleanup(services.Close)
	p, err := store.Install(upload)
	require.NoError(t, err)
	return services, store, p
}

func callHelper(t *testing.T, services *Services, store *Store, p Installation, call Call) helperReply {
	t.Helper()
	result, err := services.Call(t.Context(), store, p.Name, p.Digest, call)
	require.NoError(t, err)
	var reply helperReply
	require.NoError(t, json.Unmarshal(result, &reply))
	return reply
}

func TestServicesStdio(t *testing.T) {
	upload := helperUpload(t, "my-bots")
	upload.Server = []byte("// reviewed script")
	upload.Manifest.Service.Args = append(upload.Manifest.Service.Args, "server.mjs")
	services, store, p := installTestService(t, upload)
	_, script, dir, err := store.ResolveService(p.Name, p.Digest)
	require.NoError(t, err)
	first := callHelper(t, services, store, p, Call{
		Method: "bots.list", Input: json.RawMessage(`[null,"🚀",9007199254740993]`),
		Context: CallContext{UserID: "user", Roles: []string{"admin"}, ProjectID: "project", Plugin: "spoofed"},
	})
	assert.Equal(t, p.Name, first.Name)
	assert.Equal(t, dir, first.Dir)
	assert.Equal(t, []string{"$HOME ; *", "arg=server.mjs", script}, first.Args)
	assert.Equal(t, "2.0", first.Request.Version)
	assert.NotEmpty(t, first.Request.ID)
	assert.Equal(t, "bots.list", first.Request.Method)
	assert.JSONEq(t, `{"input":[null,"🚀",9007199254740993],"context":{"userId":"user","roles":["admin"],"projectId":"project","plugin":"my-bots"}}`, string(first.Request.Params))
	assert.Contains(t, string(first.Request.Params), "9007199254740993")

	_, err = services.Call(t.Context(), store, p.Name, p.Digest, Call{Method: "conflict"})
	var rpc *RPCError
	require.ErrorAs(t, err, &rpc)
	assert.Equal(t, -32009, rpc.Code)
	assert.EqualError(t, err, "changed")
	next := callHelper(t, services, store, p, Call{Method: "bots.list"})
	assert.Equal(t, first.PID, next.PID)
	assert.Equal(t, 3, next.Count)
	assert.NotEqual(t, first.Request.ID, next.Request.ID)
	assert.JSONEq(t, `{"input":{},"context":{"userId":"","roles":[],"plugin":"my-bots"}}`, string(next.Request.Params))

	// Exercise the interval between registry publication and the caller's Stop.
	replacement, err := store.Install(helperUpload(t, p.Name))
	require.NoError(t, err)
	_, err = services.Call(t.Context(), store, p.Name, p.Digest, Call{Method: "bots.list"})
	require.ErrorIs(t, err, ErrNotFound)
	changed := callHelper(t, services, store, replacement, Call{Method: "bots.list"})
	assert.Equal(t, 1, changed.Count)
	assert.Equal(t, dir, changed.Dir)
	assert.Equal(t, []string{"$HOME ; *", "arg=server.mjs"}, changed.Args)
	assert.ErrorIs(t, unix.Kill(first.PID, 0), unix.ESRCH)
	services.Stop(p.Name)
	assert.ErrorIs(t, unix.Kill(changed.PID, 0), unix.ESRCH)
	restarted := callHelper(t, services, store, replacement, Call{Method: "bots.list"})
	_, err = store.SetEnabled(p.Name, false)
	require.NoError(t, err)
	_, err = services.Call(t.Context(), store, p.Name, replacement.Digest, Call{Method: "bots.list"})
	require.ErrorIs(t, err, ErrNotFound)
	services.Close()
	assert.ErrorIs(t, unix.Kill(restarted.PID, 0), unix.ESRCH)
}

func TestServiceRunnerStdio(t *testing.T) {
	upload := helperUpload(t, "worker")
	upload.Manifest.RunnerRPC = &RunnerRPC{Extension: "org@repo/files", Version: 1, Methods: []string{"files.read"}}
	upload.Approve()
	services, store, p := installTestService(t, upload)
	first := callHelper(t, services, store, p, Call{Method: "ready"})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	release := make(chan struct{})
	result, err := services.Call(ctx, store, p.Name, p.Digest, Call{
		Method:  "read",
		Context: CallContext{UserID: "alice", Roles: []string{"terminal"}},
		Runner: func(ctx context.Context, worker int, method string, input json.RawMessage) (json.RawMessage, string) {
			_, bounded := ctx.Deadline()
			assert.True(t, bounded)
			assert.Equal(t, "files.read", method)
			if string(input) == "1" {
				assert.Zero(t, worker)
				select {
				case <-ctx.Done():
				case <-release:
				}
				return json.RawMessage(`[9007199254740993,null]`), ""
			}
			assert.Equal(t, 1, worker)
			if string(input) == "40" {
				close(release)
			}
			return input, ""
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "true", string(result))
	next := callHelper(t, services, store, p, Call{Method: "ready"})
	assert.Equal(t, first.PID, next.PID)
	assert.NotContains(t, string(next.Request.Params), "runner")
}

func TestServicesFailuresAndRestart(t *testing.T) {
	services, store, p := installTestService(t, helperUpload(t, "worker"))
	for _, method := range []string{"wrongID", "unterminated", "oversize", "crash"} {
		before := callHelper(t, services, store, p, Call{Method: "ready"})
		assert.Equal(t, 1, before.Count)
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		_, err := services.Call(ctx, store, p.Name, p.Digest, Call{Method: method})
		cancel()
		require.Error(t, err, method)
		assert.NotErrorIs(t, err, context.DeadlineExceeded, method)
		assert.ErrorIs(t, unix.Kill(before.PID, 0), unix.ESRCH)
	}
	idle := callHelper(t, services, store, p, Call{Method: "exit"})
	attempts, err := os.ReadFile(filepath.Join(idle.Dir, "attempts"))
	require.NoError(t, err)
	assert.Equal(t, "x", string(attempts))
	require.Eventually(t, func() bool { return unix.Kill(idle.PID, 0) == unix.ESRCH }, 5*time.Second, 10*time.Millisecond)

	stalled := callHelper(t, services, store, p, Call{Method: "stall"})
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	_, err = services.Call(ctx, store, p.Name, p.Digest, Call{
		Method: "write", Input: json.RawMessage(`"` + strings.Repeat("x", maxServiceMessage-512) + `"`),
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.ErrorIs(t, unix.Kill(stalled.PID, 0), unix.ESRCH)
	again := callHelper(t, services, store, p, Call{Method: "ready"})
	assert.Equal(t, 1, again.Count)
}

func TestServicesConcurrentCalls(t *testing.T) {
	services, store, p := installTestService(t, helperUpload(t, "worker"))
	const count = 12
	var wg sync.WaitGroup
	for i := range count {
		wg.Go(func() {
			method := fmt.Sprintf("call%d", i)
			result, err := services.Call(t.Context(), store, p.Name, p.Digest, Call{Method: method})
			if !assert.NoError(t, err) {
				return
			}
			var reply helperReply
			if assert.NoError(t, json.Unmarshal(result, &reply)) {
				assert.Equal(t, method, reply.Request.Method)
			}
		})
	}
	wg.Wait()
	last := callHelper(t, services, store, p, Call{Method: "last"})
	assert.Equal(t, count+1, last.Count)
}

func TestServicesConcurrentShutdown(t *testing.T) {
	services, store, p := installTestService(t, helperUpload(t, "worker"))
	first := callHelper(t, services, store, p, Call{Method: "ready"})
	blocked := make(chan error, 1)
	go func() {
		_, err := services.Call(t.Context(), store, p.Name, p.Digest, Call{Method: "block"})
		blocked <- err
	}()
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(first.Dir, "ready"))
		return err == nil
	}, 5*time.Second, 10*time.Millisecond)
	lock, err := os.Open(filepath.Join(first.Dir, "lock"))
	require.NoError(t, err)
	defer lock.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err = services.Call(ctx, store, p.Name, p.Digest, Call{Method: "queued"})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.ErrorIs(t, unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB), unix.EWOULDBLOCK)

	other, err := store.Install(helperUpload(t, "other"))
	require.NoError(t, err)
	live := callHelper(t, services, store, other, Call{Method: "ready"})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { services.Stop(p.Name) })
		wg.Go(services.Close)
	}
	wg.Wait()
	require.ErrorIs(t, <-blocked, context.Canceled)
	assert.ErrorIs(t, unix.Kill(first.PID, 0), unix.ESRCH)
	assert.ErrorIs(t, unix.Kill(live.PID, 0), unix.ESRCH)
	require.Eventually(t, func() bool {
		return unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) == nil
	}, 3*time.Second, 10*time.Millisecond)
	_, err = services.Call(t.Context(), store, other.Name, other.Digest, Call{Method: "ready"})
	require.Error(t, err)
}

func TestServicesHTTP(t *testing.T) {
	upload := testUpload("my-bots", "// browser")
	upload.TrustService = true
	upload.Manifest.Service = &ServiceConfig{Transport: "http"}
	services, store, p := installTestService(t, upload)
	var calls atomic.Int32
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "/rpc", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "Bearer private-token", r.Header.Get("Authorization"))
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		var req helperRequest
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) {
			return
		}
		assert.NotEmpty(t, req.ID)
		assert.Equal(t, "2.0", req.Version)
		switch req.Method {
		case "bots.list":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%q,"result":%s}`, req.ID, req.Params)
		case "redirect":
			http.Redirect(w, r, "/redirected", http.StatusTemporaryRedirect)
		case "oversize":
			_, _ = io.WriteString(w, strings.Repeat(" ", maxServiceMessage+1))
		case "block":
			close(started)
			<-r.Context().Done()
		default:
			http.Error(w, "private details", http.StatusBadGateway)
		}
	}))
	t.Cleanup(server.Close)
	call := func(method string) (json.RawMessage, error) {
		return services.Call(t.Context(), store, p.Name, p.Digest, Call{Method: method, Input: json.RawMessage("null")})
	}
	endpoint, err := NewHTTPService(server.URL+"/rpc", "private-token")
	require.NoError(t, err)
	services.HTTP = map[string]HTTPService{"other": endpoint}
	_, err = call("bots.list")
	require.ErrorIs(t, err, ErrNotFound)
	assert.Zero(t, calls.Load())

	services.HTTP[p.Name] = endpoint
	result, err := call("bots.list")
	require.NoError(t, err)
	assert.JSONEq(t, `{"input":null,"context":{"plugin":"my-bots","userId":"","roles":[]}}`, string(result))
	for _, method := range []string{"redirect", "oversize", "failure"} {
		_, err := call(method)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "private details")
	}
	assert.EqualValues(t, 4, calls.Load())
	blocked := make(chan error, 1)
	go func() {
		_, err := call("block")
		blocked <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("HTTP service did not receive the call")
	}
	services.Stop(p.Name)
	assert.ErrorIs(t, <-blocked, context.Canceled)
}

func TestHTTPServiceConfig(t *testing.T) {
	for _, endpoint := range []string{"", "http://localhost", "http://127.0.0.1.example.org", "http://192.0.2.1", "https://user@127.0.0.1", "file:///secret"} {
		_, err := NewHTTPService(endpoint, "private-token")
		require.ErrorContains(t, err, "HTTPS or literal loopback")
		assert.NotContains(t, err.Error(), "private-token")
	}
	for _, endpoint := range []string{"https://example.org", "http://[::1]:8000", "http://127.0.0.2:8080"} {
		_, err := NewHTTPService(endpoint, "token")
		require.NoError(t, err)
	}
	for _, token := range []string{"", " ", "line1\nline2"} {
		_, err := NewHTTPService("https://example.org", token)
		require.ErrorContains(t, err, "token_file")
	}
}

func TestServiceWireLimitsAndErrors(t *testing.T) {
	serviceResult := func(id string, data []byte) (json.RawMessage, error) {
		session := serviceSession{id: id}
		return session.exchangeHTTP(t.Context(), func(context.Context, []byte) ([]byte, error) {
			return data, nil
		}, nil)
	}
	for _, input := range []string{
		`{`, "\"\xff\"", `"` + strings.Repeat("x", maxServiceMessage-2) + `"`,
		`"` + strings.Repeat("🚀", maxServiceMessage/4) + `"`,
	} {
		_, err := serviceRequest("id", Call{Method: "bots.list", Input: json.RawMessage(input)})
		var invalid InvalidError
		require.ErrorAs(t, err, &invalid)
	}
	result, err := serviceResult("id", []byte(`{"jsonrpc":"2.0","id":"id","result":null}`))
	require.NoError(t, err)
	assert.Equal(t, "null", string(result))
	for _, data := range []string{
		`{"jsonrpc":"1.0","id":"id","result":1}`,
		`{"jsonrpc":"2.0","id":"id"}`,
		`{"jsonrpc":"2.0","id":"id","result":1,"error":null}`,
		`{"jsonrpc":"2.0","id":"id","result":1,"result":2}`,
		`{"jsonrpc":"2.0","id":"id","result":1}{}`,
		`{"jsonrpc":"2.0","id":"id","result":"` + "\xff" + `"}`,
		`{"jsonrpc":"2.0","id":"id","error":{"message":"oops"}}`,
		`{"jsonrpc":"2.0","id":"id","error":{"code":-32603}}`,
	} {
		_, err := serviceResult("id", []byte(data))
		require.Error(t, err, data)
		var rpc *RPCError
		assert.NotErrorAs(t, err, &rpc)
	}
}

func TestServiceRunnerExchangeRejectsUnboundOrMalformedRequests(t *testing.T) {
	const frame = `{"jsonrpc":"2.0","id":"id:1","method":"rpc.runner.call","params":{"method":"files.read","input":null}}`
	calls := 0
	run := func(context.Context, int, string, json.RawMessage) (json.RawMessage, string) {
		calls++
		return nil, "forbidden"
	}
	check := func(data string, runner ServiceRunner) {
		t.Helper()
		session := serviceSession{id: "id", runner: runner}
		_, err := session.exchangeHTTP(t.Context(), func(context.Context, []byte) ([]byte, error) {
			return []byte(data), nil
		}, nil)
		require.Error(t, err)
	}
	check(frame, nil)
	check("["+frame+"]", nil)
	check("[]", run)
	check("["+frame+","+frame+"]", run)
	check("["+frame+`,{"jsonrpc":"2.0","id":"id","result":null}]`, run)
	for _, bad := range []string{
		strings.Replace(frame, "id:1", "previous:1", 1),
		strings.Replace(frame, "id:1", "id:2", 1),
		strings.Replace(frame, "rpc.runner.call", "rpc.other", 1),
		strings.Replace(frame, "files.read", "rpc.reserved", 1),
		strings.Replace(frame, `,"input":null`, "", 1),
		strings.Replace(frame, `"input"`, `"target":{},"input"`, 1),
		strings.Replace(frame, `"params"`, `"result":null,"params"`, 1),
	} {
		check(bad, run)
	}
	assert.Zero(t, calls)
	check(frame, run) // The same callback ID is sent twice.
	assert.Equal(t, 1, calls)
}

func TestServiceRunnerExchangeLimits(t *testing.T) {
	large := json.RawMessage(`"` + strings.Repeat("x", maxServiceMessage-2) + `"`)
	data, err := runnerResponse("p:1", large, "")
	require.NoError(t, err)
	assert.JSONEq(t, `{"jsonrpc":"2.0","id":"p:1","error":{"code":-32000,"message":"too_large"}}`, string(data))
	services, store, p := installTestService(t, helperUpload(t, "worker"))
	for _, method := range []string{"early", "flood"} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		var active atomic.Int32
		_, err := services.Call(ctx, store, p.Name, p.Digest, Call{
			Method: method,
			Runner: func(ctx context.Context, worker int, _ string, _ json.RawMessage) (json.RawMessage, string) {
				assert.Less(t, worker, pluginrpc.RunnerConcurrency)
				active.Add(1)
				defer active.Add(-1)
				<-ctx.Done()
				return nil, "cancelled"
			},
		})
		cancel()
		require.Error(t, err)
		assert.NotErrorIs(t, err, context.DeadlineExceeded)
		assert.Zero(t, active.Load())
	}
}
