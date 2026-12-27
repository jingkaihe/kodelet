package panels

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jingkaihe/kodelet/pkg/browser"
	"github.com/pkg/errors"
)

const (
	defaultCheckWidth = 720
	checkHeight       = 900
	// commandTimeout exceeds the longest that check.html waits for a panel.
	commandTimeout = 45 * time.Second
)

//go:embed check.html
var checkPage string

// Browser is the part of a runner's browser that a check needs.
type Browser interface {
	Enabled() bool
	Open(ctx context.Context, scope browser.Scope) (browser.Info, error)
	Connect(ctx context.Context, scope browser.Scope, sessionID string) (*websocket.Conn, func(), error)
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
	// Scope names who the check is for. It starts a browser of its own, not the
	// one that the conversation shares with its user or with another check.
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
	// Note says why a panel was not tried.
	Note string `json:"note,omitempty"`
}

// themes approximate the Web UI's default light and dark themes.
var themes = map[bool]map[string]string{
	false: {
		"scheme": "light", "background": "#faf8ef", "surface": "#f8f5e9", "text": "#3c3836", "muted": "#7c6f64",
		"accent": "#076678", "line": "rgb(60 56 54 / 0.14)", "font": "ui-monospace, Menlo, monospace",
	},
	true: {
		"scheme": "dark", "background": "#282828", "surface": "#252525", "text": "#ebdbb2", "muted": "#a89984",
		"accent": "#83a598", "line": "rgb(235 219 178 / 0.14)", "font": "ui-monospace, Menlo, monospace",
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
		"document": "document", "sandbox": sandbox, "width": options.Width, "height": checkHeight, "theme": themes[options.Dark],
	})
	if err != nil {
		return report, nil, errors.Wrap(err, "failed to prepare the check")
	}
	literal, _ := json.Marshal(string(settings))
	page := strings.Replace(checkPage, "CHECK_OPTIONS", string(literal), 1)

	options.Scope.ConversationID += ":panel-check:" + rand.Text()
	// Only the browser started here is told the address.
	secret := "/" + rand.Text() + "/"
	routes := http.NewServeMux()
	routes.Handle(secret+"document", document)
	routes.HandleFunc(secret+"items", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// The caller's context carries its permission to read the project.
		items, err := options.Load(ctx, r.URL.Query().Get("collection"))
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

	info, err := chrome.Open(ctx, options.Scope)
	if err != nil {
		return report, nil, err
	}
	conn, release, err := chrome.Connect(ctx, options.Scope, info.SessionID)
	if err != nil {
		return report, nil, err
	}
	defer release()
	// The viewport lasts as long as this connection. Chrome paints a sandboxed
	// frame only where it fits the viewport, and lays it out at the wrong width
	// unless the scale stays the one that the runner's browser starts with.
	tab := devTools{conn: conn}
	if err := tab.call("Emulation.setDeviceMetricsOverride", map[string]any{
		"width": options.Width, "height": checkHeight, "deviceScaleFactor": 0, "mobile": false,
	}, nil); err != nil {
		return report, nil, err
	}
	var navigation struct{ ErrorText string }
	if err := tab.call("Page.navigate", map[string]any{"url": "http://" + listener.Addr().String() + secret}, &navigation); err != nil {
		return report, nil, err
	}
	if navigation.ErrorText != "" {
		return report, nil, errors.Errorf("the panel could not be opened: %s", navigation.ErrorText)
	}
	var evaluation struct {
		Result           struct{ Value string }
		ExceptionDetails json.RawMessage
	}
	err = tab.call("Runtime.evaluate", map[string]any{
		"expression": "(async () => { while (!window.runCheck) await new Promise(done => setTimeout(done, 20)); return window.runCheck(" +
			strconv.FormatBool(options.Script != "") + "); })()",
		"awaitPromise": true, "returnByValue": true,
	}, &evaluation)
	if err != nil {
		return report, nil, errors.Wrap(err, "the panel stopped responding")
	}
	if len(evaluation.ExceptionDetails) > 0 {
		return report, nil, errors.New("the check page failed")
	}
	if err := json.Unmarshal([]byte(evaluation.Result.Value), &report); err != nil {
		return report, nil, errors.Wrap(err, "invalid check report")
	}
	var screenshot struct{ Data []byte }
	if err := tab.call("Page.captureScreenshot", map[string]any{
		"format": "png",
		"clip":   map[string]any{"x": 0, "y": 0, "width": options.Width, "height": checkHeight, "scale": 1 / browser.DeviceScaleFactor},
	}, &screenshot); err != nil {
		return report, nil, err
	}
	return report, screenshot.Data, nil
}

// devTools sends one command at a time to a page.
type devTools struct {
	conn *websocket.Conn
	last int
}

func (d *devTools) call(method string, params map[string]any, result any) error {
	d.last++
	deadline := time.Now().Add(commandTimeout)
	_ = d.conn.SetWriteDeadline(deadline)
	_ = d.conn.SetReadDeadline(deadline)
	if err := d.conn.WriteJSON(map[string]any{"id": d.last, "method": method, "params": params}); err != nil {
		return errors.Wrap(err, "failed to send a browser command")
	}
	for {
		var response struct {
			ID     int
			Result json.RawMessage
			Error  *struct{ Message string }
		}
		if err := d.conn.ReadJSON(&response); err != nil {
			return errors.Wrap(err, "failed to read a browser response")
		}
		switch {
		case response.ID != d.last:
			continue
		case response.Error != nil:
			return errors.Errorf("browser command %s failed: %s", method, response.Error.Message)
		case result == nil:
			return nil
		}
		return errors.Wrap(json.Unmarshal(response.Result, result), "invalid browser response")
	}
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
