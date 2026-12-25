# rex-herdr

Standalone, zero-dependency Go CLI and Lua module integrating [Rex](https://rex.superlogical.com/) with [herdr-core (`hc`)](https://github.com/herdr-dev/herdr-core).

## Features

- **OSC 7501 status bridging**:
  - `hc-rex-attach` (`hc-rex attach`): attaches to a herdr-core terminal while forwarding its live status to Rex via OSC 7501.
  - `hc-rex-watch` (`hc-rex watch`): streams all live herdr-core terminals, publishes per-terminal and aggregate status to Rex, and renders a live dashboard.
- **Terminal mirroring**: `hc-rex-sync` (`hc-rex sync`) mirrors live herdr-core terminals into Rex sessions by repository and worktree.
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

## Mirroring terminals into Rex

`hc-rex-sync` (`hc-rex sync`) keeps one Rex block per live herdr-core terminal and closes the block when the terminal ends. A block you close yourself does not come back while its terminal lives. The sync recognizes its blocks by the terminal address at the end of the block's label, such as `[t7]`. It never closes a block because of the name of its window, so a pane you opened yourself stays. It ends a session only when no block is left in it, not even a detached one. `REX_HERDR_CHILDREN` controls terminals that another terminal started:

- `float` (default): a child opens as a floating layer on its nearest live ancestor's window. When no ancestor is left, it opens as a window or split of its own.
- `minimized`: a child opens as a floating layer in the same way, but starts minimized, without taking focus. After that the layer is yours: the sync never minimizes a layer you restored and never restores one you minimized, also after a restart of the sync.

`minimized` also changes what happens to children whose parent has ended. A terminal counts as a child only if herdr-core records a parent for it, also when that parent has ended. Labels alone do not make a child: a terminal started with `--no-parent` is mirrored like any other, in the Rex session of its own repository and without taking focus.

The nearest live ancestor is found by following the recorded parents, also those that have already ended. When a recorded parent is no longer live, a `tree.parent` label on the child helps: its value names the `tree.slug` label of the parent, so a parent that was started again as a new terminal is found (`-` means no name). The search ends at a terminal without a recorded parent. Whatever that terminal's own `tree.parent` label names is not an ancestor, and a window where it is the only mirrored terminal without a recorded parent never receives the layer.

- A child never opens as a window or split. Its layer, or a block you opened for it by hand, stays where it is until the terminal ends.
- If the window that held the layer is gone, the child opens minimized on the window of its nearest live ancestor, or else on a mirrored window of the same repository, except the one ruled out above. If there is none, it is not shown until there is one. Closing only the child's own block still dismisses it, unless the rest of its window also goes away before the next pass: the sync compares snapshots of the windows, so this looks like a lost window and the child opens again.
- While a window also holds a pane that is not mirrored, the sync names it after its only mirrored terminal without the address.
- Rex always keeps one visible pane in a window. When the last other pane of a window closes, Rex itself restores one of the minimized layers there.
- Floating layers that were open before you switched the setting on stay as they are.

If Rex refuses to minimize a new layer, the sync reports it and tries again a few seconds later, but only while the layer still looks untouched: open where it was created, not focused, and holding only its own block. If the outcome is unknown, for example because no answer came, the sync reports it once and leaves the layer as it is. A Rex server without `session.set_layer_state` is reported once, and children then open as normal floating layers.

In Rex for Mac, "Minimize Floating Window" (default `opt+cmd+m`) minimizes a layer, and clicking its capsule restores it.

Terminals without a recorded parent open in the same way in both modes: as a window of their own, or as a split if a window for the same worktree is already mirrored. `minimized` reads parents and labels, also those of finished terminals, through `hc connect`; if that fails, the pass is skipped and reported instead of guessing. Any other value makes `hc-rex-sync` exit with an error.

## Environment Variables

| Variable | Default | Description |
|---|---|---|
| `REX_HERDR_KEEP` | `1` | Set to `0` to omit `--keep` when creating terminals with `new` or `wt-new`. |
| `REX_HERDR_CHILDREN` | `float` | `minimized` starts the floating layers that `hc-rex-sync` opens for child terminals minimized. |
| `HERDR_WORKTREE_ROOT` | `~/.herdr/worktrees` | Root directory for managed git worktrees |
| `REX_HERDR_WORKSPACE_ROOT` | `~/workspace` | Colon-separated roots scanned by `hc-rex wt-repos` |
| `REX_HERDR_COMMANDS` | auto-detected (`pi`, `codex`, `claude`, `agy`) | Comma-separated `cmd:description` list for interactive `hc-rex wt-new` |

## License

MIT
