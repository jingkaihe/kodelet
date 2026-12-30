// Package kodelet embeds what agents read about Kodelet, so that an installed
// binary can show them the exact version that it runs.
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

// Skill teaches agents to use this version of Kodelet. Runners install it. Name
// each file of an example, since a checkout can also have its dependencies.
//
//go:embed skills/kodelet/SKILL.md skills/kodelet/references/*.md
//go:embed skills/kodelet/examples/extensions/workspace/kodelet-extension-workspace
//go:embed skills/kodelet/examples/extensions/workspace/package.json skills/kodelet/examples/extensions/workspace/tsconfig.json
//go:embed skills/kodelet/examples/extensions/workspace/src/index.ts
//go:embed skills/kodelet/examples/sdk/README.md skills/kodelet/examples/sdk/*.ts
//go:embed skills/kodelet/examples/sdk/package.json skills/kodelet/examples/sdk/tsconfig.json
//go:embed skills/kodelet/examples/streamlit-acp/README.md skills/kodelet/examples/streamlit-acp/main.py
var Skill embed.FS
