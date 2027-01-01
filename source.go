// Package kodelet embeds what agents read about Kodelet, so that an installed
// binary can show them the exact version that it runs.
package kodelet

import "embed"

// Source has the guide to web plugins, complete examples, and the Web UI and SDK
// that they build on. Paths are those of the repository.
//
//go:embed docs/web-plugins/README.md docs/web-plugins/jeeves/*.js docs/web-plugins/jeeves/*.jsx
//go:embed docs/web-plugins/jeeves/*.css docs/web-plugins/jeeves/*.json docs/web-plugins/jeeves/avatars/*.webp
//go:embed docs/web-plugins/files/README.md docs/web-plugins/files/extensions/files/kodelet-extension-files
//go:embed docs/web-plugins/files/extensions/files/files.mjs
//go:embed docs/web-plugins/files/extensions/files/package.json docs/web-plugins/files/extensions/files/package-lock.json
//go:embed docs/web-plugins/files/web-plugins/files/*.ts docs/web-plugins/files/web-plugins/files/*.tsx
//go:embed docs/web-plugins/files/web-plugins/files/*.json docs/web-plugins/files/web-plugins/files/*.css
//go:embed sdk/typescript/src pkg/webui/frontend/src
var Source embed.FS

// PanelSource is the project panel guide and the exact styles, bridge and
// template contract used by this version of Kodelet.
//
//go:embed pkg/tools/panel_guide.md pkg/panels/base.css pkg/panels/bridge.js pkg/panels/template.go
var PanelSource embed.FS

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
