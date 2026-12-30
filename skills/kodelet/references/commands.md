# CLI command plugins

Use an executable for a terminal command like `kodelet greet`. For a `/greet` command in chat, use an [extension](extensions.md) instead.

## Try one

```bash
mkdir -p "$HOME/.kodelet/plugins"
demo=$(mktemp -d "$HOME/.kodelet/plugins/demo.XXXXXX")
dir="$demo/commands"
mkdir "$dir"
cat > "$dir/greet" <<'EOF'
#!/bin/sh
case "$1" in
  -h|--help) echo 'Usage: kodelet greet [name]' ;;
  *) printf 'Hello, %s!\n' "${1:-world}" ;;
esac
EOF
chmod +x "$dir/greet"
kodelet greet --help
kodelet greet 'Ada Lovelace'
rm "$dir/greet"
rmdir "$dir" "$demo"
```

Kodelet passes the arguments after `greet` unchanged. The program inherits the working directory, standard streams and environment, and its exit status becomes Kodelet's. Use `"$KODELET_EXECUTABLE"` to call the same CLI, and `$KODELET_CLI_VERSION` to read its version.

## Share one

Commit the executable as `commands/greet` or `commands/kodelet-command-greet` in a GitHub repository. Start the name with a lowercase letter and use lowercase letters, digits, hyphens or underscores. Only install trusted code: it runs as your user.

```bash
kodelet plugin add -g owner/tools
kodelet plugin show owner/tools
kodelet greet Ada
kodelet plugin remove -g owner/tools
```

Only global plugins provide CLI commands. Kodelet discovers them by filename without running them, so no manifest, cache or restart is needed. Built-ins and aliases win; if two plugins provide the same name, remove or rename one. Use `kodelet run "greet Ada"` to send a prompt instead.
