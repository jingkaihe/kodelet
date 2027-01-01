package panels

import (
	"bytes"
	"context"
	"encoding/json"
	"image/color"
	"image/png"
	"os"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/jingkaihe/kodelet/pkg/browser"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const boardPanel = `<!doctype html>
<title>Board</title>
<ul id="list"></ul>
<form id="add"><input name="title" /><button>Add</button></form>
<script>
  let tasks = [];
  kodelet.items.watch("tasks", (items) => {
    tasks = items;
    document.querySelector("#list").replaceChildren(...items.map((task) => {
      const row = document.createElement("li");
      row.textContent = task.data.title + (task.data.done ? " ✓" : "");
      row.onclick = () => kodelet.items.update(task, { done: !task.data.done });
      return row;
    }));
  });
  document.querySelector("#add").onsubmit = (event) => {
    event.preventDefault();
    kodelet.items.create("tasks", { title: event.target.title.value });
  };
</script>`

// realBrowser starts an installed Chrome, which other tests do not need.
func realBrowser(t *testing.T) *browser.Manager {
	t.Helper()
	executable := os.Getenv("KODELET_BROWSER_TEST_EXECUTABLE")
	if executable == "" {
		t.Skip("set KODELET_BROWSER_TEST_EXECUTABLE to try panels in an installed Chrome")
	}
	manager := browser.NewManager(t.Context(), browser.Config{Executable: executable})
	t.Cleanup(func() { assert.NoError(t, manager.Close()) })
	return manager
}

func check(t *testing.T, chrome *browser.Manager, options CheckOptions) CheckReport {
	t.Helper()
	options.Scope = browser.Scope{ConversationID: "check", CWD: t.TempDir()}
	type permission struct{}
	options.Load = func(ctx context.Context, collection string) (json.RawMessage, error) {
		assert.NotNil(t, ctx.Value(permission{}), "the caller's context must reach the loader")
		if collection != "tasks" {
			return nil, assert.AnError
		}
		return json.RawMessage(`[{"id":"pay","version":3,"data":{"title":"Pay","notes":{"a":1}}},{"id":"test","version":4,"data":{"title":"Test"}}]`), nil
	}
	report, screenshot, err := Check(context.WithValue(t.Context(), permission{}, true), chrome, options)
	require.NoError(t, err)
	image, err := png.Decode(bytes.NewReader(screenshot))
	require.NoError(t, err)
	if options.Width == 0 {
		options.Width = defaultCheckWidth
	}
	if options.BesideChat {
		options.Width += sampleChatWidth
		assert.NotEqual(t, image.At(20, 39), image.At(20, 40), "sample chat header divider")
	}
	assert.Equal(t, options.Width, image.Bounds().Dx())
	// The panel's background must reach the far corner.
	corner := image.At(options.Width-1, checkHeight-1)
	want := color.NRGBA{R: 0xfa, G: 0xf8, B: 0xef, A: 0xff}
	if options.Dark {
		want = color.NRGBA{R: 0x28, G: 0x28, B: 0x28, A: 0xff}
	}
	assert.Equal(t, want, color.NRGBAModel.Convert(corner))
	return report
}

func TestCheckPanelStylesBesideChat(t *testing.T) {
	chrome := realBrowser(t)
	for _, dark := range []bool{false, true} {
		report := check(t, chrome, CheckOptions{
			Width: 320, Dark: dark, BesideChat: true,
			HTML: []byte(`<!doctype html>
<style>.panel-note { font-size: 14px }</style>
<main class="kodelet-panel">
  <div class="panel-summary"><strong>3</strong> due today<progress value="2" max="5"></progress></div>
  <form class="panel-toolbar"><input><button class="panel-primary">Add</button></form>
  <label class="panel-row"><input type="checkbox"><span class="panel-note"></span></label>
  <div class="panel-row" hidden>Hidden</div>
</main>
<div class="panel-row" id="plain">Unstyled</div>`),
			Script: `
				const style = selector => getComputedStyle(document.querySelector(selector));
				document.querySelector("span").textContent = "x".repeat(100);
				return [
					innerWidth, innerHeight, document.documentElement.scrollWidth,
					style("button").backgroundColor === style("html").color,
					style("button").color === style("html").backgroundColor,
					style("button").height, style("label").display, style("span").fontSize,
					style("[hidden]").display, style("#plain").display,
					style("strong").fontSize, style("strong").fontWeight,
					style("strong").color === style(".panel-note").color, style("progress").height
				];
			`,
		})
		assert.Empty(t, report.Errors)
		assert.JSONEq(t, `[320,860,320,true,true,"30px","flex","14px","none","block","12px","400",true,"6px"]`, string(report.Result))
	}
}

func TestCheckPanelStandaloneAtTheSameWidth(t *testing.T) {
	report := check(t, realBrowser(t), CheckOptions{
		Width: 320,
		HTML: []byte(`<!doctype html>
<main class="kodelet-panel">
  <div class="panel-summary"><strong>3</strong> due today<progress value="2" max="5"></progress></div>
  <form class="panel-toolbar"><input><button class="panel-primary">Add</button></form>
</main>`),
		Script: `
			const button = document.querySelector("button");
			const style = getComputedStyle(button);
			const value = getComputedStyle(document.querySelector("strong"));
			return [innerWidth, document.documentElement.scrollWidth, style.height, style.fontSize,
				value.fontSize, style.backgroundColor === value.color, await kodelet.linkedItem()];
		`,
	})
	assert.Empty(t, report.Errors)
	assert.JSONEq(t, `[320,320,"44px","14px","18px",true,null]`, string(report.Result))
}

func TestCheckRunsAPanelInTheSandbox(t *testing.T) {
	chrome := realBrowser(t)
	report := check(t, chrome, CheckOptions{HTML: []byte(boardPanel), Width: 1400, Item: "pay", Script: `
		if (await kodelet.linkedItem() !== "pay") throw new Error("missing linked item");
		document.querySelector("li").click();
		document.querySelector("input").value = "New </script> task";
		document.querySelector("button").click();
		await new Promise((done) => setTimeout(done, 200));
		return [innerWidth, ...[...document.querySelectorAll("li")].map((row) => row.textContent)];
	`})
	assert.Empty(t, report.Errors)
	assert.JSONEq(t, `[1400,"Pay ✓","Test","New </script> task"]`, string(report.Result))
	require.Len(t, report.Changes, 2)
	assert.JSONEq(t, `{"change":"update","collection":"tasks","id":"pay","data":{"done":true}}`, string(report.Changes[0]))
	assert.Contains(t, string(report.Changes[1]), `"title":"New </script> task"`)
}

// recordingBrowser notes the browsers that checks start and stop.
type recordingBrowser struct{ started, stopped []string }

func (b *recordingBrowser) Enabled() bool { return true }

func (b *recordingBrowser) Open(_ context.Context, scope browser.Scope) (browser.Info, error) {
	b.started = append(b.started, scope.ConversationID)
	return browser.Info{}, nil
}

func (b *recordingBrowser) Connect(context.Context, browser.Scope, string) (*websocket.Conn, func(), error) {
	return nil, nil, assert.AnError
}

func (b *recordingBrowser) StopConversation(id string) error {
	b.stopped = append(b.stopped, id)
	return nil
}

func TestCheckStartsAndStopsItsOwnBrowser(t *testing.T) {
	var chrome recordingBrowser
	for range 2 {
		_, _, err := Check(t.Context(), &chrome, CheckOptions{HTML: []byte("<p>Board</p>"), Scope: browser.Scope{ConversationID: "chat"}})
		require.ErrorIs(t, err, assert.AnError)
	}
	assert.NotContains(t, chrome.started, "chat", "a check must not use the browser that the chat shares with its user")
	assert.NotEqual(t, chrome.started[0], chrome.started[1], "checks can run at the same time")
	assert.Equal(t, chrome.started, chrome.stopped)
}

func TestCheckReportsWhatIsWrong(t *testing.T) {
	report := check(t, realBrowser(t), CheckOptions{HTML: []byte(`<!doctype html>
<img src="https://example.com/pixel.png">
<script src="https://cdn.example.org/library.js"></script>
<script>
  kodelet.items.watch("missing", () => {});
  fetch("https://example.com/leak").catch(() => {});
  Promise.reject(new Error("nobody caught this"));
  draw();
</script>`), Script: "missingFunction()"})
	joined, _ := json.Marshal(report.Errors)
	assert.Contains(t, string(joined), "draw is not defined (line 8)")
	assert.Contains(t, string(joined), "nobody caught this")
	assert.Contains(t, string(joined), "Could not load https://cdn.example.org/library.js")
	assert.Contains(t, string(joined), "script: missingFunction is not defined")
	assert.Contains(t, string(joined), assert.AnError.Error())
	blocked, _ := json.Marshal(report.Blocked)
	for _, address := range []string{"https://example.com/pixel.png", "https://cdn.example.org/library.js", "https://example.com/leak"} {
		assert.Contains(t, string(blocked), address)
	}
}
