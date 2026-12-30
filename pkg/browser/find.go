package browser

import (
	"os/exec"
	"runtime"
)

// FindExecutable looks for an installed Chrome or Chromium in the usual places,
// for commands that a person runs without configuring a browser. It returns ""
// if there is none.
func FindExecutable() string {
	names := []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"}
	if runtime.GOOS == "darwin" {
		names = append([]string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
		}, names...)
	}
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	return ""
}
