---
name: kodelet
description: Use for Kodelet CLI usage, configuration, recipes, skills, plugins, extensions, project panels and reusable panel templates, runner RPC, the TypeScript and Go SDKs, or changing Kodelet's own chat page (themes, buttons, sidebar, message box, workspace panels).
---

# Kodelet guide

Read only the reference relevant to the task. Prefer current repository docs/source over memory; when modifying Kodelet, follow the repository's `AGENTS.md`.

## Reference map

- [Quick start](references/quick-start.md) — installation, run/chat/ACP, server lifecycle, Web UI, git helpers, and common workflows.
- [Configuration](references/configuration.md) — daemon/runner settings, providers, profiles, and permissions.
- [Conversations](references/conversations.md) — history, resume, forks, renaming, and steering.
- [Recipes](references/recipes.md) — `AGENTS.md`, prompt templates, and recipe plugins.
- [Skills](references/skills.md) — discovery, layout, configuration, and skill plugins.
- [CLI command plugins](references/commands.md) — add a `kodelet <name>` command with an executable, test it locally and share it.
- [Extensions](references/extensions.md) — authoring, discovery, runtime, configuration, and extension plugins.
- [Project panels](references/panels.md) — publish one project's HTML page or offer a reusable runner extension template in **Add a panel**. Use `kodelet panel source` and `kodelet panel check` to build and try a template locally.
- [Web plugins](references/web-plugins.md) — build themes, chat controls, workspace panels, bots and plugin services; call runner RPC directly or through a service; test in Chrome with screenshots.
- [MCP](references/mcp.md) — native MCP extension installation, migration, server configuration, OAuth, and tool filtering.
- [TypeScript SDK](references/sdk.md) — agent sessions, tools, commands, events, and TUI integration.
- [Go SDK](references/go-sdk.md) — agent sessions, inline extensions, and compiled Go extensions.

Runnable examples: [ACP chatbot](examples/streamlit-acp/), [workspace extension](examples/extensions/workspace/), and [SDK sessions](examples/sdk/).
