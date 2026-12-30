// Package kodelet embeds the source code that web plugins build on, so that an
// installed binary can show the exact version that it runs.
package kodelet

import "embed"

// Source has the Web UI and the SDK that plugins use, with a complete example
// and the guide. Paths are those of the repository.
//
//go:embed skills/kodelet/references/web-plugins.md
//go:embed docs/web-plugins/README.md docs/web-plugins/jeeves/*.js docs/web-plugins/jeeves/*.jsx
//go:embed docs/web-plugins/jeeves/*.css docs/web-plugins/jeeves/*.json docs/web-plugins/jeeves/avatars/*.webp
//go:embed sdk/typescript/src pkg/webui/frontend/src
var Source embed.FS
