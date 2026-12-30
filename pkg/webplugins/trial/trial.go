package trial

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jingkaihe/kodelet/pkg/browser"
	"github.com/pkg/errors"
)

const (
	pageWidth  = 1280
	pageHeight = 900
	phoneWidth = 390
	darkTheme  = "gruvbox-dark"
	maxThemes  = 4
)

//go:embed page.js
var helpers string

// Options describes a server that already has the plugin and a sample chat.
type Options struct {
	Browser *browser.Manager
	// URL is the server's address. SignInURL also carries the browser's credential.
	URL, SignInURL string
	// Chat is the sample chat's ID.
	Chat string
	// Bundle is the plugin's index.js, to quote where it is wrong.
	Bundle []byte
	// Dir receives the screenshots.
	Dir string
	// Scripts run on the sample chat in order, each after a fresh load of the page.
	Scripts []Script
	Width   int
}

// Script is JavaScript that does what a user would, and may return a value.
type Script struct {
	Name, Code string
}

// ScriptResult is what a script returned, or why it stopped.
type ScriptResult struct {
	Name, Result, Error string
}

// Report says how the plugin did.
type Report struct {
	Slots  []string `json:"slots"`
	Themes []string `json:"themes"`
	// Error says why the plugin failed to load or render.
	Error string `json:"error"`
	// Console has other errors that the page logged.
	Console []string
	// Problems are layout mistakes that are easy to miss.
	Problems    []string
	Scripts     []ScriptResult
	Screenshots []string
}

// Failed reports whether the plugin or a script stopped with an error.
func (r Report) Failed() bool {
	return r.Error != "" || slices.ContainsFunc(r.Scripts, func(s ScriptResult) bool { return s.Error != "" })
}

type view struct {
	name, path, theme string
	width             int
}

type session struct {
	Options
	page   *browser.Page
	report Report
}

// Run opens the page as a user would, and says what happened.
func Run(ctx context.Context, options Options) (Report, error) {
	if options.Width == 0 {
		options.Width = pageWidth
	}
	scope := browser.Scope{ConversationID: "web-plugin-check", CWD: options.Dir}
	info, err := options.Browser.Open(ctx, scope)
	if err != nil {
		return Report{}, err
	}
	conn, release, err := options.Browser.Connect(ctx, scope, info.SessionID)
	if err != nil {
		return Report{}, err
	}
	defer release()
	s := &session{Options: options, page: browser.NewPage(conn)}
	s.page.OnEvent = s.recordErrors
	for _, domain := range []string{"Runtime.enable", "Page.enable"} {
		if err := s.page.Call(domain, nil, nil); err != nil {
			return s.report, err
		}
	}
	if err := s.open(view{path: options.SignInURL, width: options.Width}); err != nil {
		return s.report, err
	}
	if s.report.Error != "" {
		return s.report, s.locateSyntaxError()
	}
	chat := "/c/" + options.Chat
	views := []view{
		{name: "new-chat", path: "/", width: options.Width},
		{name: "chat", path: chat, width: options.Width},
		{name: "phone", path: chat, width: phoneWidth},
	}
	if len(s.report.Themes) == 0 {
		views = append(views, view{name: "dark", path: chat, theme: darkTheme, width: options.Width})
	}
	for _, theme := range s.report.Themes[:min(len(s.report.Themes), maxThemes)] {
		views = append(
			views,
			view{name: theme + "-new-chat", path: "/", theme: theme, width: options.Width},
			view{name: theme, path: chat, theme: theme, width: options.Width},
			view{name: theme + "-phone", path: chat, theme: theme, width: phoneWidth},
		)
	}
	for _, view := range views {
		if err := s.open(view); err != nil {
			return s.report, err
		}
		if err := s.capture(view.name); err != nil {
			return s.report, err
		}
		if err := s.findProblems(view); err != nil {
			return s.report, err
		}
	}
	for i, script := range options.Scripts {
		if err := s.open(view{path: chat, width: options.Width}); err != nil {
			return s.report, err
		}
		result, failure, err := s.run(script.Code)
		if err != nil {
			return s.report, errors.Wrapf(err, "%s did not finish", script.Name)
		}
		s.report.Scripts = append(s.report.Scripts, ScriptResult{Name: script.Name, Result: result, Error: failure})
		if err := s.capture(fmt.Sprintf("script-%d", i+1)); err != nil {
			return s.report, err
		}
	}
	return s.report, s.readStatus()
}

// open loads a page from scratch in a theme and waits for its plugins.
func (s *session) open(v view) error {
	if err := s.page.Call("Emulation.setDeviceMetricsOverride", map[string]any{
		"width": v.width, "height": pageHeight, "deviceScaleFactor": 0, "mobile": false,
	}, nil); err != nil {
		return err
	}
	address := v.path
	if strings.HasPrefix(address, "/") {
		address = s.URL + v.path
		// The page is signed in by now, so its storage is available.
		theme, _ := json.Marshal(v.theme)
		if _, _, err := s.run(`localStorage.setItem('kodelet.theme', ` + string(theme) + ` || 'kodelet')`); err != nil {
			return err
		}
	}
	var navigation struct{ ErrorText string }
	if err := s.page.Call("Page.navigate", map[string]any{"url": address}, &navigation); err != nil {
		return err
	}
	if navigation.ErrorText != "" {
		return errors.Errorf("the page could not be opened: %s", navigation.ErrorText)
	}
	// Show finished tool calls, which a chat folds away.
	_, failure, err := s.run(`await settled();
		if (location.pathname.startsWith('/c/')) {
			const fold = await until(() => document.querySelector('.activity-run-summary'));
			if (fold.getAttribute('aria-expanded') === 'false') fold.click();
			await sleep(200);
		}`)
	if err != nil {
		return errors.Wrap(err, "the page stopped responding")
	}
	if failure != "" {
		return errors.Errorf("the page did not load: %s", failure)
	}
	return s.readStatus()
}

// readStatus copies what the page says about the plugin into the report.
func (s *session) readStatus() error {
	result, failure, err := s.run(`return window.kodeletWebPlugins[0]`)
	if err != nil {
		return err
	}
	if failure != "" || json.Unmarshal([]byte(result), &s.report) != nil {
		return errors.New("the page did not load the plugin")
	}
	s.report.Error = shortenStack(s.report.Error)
	return nil
}

// locateSyntaxError adds the line to an error that a failed import leaves out.
func (s *session) locateSyntaxError() error {
	if !strings.HasPrefix(s.report.Error, "SyntaxError") {
		return nil
	}
	result, _, err := s.run(`return syntaxError()`)
	if err != nil {
		return err
	}
	var at []int
	lines := strings.Split(string(s.Bundle), "\n")
	if json.Unmarshal([]byte(result), &at) == nil && len(at) == 2 && at[0] > 0 && at[0] <= len(lines) {
		line := strings.TrimSpace(lines[at[0]-1])
		s.report.Error += fmt.Sprintf("\n    at index.js:%d:%d: %s", at[0], at[1], line[:min(len(line), 200)])
	}
	return nil
}

var (
	scriptFrame   = regexp.MustCompile(`<anonymous>:(\d+):\d+`)
	bundleAddress = regexp.MustCompile(`http://[^\s)]+/api/web-plugins/[^/\s]+/[0-9a-f]{64}\.js`)
	hostFrame     = regexp.MustCompile(`\n\s+at [^\n]*(http://|<anonymous>)[^\n]*`)
)

// shortenStack keeps only the plugin's own lines of a stack trace.
func shortenStack(message string) string {
	message = bundleAddress.ReplaceAllString(message, "index.js")
	return strings.TrimSpace(hostFrame.ReplaceAllString(message, ""))
}

// run evaluates the body of an async function, and returns its value as JSON or
// the error that stopped it.
func (s *session) run(body string) (result, failure string, err error) {
	var evaluation struct {
		Result           struct{ Value json.RawMessage }
		ExceptionDetails *struct {
			Text       string
			LineNumber int // From zero.
			Exception  struct{ Description string }
		}
	}
	before := "(async () => {\n" + helpers + "\nreturn JSON.stringify(await (async () => {\n"
	err = s.page.Call("Runtime.evaluate", map[string]any{
		"expression":    before + body + "\n})());\n})()",
		"awaitPromise":  true,
		"returnByValue": true,
		"userGesture":   true,
	}, &evaluation)
	if err != nil {
		return "", "", err
	}
	if details := evaluation.ExceptionDetails; details != nil {
		failure, stack, _ := strings.Cut(cmp.Or(details.Exception.Description, details.Text), "\n    at ")
		// Errors in the helpers come from the line of the script that called them.
		lines := []int{details.LineNumber + 1}
		for _, frame := range scriptFrame.FindAllStringSubmatch(stack, -1) {
			line, _ := strconv.Atoi(frame[1])
			lines = append(lines, line)
		}
		first, last := strings.Count(before, "\n"), strings.Count(before+body, "\n")+1
		for _, line := range lines {
			if line > first && line <= last {
				return "", fmt.Sprintf("%s (line %d)", failure, line-first), nil
			}
		}
		return "", failure, nil
	}
	// A body that returns nothing has no value.
	_ = json.Unmarshal(evaluation.Result.Value, &result)
	return result, "", nil
}

func (s *session) capture(name string) error {
	var screenshot struct{ Data []byte }
	if err := s.page.Call("Page.captureScreenshot", map[string]any{"format": "png"}, &screenshot); err != nil {
		return err
	}
	path := filepath.Join(s.Dir, name+".png")
	if err := os.WriteFile(path, screenshot.Data, 0o600); err != nil {
		return errors.Wrap(err, "failed to save a screenshot")
	}
	s.report.Screenshots = append(s.report.Screenshots, path)
	return nil
}

// findProblems looks for native controls that something covers, and for a page
// that scrolls sideways.
func (s *session) findProblems(v view) error {
	result, _, err := s.run(`
		const found = [];
		const native = '.composer-control-grid > div button, .chat-tabs-header button';
		for (const button of [...document.querySelectorAll(native)].filter(shown)) {
			const { left, top, width, height } = button.getBoundingClientRect();
			for (const [x, y] of [[0.5, 0.5], [0.15, 0.15], [0.85, 0.15], [0.15, 0.85], [0.85, 0.85]]) {
				const hit = document.elementFromPoint(left + width * x, top + height * y);
				if (!hit || button.contains(hit) || hit.contains(button)) continue;
				found.push('Something covers ' + nameOf(button));
				break;
			}
		}
		if (document.documentElement.scrollWidth > innerWidth + 1) found.push('The page scrolls sideways');
		return found;`)
	if err != nil {
		return err
	}
	var found []string
	_ = json.Unmarshal([]byte(result), &found)
	for _, problem := range found {
		s.report.Problems = append(s.report.Problems, fmt.Sprintf("%s (%s.png)", problem, v.name))
	}
	return nil
}

func (s *session) recordErrors(method string, params json.RawMessage) {
	var event struct {
		Type string
		Args []struct {
			Value       any
			Description string
		}
		ExceptionDetails struct {
			Text      string
			Exception struct{ Description string }
		}
	}
	if json.Unmarshal(params, &event) != nil {
		return
	}
	var message string
	switch {
	case method == "Runtime.exceptionThrown":
		message = event.ExceptionDetails.Exception.Description
		if message == "" {
			message = event.ExceptionDetails.Text
		}
	case method == "Runtime.consoleAPICalled" && event.Type == "error":
		var parts []string
		for _, arg := range event.Args {
			if arg.Description != "" {
				parts = append(parts, arg.Description)
			} else {
				parts = append(parts, fmt.Sprint(arg.Value))
			}
		}
		message = strings.Join(parts, " ")
	default:
		return
	}
	message = shortenStack(message)
	if !slices.Contains(s.report.Console, message) && len(s.report.Console) < 10 {
		s.report.Console = append(s.report.Console, message)
	}
}

// Timeout bounds a whole trial.
const Timeout = 3 * time.Minute
