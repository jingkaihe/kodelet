package panels

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jingkaihe/kodelet/pkg/browser"
	"github.com/pkg/errors"
)

const (
	defaultCheckWidth = 720
	checkHeight       = 900
)

//go:embed check.html
var checkPage string

// Browser is the part of a runner's browser that a check needs.
type Browser interface {
	Enabled() bool
	Command(ctx context.Context, scope browser.Scope, method string, params json.RawMessage) (json.RawMessage, error)
	StopConversation(conversationID string) error
}

// CheckOptions describes a panel to try before it is published.
type CheckOptions struct {
	HTML  []byte
	Sites []string
	// Script runs in the panel once it has loaded. Its value is reported.
	Script string
	Width  int
	Dark   bool
	// Scope names the browser to start, which is separate from the one that the
	// conversation shares with its user.
	Scope browser.Scope
	// Load returns a collection's items as JSON.
	Load func(ctx context.Context, collection string) (json.RawMessage, error)
}

// CheckReport says what happened. Changes were not saved.
type CheckReport struct {
	Errors  []string          `json:"errors"`
	Blocked []string          `json:"blocked"`
	Changes []json.RawMessage `json:"changes"`
	Result  json.RawMessage   `json:"result,omitempty"`
}

// themes approximate the Web UI's default light and dark themes.
var themes = map[bool]map[string]string{
	false: {
		"scheme": "light", "background": "#f7f4e9", "surface": "#fffdf5", "text": "#3a3a34", "muted": "#77756a",
		"accent": "#3f6f8f", "line": "rgb(58 58 52 / 0.14)", "font": "ui-monospace, Menlo, monospace",
	},
	true: {
		"scheme": "dark", "background": "#1f2023", "surface": "#292a2e", "text": "#dcdcd6", "muted": "#94938c",
		"accent": "#8ab4d0", "line": "rgb(220 220 214 / 0.16)", "font": "ui-monospace, Menlo, monospace",
	},
}

// Check opens a panel in the real sandbox with a copy of its project's data,
// and returns what it reported and a PNG screenshot.
func Check(ctx context.Context, chrome Browser, options CheckOptions) (CheckReport, []byte, error) {
	var report CheckReport
	if options.Width == 0 {
		options.Width = defaultCheckWidth
	}
	if options.Width < 200 || options.Width > 2000 {
		return report, nil, errors.New("width must be between 200 and 2000")
	}
	html := options.HTML
	if options.Script != "" {
		html = append(bytes.Clone(html), checkScript(options.Script)...)
	}
	document := NewDocument(html, options.Sites)
	settings, err := json.Marshal(map[string]any{
		"document": "document", "width": options.Width, "height": checkHeight, "theme": themes[options.Dark],
	})
	if err != nil {
		return report, nil, errors.Wrap(err, "failed to prepare the check")
	}
	literal, _ := json.Marshal(string(settings))
	page := strings.Replace(checkPage, "CHECK_OPTIONS", string(literal), 1)

	// Only the browser started here is told the address.
	secret := "/" + rand.Text() + "/"
	routes := http.NewServeMux()
	routes.Handle(secret+"document", document)
	routes.HandleFunc(secret+"items", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		items, err := options.Load(r.Context(), r.URL.Query().Get("collection"))
		if err != nil {
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
	})
	routes.HandleFunc(secret+"{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "frame-src 'self'")
		_, _ = w.Write([]byte(page))
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return report, nil, errors.Wrap(err, "failed to serve the panel for the check")
	}
	server := &http.Server{Handler: routes, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	defer func() { _ = chrome.StopConversation(options.Scope.ConversationID) }()

	command := func(method string, params map[string]any, result any) error {
		payload, err := json.Marshal(params)
		if err != nil {
			return errors.Wrap(err, "failed to encode a browser command")
		}
		response, err := chrome.Command(ctx, options.Scope, method, payload)
		if err != nil {
			return err
		}
		return errors.Wrap(json.Unmarshal(response, result), "invalid browser response")
	}
	var navigation struct{ ErrorText string }
	if err := command("Page.navigate", map[string]any{"url": "http://" + listener.Addr().String() + secret}, &navigation); err != nil {
		return report, nil, err
	}
	if navigation.ErrorText != "" {
		return report, nil, errors.Errorf("the panel could not be opened: %s", navigation.ErrorText)
	}
	run := "(async () => { while (!window.runCheck) await new Promise(done => setTimeout(done, 20)); return window.runCheck(false); })()"
	if options.Script != "" {
		run = strings.Replace(run, "runCheck(false)", "runCheck(true)", 1)
	}
	var evaluation struct {
		Result           struct{ Value string }
		ExceptionDetails json.RawMessage
	}
	err = command("Runtime.evaluate", map[string]any{
		"expression": run, "awaitPromise": true, "returnByValue": true, "timeout": 29000,
	}, &evaluation)
	if err != nil {
		return report, nil, err
	}
	if len(evaluation.ExceptionDetails) > 0 {
		return report, nil, errors.New("the check page failed")
	}
	if err := json.Unmarshal([]byte(evaluation.Result.Value), &report); err != nil {
		return report, nil, errors.Wrap(err, "invalid check report")
	}
	var screenshot struct{ Data string }
	err = command("Page.captureScreenshot", map[string]any{
		"format": "png", "captureBeyondViewport": true,
		"clip": map[string]any{"x": 0, "y": 0, "width": options.Width, "height": checkHeight, "scale": 0.5},
	}, &screenshot)
	if err != nil {
		return report, nil, err
	}
	image, err := base64.StdEncoding.DecodeString(screenshot.Data)
	return report, image, errors.Wrap(err, "invalid screenshot")
}

// checkScript adds the caller's script to the document, because a panel's
// policy rightly refuses code that arrives later.
func checkScript(script string) string {
	return `<script>
addEventListener("message", async (event) => {
  if (event.source !== parent || event.data?.kodelet !== "run") return;
  const answer = { kodelet: "checked" };
  try {
    const value = await (async () => {
` + strings.ReplaceAll(script, "</script", "<\\/script") + `
    })();
    answer.result = value === undefined ? undefined : JSON.parse(JSON.stringify(value));
  } catch (error) {
    answer.error = String(error?.message ?? error);
  }
  parent.postMessage(answer, "*");
});
</script>`
}
