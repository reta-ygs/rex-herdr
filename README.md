# rex-herdr

Standalone, zero-dependency Go CLI and Lua module integrating [Rex](https://rex.superlogical.com/) with [herdr-core (`hc`)](https://github.com/herdr-dev/herdr-core).

## Features

- **OSC 7501 status bridging**:
  - `hc-rex-attach` (`hc-rex attach`): attaches to a herdr-core terminal while forwarding its live status to Rex via OSC 7501.
  - `hc-rex-watch` (`hc-rex watch`): streams all live herdr-core terminals, publishes per-terminal and aggregate status to Rex, and renders a live dashboard.
- **Native Rex actions & keybindings** (`lua/rex_herdr.lua`):
  - `ctrl+g>h` (`herdr_attach_window`): pick a live herdr-core terminal and attach in a new Rex window.
  - `ctrl+g>s` (`herdr_attach_split`): pick a live herdr-core terminal and attach in a horizontal split.
  - `ctrl+g>w` (`herdr_watch`): open the herdr-core watch dashboard.
  - `ctrl+g>n` (`herdr_new`): start a new herdr-core terminal and attach.
  - `ctrl+g>t` (`herdr_worktree_new`): create a git worktree branched from the **currently focused tab's repository** (if the current tab is a worktree, branches from its main repository) under `~/.herdr/worktrees/<repo>/<branch>`, start a herdr-core terminal, and attach.
  - `ctrl+g>x` (`herdr_worktree_remove`): stop herdr-core terminals in a worktree, remove the worktree (with dirty guard), and delete its branch if merged.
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

## Environment Variables

| Variable | Default | Description |
|---|---|---|
| `HERDR_WORKTREE_ROOT` | `~/.herdr/worktrees` | Root directory for managed git worktrees |
| `REX_HERDR_WORKSPACE_ROOT` | `~/workspace` | Colon-separated roots scanned by `hc-rex wt-repos` |
| `REX_HERDR_COMMANDS` | auto-detected (`pi`, `codex`, `claude`, `agy`) | Comma-separated `cmd:description` list for interactive `hc-rex wt-new` |

## License

MIT
