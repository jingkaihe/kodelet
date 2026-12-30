# Agentic skills

Skills are model-invoked capabilities. Unlike recipes, users normally do not call them directly; the model invokes the `skill` tool when relevant.

## Skill locations

- `./.kodelet/skills/<name>/SKILL.md` — repository-local standalone.
- `./.agents/skills/<name>/SKILL.md` — repository-local shared skills, reusable by other compatible agents.
- `./.kodelet/plugins/<org@repo>/skills/<name>/SKILL.md` — repository-local plugin.
- `~/.kodelet/skills/<name>/SKILL.md` — user-global standalone.
- `~/.agents/skills/<name>/SKILL.md` — user-global shared skills, reusable by other compatible agents.
- `~/.kodelet/plugins/<org@repo>/skills/<name>/SKILL.md` — user-global plugin.

This `kodelet` skill comes with Kodelet. A runner writes it to `~/.kodelet/skills/kodelet` when it starts, and replaces it when the version that it runs has a different one. To keep your own version, delete `.installed-by-kodelet` from that folder. If you also installed it from GitHub, agents see both; remove that copy with `kodelet plugin remove -g jingkaihe/kodelet`.

Repository-local skills take precedence over user-global skills with the same name, and `.kodelet/skills` takes precedence over `.agents/skills` within each scope. Repository-local paths are resolved relative to the selected workspace directory without scanning ancestor directories. Plugin skills are name-prefixed by their plugin, so they do not collide with standalone or shared skills.

## Recommended structure

```text
my-skill/
  SKILL.md
  references/
    api.md
    troubleshooting.md
  examples/
    sample-input.txt
  scripts/
    helper.py
  templates/
    template.txt
```

Keep `SKILL.md` small and put optional details in supporting files. The skill loader injects `SKILL.md`; supporting files are read only when the agent chooses to inspect them.

Minimal `SKILL.md`:

```markdown
---
name: my-skill
description: Brief description for model decision-making
---

# My Skill

Use this skill for ...

Read `references/details.md` only when the task needs ...
```

## Configuration

```yaml
skills:
  enabled: true
  allowed:
    - pdf
    - xlsx
```

Disable skills for a run:

```bash
kodelet run --no-skills "query"
kodelet acp --no-skills
```

## Skill plugins

Plugins can bundle skills from GitHub repositories. If one also has [web plugins](web-plugins.md), `plugin add` and `plugin remove` ask before changing them on the server:

```bash
kodelet plugin add orgname/repo
kodelet plugin add orgname/repo@v1.0.0
kodelet plugin add orgname/repo -g
kodelet plugin add orgname/repo --force

kodelet plugin list
kodelet plugin show orgname/repo
kodelet plugin remove orgname/repo
kodelet plugin remove orgname/repo -g
```

Plugin repository layout for skills:

```text
my-plugin-repo/
  skills/
    my-skill/
      SKILL.md
      references/
        api.md
```

Plugin skills are prefixed with `org/repo/` to avoid collisions.

