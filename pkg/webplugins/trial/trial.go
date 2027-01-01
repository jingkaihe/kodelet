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

	"github.com/jingkaihe/kodelet/pkg/browser"
	"github.com/pkg/errors"
)

const (
	pageHeight = 900
	phoneWidth = 390
	darkTheme  = "gruvbox-dark"
	maxThemes  = 4
	maxPanels  = 4
)

//go:embed page.js
var helpers string

// Options describes a server with the plugin installed and a sample chat.
type Options struct {
	Browser *browser.Manager
	// Only SignInURL includes the browser credential.
	URL, SignInURL string
	Chat           string // Sample chat ID.
	Bundle         []byte // index.js for syntax error excerpts.
	Dir            string // Screenshot directory.
	// Each script starts with a fresh page load, but shares browser storage.
	Scripts []Script
	Width   int
}

// Script runs as the body of an async function in the page.
type Script struct {
	Name, Code string
}

// ScriptResult is what a script returned, or why it stopped.
type ScriptResult struct {
	Name, Result, Error string
}

// Report collects plugin failures, diagnostics and screenshots.
type Report struct {
	Slots       []string `json:"slots"`
	Themes      []string `json:"themes"`
	Panels      []string `json:"panels"`
	Error       string   `json:"error"` // Activation or render failure.
	Console     []string
	Problems    []string // Layout warnings.
	Scripts     []ScriptResult
	Screenshots []string
}

// Failed excludes console errors and layout warnings.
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

// Run checks the plugin across themes and screen sizes, then runs any scripts.
func Run(ctx context.Context, options Options) (Report, error) {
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
	if err := s.readStatus(); err != nil {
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
	for _, id := range s.report.Panels[:min(len(s.report.Panels), maxPanels)] {
		for _, v := range []view{
			{name: "panel-" + id, path: chat, width: options.Width},
			{name: "phone-panel-" + id, path: chat, width: phoneWidth},
		} {
			if err := s.open(v); err != nil {
				return s.report, err
			}
			_, failure, err := s.run(fmt.Sprintf("await openPanel(%q); await sleep(600)", id))
			if err != nil {
				return s.report, err
			}
			s.report.Error = cmp.Or(s.report.Error, failure)
			if err := s.capture(v.name); err != nil {
				return s.report, err
			}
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
	return s.report, nil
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
	_, failure, err := s.run(`await settled()`)
	if err != nil {
		return errors.Wrap(err, "the page stopped responding")
	}
	if failure != "" {
		return errors.Errorf("the page did not load: %s", failure)
	}
	return nil
}

func (s *session) readStatus() error {
	result, failure, err := s.run(`return window.kodeletWebPlugins[0]`)
	if err != nil {
		return err
	}
	var status Report
	if failure != "" || json.Unmarshal([]byte(result), &status) != nil {
		return errors.New("the page did not load the plugin")
	}
	s.report.Slots, s.report.Themes, s.report.Panels = status.Slots, status.Themes, status.Panels
	s.report.Error = cmp.Or(s.report.Error, shortenStack(status.Error))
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

// run separates JavaScript failures from browser connection errors.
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
	if filepath.Base(name) != name || !filepath.IsLocal(name) {
		return errors.New("invalid screenshot name")
	}
	var screenshot struct{ Data []byte }
	if err := s.page.Call("Page.captureScreenshot", map[string]any{"format": "png"}, &screenshot); err != nil {
		return err
	}
	path := filepath.Join(s.Dir, name+".png")
	if err := os.WriteFile(path, screenshot.Data, 0o600); err != nil {
		return errors.Wrap(err, "failed to save a screenshot")
	}
	s.report.Screenshots = append(s.report.Screenshots, path)
	return s.readStatus()
}

func (s *session) findProblems(v view) error {
	result, _, err := s.run(`return layoutProblems()`)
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
		message = cmp.Or(event.ExceptionDetails.Exception.Description, event.ExceptionDetails.Text)
	case method == "Runtime.consoleAPICalled" && event.Type == "error":
		var parts []string
		for _, arg := range event.Args {
			parts = append(parts, cmp.Or(arg.Description, fmt.Sprint(arg.Value)))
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
