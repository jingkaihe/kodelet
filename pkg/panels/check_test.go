package panels

import (
	"bytes"
	"context"
	"encoding/json"
	"image/color"
	"image/png"
	"os"
	"testing"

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
	assert.Equal(t, options.Width, image.Bounds().Dx())
	// The panel's background must reach the far corner.
	corner := image.At(options.Width-1, checkHeight-1)
	assert.Equal(t, color.NRGBAModel.Convert(color.NRGBA{R: 0xfa, G: 0xf8, B: 0xef, A: 0xff}), color.NRGBAModel.Convert(corner))
	return report
}

func TestCheckRunsAPanelInTheSandbox(t *testing.T) {
	chrome := realBrowser(t)
	report := check(t, chrome, CheckOptions{HTML: []byte(boardPanel), Width: 1400, Script: `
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
	assert.False(t, chrome.HasConversation("check"), "the check's browser must stop")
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
