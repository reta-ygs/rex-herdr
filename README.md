# rex-herdr

Standalone, zero-dependency Go CLI and Lua module integrating [Rex](https://rex.superlogical.com/) with [herdr-core (`hc`)](https://github.com/herdr-dev/herdr-core).

## Features

- **OSC 7501 status bridging**:
  - `hc-rex-attach` (`hc-rex attach`): attaches to a herdr-core terminal while forwarding its live status to Rex via OSC 7501.
  - `hc-rex-watch` (`hc-rex watch`): streams all live herdr-core terminals, publishes per-terminal and aggregate status to Rex, and renders a live dashboard.
- **Native Rex actions & keybindings** (`lua/rex_herdr.lua`):
  - `ctrl+g>w` (`herdr_watch`): open the herdr-core watch dashboard.
  - `ctrl+g>shift+n` (`herdr_new_here`): run `hc-rex new --here -- <cmd>` in the current pane.
  - `ctrl+g>t` (`herdr_worktree_new`): run `git fetch --all --no-prune --no-prune-tags` in the focused tab’s main repository before listing base branches, create or reuse a worktree under `~/.herdr/worktrees/<repo>/<branch>`, and focus the attached terminal. If fetch fails, creation stops. The standalone `hc-rex wt-new` command also fetches unless you pass `--no-fetch`.
  - `ctrl+g>x` (`herdr_worktree_remove`): stop herdr-core terminals in the current tab's worktree, remove the worktree (with dirty guard), and delete its branch if merged.
- **Rex 1.0.0 & 1.0.2+ compatible**: uses `rex.exec.session` + native `rex.ui.pick`/`input` when available, and falls back to launching interactive `hc-rex` blocks on older Rex clients.
- **Single static binary**: written in pure Go (standard library only) with `lua/rex_herdr.lua` embedded via `go:embed`.

## Installation

### Nix Flake

```nix
{
  inputs.rex-herdr = {
    url = "github:reta-ygs/rex-herdr";
    inputs.nixpkgs.follows = "nixpkgs";
  };
}
```

Add `inputs.rex-herdr.packages.${system}.default` to your packages and link `share/rex/rex_herdr.lua` into `~/.config/rex/rex_herdr.lua`.

### Go

```sh
go install github.com/reta-ygs/rex-herdr/cmd/hc-rex@latest
hc-rex install-lua
```

### Prebuilt Binaries

Download from [GitHub Releases](https://github.com/reta-ygs/rex-herdr/releases) and place `hc-rex` on your `PATH`, then run:

```sh
hc-rex install-lua
```

## Rex Configuration

In `~/.config/rex/init.lua`:

```lua
local herdr = require("rex_herdr")
herdr.setup({
  prefix = "ctrl+g",
  -- Optional: customize worktree launch commands
  commands = {
    { id = "pi", text = "pi", detail = "Pi coding agent" },
    { id = "codex", text = "codex", detail = "Codex CLI" },
    { id = "claude", text = "claude", detail = "Claude Code" },
    { id = "agy", text = "agy", detail = "Antigravity CLI" },
  },
  -- Optional: override individual bindings (or set bindings = false to disable defaults)
  -- bindings = {
  --   herdr_worktree_new = "ctrl+g>t",
  -- },
})
```

## Restart recovery

On servers with Rex Program Resume support, add this after `herdr.setup(...)` in `init.lua`:

```lua
herdr.enable_attach_resume()
```

This opts in to automatically running `hc-rex-attach <id>` again in its original pane. Install the `hc-rex-attach` executable or symlink on the server's PATH. Rex detects the running command, not the pane label. A pane already restored as a plain shell needs to be reattached once. The rule does not cover flags, arbitrary commands, or the `hc attach` fallback.

Separately, `hc-rex new` and `hc-rex wt-new` now use `hc run --keep`. After a host restart, herdr-core can resume a program that reported a resume command, or start a shell instead. Normal exits remain final. The default requires `hc run --keep` (tested with hc 0.1.23). With older versions that lack this flag, set `REX_HERDR_KEEP=0` before running either command. Enable recovery for an existing live terminal with `hc keep <id>`.

## Environment Variables

| Variable | Default | Description |
|---|---|---|
| `REX_HERDR_KEEP` | `1` | Set to `0` to omit `--keep` when creating terminals with `new` or `wt-new`. |
| `HERDR_WORKTREE_ROOT` | `~/.herdr/worktrees` | Root directory for managed git worktrees |
| `REX_HERDR_WORKSPACE_ROOT` | `~/workspace` | Colon-separated roots scanned by `hc-rex wt-repos` |
| `REX_HERDR_COMMANDS` | auto-detected (`pi`, `codex`, `claude`, `agy`) | Comma-separated `cmd:description` list for interactive `hc-rex wt-new` |

## License

MIT
