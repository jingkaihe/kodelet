package trial

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModelFollowsTheMessage(t *testing.T) {
	ask := func(messages string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		body := `{"tools":[{}],"messages":[{"role":"system","content":"Be brief."},` + messages + `]}`
		Model{}.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
		return w
	}
	reply := ask(`{"role":"user","content":"hello"}`)
	assert.Equal(t, http.StatusOK, reply.Code)
	assert.Contains(t, reply.Body.String(), "sample ")
	assert.Contains(t, reply.Body.String(), `"finish_reason":"stop"`)
	assert.True(t, strings.HasSuffix(reply.Body.String(), "data: [DONE]\n\n"))

	const useTools = `{"role":"user","content":[{"type":"text","text":"Sample (trial: use tools)"}]}`
	calls := ask(useTools).Body.String()
	assert.Contains(t, calls, `"finish_reason":"tool_calls"`)
	assert.Contains(t, calls, "exit 3")
	answered := ask(useTools + `,{"role":"assistant"},{"role":"tool","content":"Lint passed"}`).Body.String()
	assert.NotContains(t, answered, "tool_calls", "the model must not run its tools forever")

	assert.Equal(t, http.StatusBadRequest, ask(`{"role":"user","content":"trial: fail"}`).Code)
	// Only the latest message counts, so a chat can go on after a failure.
	assert.Equal(t, http.StatusOK, ask(`{"role":"user","content":"trial: fail"},{"role":"user","content":"again"}`).Code)
	w := httptest.NewRecorder()
	Model{}.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}")))
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestErrorsKeepOnlyThePluginsLines(t *testing.T) {
	bundle := "http://127.0.0.1:5/api/web-plugins/notes/" + strings.Repeat("a", 64) + ".js"
	s := &session{}
	s.report.Error = shortenStack("Error: no list\n    at List (" + bundle + ":2:47)\n    at " + bundle +
		":9:1\n    at Qf (http://127.0.0.1:5/assets/react-vendor-x.js:8:47759)\n    at <anonymous>:3:1")
	assert.Equal(t, "Error: no list\n    at List (index.js:2:47)\n    at index.js:9:1", s.report.Error)

	for range 2 {
		s.recordErrors("Runtime.exceptionThrown", []byte(`{"exceptionDetails":{"text":"Uncaught","exception":{"description":"Error: late\n    at http://127.0.0.1:5/assets/a.js:1:1"}}}`))
		s.recordErrors("Runtime.consoleAPICalled", []byte(`{"type":"error","args":[{"value":"count"},{"value":3}]}`))
	}
	s.recordErrors("Runtime.consoleAPICalled", []byte(`{"type":"log","args":[{"value":"hello"}]}`))
	s.recordErrors("Page.loadEventFired", []byte(`{}`))
	assert.Equal(t, []string{"Error: late", "count 3"}, s.report.Console)
}

func TestReportFailsOnlyForThePluginAndScripts(t *testing.T) {
	report := Report{Console: []string{"noise"}, Problems: []string{"Something covers Send"}}
	require.False(t, report.Failed())
	report.Scripts = []ScriptResult{{Name: "a.js", Result: "1"}, {Name: "b.js", Error: "Error: no"}}
	require.True(t, report.Failed())
	require.True(t, Report{Error: "Error: boom"}.Failed())
}
