-- rex-herdr: Rex and herdr-core (hc) integration Lua module.
--
-- Usage in ~/.config/rex/init.lua:
--   local herdr = dofile("/path/to/rex_herdr.lua")
--   herdr.setup({
--     prefix = "ctrl+g",
--     commands = {
--       { id = "pi", text = "pi", detail = "Pi coding agent" },
--       { id = "codex", text = "codex", detail = "Codex CLI" },
--       { id = "claude", text = "claude", detail = "Claude Code" },
--       { id = "agy", text = "agy", detail = "Antigravity CLI" },
--     },
--   })
--
-- Supports both:
--   - Rex 1.0.2+ (has rex.exec.session): native rex.ui.pick/input backed by remote hc
--   - Rex 1.0.0 (clients without rex.exec.session): opens a block on the target
--     session running `hc-rex pick --here` / `hc-rex new --here` / `hc-rex wt-new --here`.

local M = {}

local STATUS_RANK = {
  blocked = 1,
  error = 2,
  working = 3,
  done = 4,
  idle = 5,
}

local DEFAULT_EXTRA_PATHS = {
  "$HOME/.local/bin",
  "$HOME/.cargo/bin",
  "$HOME/go/bin",
  "$HOME/.nix-profile/bin",
  "/etc/profiles/per-user/$u/bin",
  "/run/current-system/sw/bin",
  "/opt/homebrew/bin",
  "/usr/local/bin",
}

local DEFAULT_COMMANDS = {
  { id = "pi", text = "pi", detail = "Pi coding agent" },
  { id = "codex", text = "codex", detail = "Codex CLI" },
  { id = "claude", text = "claude", detail = "Claude Code" },
  { id = "agy", text = "agy", detail = "Antigravity CLI" },
}

local function status_rank(status)
  if type(status) ~= "string" then
    return 99
  end
  return STATUS_RANK[status] or 50
end

local function trim(s)
  if type(s) ~= "string" then
    return ""
  end
  return (s:gsub("^%s+", ""):gsub("%s+$", ""))
end

local function split_words(s)
  local words = {}
  for w in s:gmatch("%S+") do
    table.insert(words, w)
  end
  return words
end

local function shell_quote(arg)
  return "'" .. tostring(arg):gsub("'", "'\\''") .. "'"
end

local function has_exec_session()
  return type(rex.exec) == "table" and type(rex.exec.session) == "function"
end

local function build_path_setup(paths)
  local lines = { 'u="${USER:-$(id -un 2>/dev/null || true)}"' }
  local quoted = {}
  for _, p in ipairs(paths) do
    table.insert(quoted, '"' .. tostring(p) .. '"')
  end
  table.insert(lines, "for d in " .. table.concat(quoted, " ") .. "; do")
  table.insert(lines, '  [ -d "$d" ] && case ":$PATH:" in *":$d:"*) ;; *) PATH="$d:$PATH" ;; esac')
  table.insert(lines, "done")
  table.insert(lines, "export PATH")
  return table.concat(lines, "\n")
end

local function resolve_session_id(ctx)
  if ctx and ctx.session_id and ctx.session_id ~= "" then
    return ctx.session_id
  end
  local res, err = rex.call("session.list")
  if not res then
    error("failed to list Rex sessions: " .. tostring(err), 0)
  end
  local sessions = res.sessions or {}
  if #sessions == 0 then
    error("no active Rex session", 0)
  end
  return sessions[1].session_id or sessions[1].id
end

local function call_new_window(ctx, req)
  if type(rex.session) == "table" and type(rex.session.new_window) == "function" then
    local res, err = rex.session.new_window(req)
    if not res then
      error("session.new_window failed: " .. tostring(err), 0)
    end
    return res
  end
  req.session_id = resolve_session_id(ctx)
  local res, err = rex.call("session.new_window", req)
  if not res then
    error("session.new_window failed: " .. tostring(err), 0)
  end
  return res
end

local function call_new_split(ctx, req)
  if type(rex.session) == "table" and type(rex.session.new_split) == "function" then
    local res, err = rex.session.new_split(req)
    if not res then
      error("session.new_split failed: " .. tostring(err), 0)
    end
    return res
  end
  req.session_id = resolve_session_id(ctx)
  local res, err = rex.call("session.new_split", req)
  if not res then
    error("session.new_split failed: " .. tostring(err), 0)
  end
  return res
end

local function call_new_layer(ctx, req)
  if type(rex.session) == "table" and type(rex.session.new_layer) == "function" then
    local res, err = rex.session.new_layer(req)
    if not res then
      error("session.new_layer failed: " .. tostring(err), 0)
    end
    return res
  end
  req.session_id = resolve_session_id(ctx)
  local res, err = rex.call("session.new_layer", req)
  if not res then
    error("session.new_layer failed: " .. tostring(err), 0)
  end
  return res
end

function M.open_block(ctx, label, command, cwd, mode)
  local options = { command = command }
  if cwd and cwd ~= "" then
    options.cwd = cwd
  end
  local block_node = rex.layout.block({
    flavor = "com.superlogical.terminal.shell",
    label = label,
    options = options,
  })

  if mode == "float" then
    local req = {
      bounds = { 0.15, 0.2, 0.7, 0.5 },
      focus = true,
      layout = block_node,
    }
    if ctx and ctx.window_id and ctx.window_id ~= "" then
      req.window_id = ctx.window_id
    end
    return call_new_layer(ctx, req)
  end

  if mode == "split" then
    local req = {
      direction = "horizontal",
      side = "after",
      focus = true,
      layout = block_node,
    }
    if ctx and ctx.block_id and ctx.block_id ~= "" then
      req.anchor_id = ctx.block_id
    end
    return call_new_split(ctx, req)
  end

  return call_new_window(ctx, {
    window_label = label,
    focus = true,
    layout = block_node,
  })
end

local function display_name(t)
  if t.name and t.name ~= "" then
    return t.name
  end
  if t.where and t.where ~= "" then
    return t.where
  end
  return tostring(t.address or "terminal")
end

local function resolve_focused_block_id(ctx, sid)
  if ctx and ctx.block_id and ctx.block_id ~= "" then
    return ctx.block_id
  end
  local view = rex.call("session.view", { session_id = sid })
  if type(view) ~= "table" or type(view.windows) ~= "table" then
    return nil
  end
  local active_win = view.active_window_id
  for _, win in ipairs(view.windows) do
    if win.window_id == active_win and win.focused_block_id and win.focused_block_id ~= "" then
      return win.focused_block_id
    end
  end
  local first = view.windows[1]
  if type(first) == "table" and first.focused_block_id and first.focused_block_id ~= "" then
    return first.focused_block_id
  end
  return nil
end

local function inspect_focused_block(ctx)
  local pids = {}
  local cwds = {}
  local seen_pid = {}
  local seen_cwd = {}
  local function add_pid(p)
    if type(p) == "number" and p > 0 then
      local key = tostring(math.floor(p))
      if not seen_pid[key] then
        seen_pid[key] = true
        table.insert(pids, key)
      end
    end
  end
  local function add_cwd(c)
    if type(c) == "string" and c ~= "" and not seen_cwd[c] then
      seen_cwd[c] = true
      table.insert(cwds, c)
    end
  end

  local ok_sid, sid = pcall(resolve_session_id, ctx)
  if not ok_sid or not sid or sid == "" then
    return pids, cwds
  end
  local bid = resolve_focused_block_id(ctx, sid)
  if not bid or bid == "" then
    return pids, cwds
  end

  local proc = rex.call("com.superlogical.terminal.process", {
    session_id = sid,
    block_id = bid,
    args = {},
  })
  if type(proc) == "table" then
    if type(proc.foreground) == "table" then
      add_pid(proc.foreground.pid)
      add_cwd(proc.foreground.cwd)
    end
    if type(proc.ancestors) == "table" then
      for _, anc in ipairs(proc.ancestors) do
        if type(anc) == "table" then
          add_pid(anc.pid)
          add_cwd(anc.cwd)
        end
      end
    end
    if type(proc.child) == "table" then
      add_pid(proc.child.pid)
      add_cwd(proc.child.cwd)
    end
  end

  local pwd_res = rex.call("com.superlogical.terminal.pwd", {
    session_id = sid,
    block_id = bid,
    args = {},
  })
  if type(pwd_res) == "table" then
    add_cwd(pwd_res.pwd)
  end

  return pids, cwds
end

local function append_source_args(cmd, pids, cwds)
  for _, pid in ipairs(pids) do
    table.insert(cmd, "--from-pid")
    table.insert(cmd, pid)
  end
  for _, cwd in ipairs(cwds) do
    table.insert(cmd, "--from-cwd")
    table.insert(cmd, cwd)
  end
end

local function normalize_commands(raw_commands)
  local list = raw_commands or DEFAULT_COMMANDS
  local out = {}
  for _, entry in ipairs(list) do
    if type(entry) == "string" then
      table.insert(out, {
        id = entry,
        text = entry,
        detail = entry,
        cmd = split_words(entry),
      })
    elseif type(entry) == "table" and entry.id then
      table.insert(out, {
        id = tostring(entry.id),
        text = tostring(entry.text or entry.id),
        detail = tostring(entry.detail or entry.id),
        cmd = type(entry.cmd) == "table" and entry.cmd or { tostring(entry.id) },
      })
    end
  end
  return out
end

function M.setup(opts)
  opts = opts or {}
  local path_setup = build_path_setup(opts.extra_path or DEFAULT_EXTRA_PATHS)
  local configured_commands = normalize_commands(opts.commands)

  local function exec_on_session(argv, exec_opts)
    local cmd = {
      "sh",
      "-c",
      path_setup .. '\nexec "$@"',
      "_",
    }
    for _, a in ipairs(argv) do
      table.insert(cmd, a)
    end
    local r, err = rex.exec.session(cmd, exec_opts)
    if r == nil then
      return nil, err
    end
    local out = r.output
    if out == nil then
      out = r.stdout or ""
    end
    return {
      ok = r.ok,
      code = r.code,
      output = out,
      stderr = r.stderr or "",
    }, nil
  end

  local function has_session_command(name)
    local r = exec_on_session({ "sh", "-c", 'command -v "$1" >/dev/null 2>&1', "_", name }, { timeout = 5 })
    return r ~= nil and r.ok
  end

  local function attach_command(address)
    if has_session_command("hc-rex-attach") then
      return { "hc-rex-attach", address }
    end
    if has_session_command("hc-rex") then
      return { "hc-rex", "attach", address }
    end
    return { "hc", "attach", address }
  end

  local function exec_session_json(argv, timeout)
    local r, err = exec_on_session(argv, { timeout = timeout or 15 })
    if r == nil then
      error("failed to run " .. tostring(argv[1]) .. ": " .. tostring(err), 0)
    end
    if not r.ok then
      local msg = trim(r.stderr ~= "" and r.stderr or r.output)
      if msg == "" then
        msg = tostring(argv[1]) .. " exited with code " .. tostring(r.code)
      end
      error(msg, 0)
    end
    local decoded, derr = rex.json.decode(r.output)
    if not decoded then
      error("failed to decode JSON from " .. tostring(argv[1]) .. ": " .. tostring(derr), 0)
    end
    return decoded
  end

  local function list_herdr_terminals()
    local decoded = exec_session_json({ "hc", "--json", "ls" }, 10)
    local terminals = decoded.terminals or {}
    table.sort(terminals, function(a, b)
      local ra, rb = status_rank(a.status), status_rank(b.status)
      if ra ~= rb then
        return ra < rb
      end
      return tostring(a.address or "") < tostring(b.address or "")
    end)
    return terminals
  end

  local function pick_herdr_terminal(prompt)
    local terminals = list_herdr_terminals()
    if #terminals == 0 then
      error("no live herdr-core terminals", 0)
    end

    local by_id = {}
    local items = {}
    for _, t in ipairs(terminals) do
      local addr = tostring(t.address or "")
      by_id[addr] = t
      local label = display_name(t)
      local detail_parts = {}
      if t.agent and t.agent ~= "" then
        table.insert(detail_parts, t.agent)
      end
      if t.cwd and t.cwd ~= "" then
        table.insert(detail_parts, t.cwd)
      end
      local item = {
        id = addr,
        text = label .. " [" .. addr .. "]",
        detail = table.concat(detail_parts, " - "),
      }
      if t.status and t.status ~= "" then
        item.tag = t.status
      end
      table.insert(items, item)
    end

    local chosen = rex.ui.pick({
      prompt = prompt or "Select herdr-core terminal",
      items = items,
    })
    if not chosen or chosen == "" then
      return nil
    end
    return by_id[chosen]
  end

  local function attach_flow(ctx, mode, prompt)
    if not has_exec_session() then
      local cmd = { "hc-rex", "pick" }
      local ok_sid, sid = pcall(resolve_session_id, ctx)
      if ok_sid and sid and sid ~= "" then
        table.insert(cmd, "--session")
        table.insert(cmd, sid)
      end
      if mode == "split" then
        table.insert(cmd, "--split")
        table.insert(cmd, "right")
        local bid = ok_sid and resolve_focused_block_id(ctx, sid) or nil
        if bid and bid ~= "" then
          table.insert(cmd, "--block")
          table.insert(cmd, bid)
        end
      end
      return M.open_block(ctx, "hc:pick", cmd, nil, "float")
    end
    local terminal = pick_herdr_terminal(prompt)
    if not terminal then
      return nil
    end
    local addr = tostring(terminal.address)
    return M.open_block(ctx, display_name(terminal) .. " [" .. addr .. "]", attach_command(addr), terminal.cwd, mode)
  end

  local function pick_launch_command()
    local items = {
      { id = "shell", text = "Shell", detail = "Target host default $SHELL" },
    }
    local by_id = {}
    for _, c in ipairs(configured_commands) do
      by_id[c.id] = c.cmd
      table.insert(items, { id = c.id, text = c.text, detail = c.detail })
    end
    table.insert(items, { id = "custom", text = "Custom command...", detail = "Enter command manually" })

    local chosen = rex.ui.pick({
      prompt = "Select command to launch",
      items = items,
    })
    if not chosen or chosen == "" then
      return nil
    end
    if chosen == "shell" then
      return {}
    end
    if chosen == "custom" then
      local raw = rex.ui.input({
        prompt = "Command to run (blank for shell)",
      })
      if raw == nil then
        return nil
      end
      return split_words(trim(raw))
    end
    return by_id[chosen] or { chosen }
  end

  rex.action({
    name = "herdr_attach_window",
    title = "Herdr: Attach in New Window",
    run = function(ctx)
      return attach_flow(ctx, "window", "Attach herdr-core terminal (new window)")
    end,
  })

  rex.action({
    name = "herdr_attach_split",
    title = "Herdr: Attach in Split",
    run = function(ctx)
      return attach_flow(ctx, "split", "Attach herdr-core terminal (split right)")
    end,
  })

  rex.action({
    name = "herdr_watch",
    title = "Herdr: Open Status Watch",
    run = function(ctx)
      return M.open_block(ctx, "hc:watch", { "hc-rex-watch" }, nil, "window")
    end,
  })

  rex.action({
    name = "herdr_new",
    title = "Herdr: New Terminal",
    run = function(ctx)
      local input = rex.ui.input({
        prompt = "Command for new herdr-core terminal (blank for shell)",
      })
      if input == nil then
        return nil
      end
      local words = split_words(trim(input))
      if not has_exec_session() then
        local cmd = { "hc-rex", "new", "--here" }
        if #words > 0 then
          table.insert(cmd, "--")
          for _, w in ipairs(words) do
            table.insert(cmd, w)
          end
        end
        return M.open_block(ctx, "hc:new", cmd, nil, "float")
      end

      local cmd
      if #words > 0 then
        cmd = { "hc", "--json", "run", "--bg" }
        for _, w in ipairs(words) do
          table.insert(cmd, w)
        end
      else
        cmd = { "sh", "-c", 'exec hc --json run --bg "${SHELL:-/bin/sh}"' }
      end
      local decoded = exec_session_json(cmd, 15)
      if not decoded or not decoded.address then
        error("unexpected hc run output", 0)
      end
      return M.open_block(
        ctx,
        display_name(decoded) .. " [" .. tostring(decoded.address) .. "]",
        attach_command(tostring(decoded.address)),
        decoded.cwd,
        "float"
      )
    end,
  })

  rex.action({
    name = "herdr_new_here",
    title = "Herdr: New Terminal Here",
    run = function(ctx)
      local launch_cmd = pick_launch_command()
      if launch_cmd == nil then
        return nil
      end
      local sid = resolve_session_id(ctx)
      local bid = resolve_focused_block_id(ctx, sid)
      if not bid or bid == "" then
        error("no focused terminal block", 0)
      end
      local line = "hc-rex new --here"
      if #launch_cmd > 0 then
        local parts = {}
        for _, w in ipairs(launch_cmd) do
          table.insert(parts, shell_quote(w))
        end
        line = line .. " -- " .. table.concat(parts, " ")
      end
      local res, err = rex.call("com.superlogical.terminal.write", {
        session_id = sid,
        block_id = bid,
        args = { data = line .. "\r" },
      })
      if not res then
        error("terminal.write failed: " .. tostring(err), 0)
      end
      return res
    end,
  })

  rex.action({
    name = "herdr_worktree_new",
    title = "Herdr: New Worktree",
    run = function(ctx)
      local pids, cwds = inspect_focused_block(ctx)
      if not has_exec_session() then
        local cmd = { "hc-rex", "wt-new" }
        local ok_sid, sid = pcall(resolve_session_id, ctx)
        if ok_sid and sid and sid ~= "" then
          table.insert(cmd, "--session")
          table.insert(cmd, sid)
        end
        append_source_args(cmd, pids, cwds)
        return M.open_block(ctx, "hc:wt-new", cmd, nil, "float")
      end
      if not has_session_command("hc-rex") then
        error("hc-rex is not installed on the target host", 0)
      end

      local resolve_cmd = { "hc-rex", "wt-resolve", "--json" }
      append_source_args(resolve_cmd, pids, cwds)
      local repo = exec_session_json(resolve_cmd, 15)
      if not repo or not repo.path or repo.path == "" then
        error("failed to resolve git repository from current tab", 0)
      end

      local branch = rex.ui.input({
        prompt = "Branch name for new worktree (" .. (repo.name or repo.path) .. ")",
      })
      if branch == nil then
        return nil
      end
      branch = trim(branch)
      if branch == "" then
        return nil
      end

      local launch_cmd = pick_launch_command()
      if launch_cmd == nil then
        return nil
      end

      local cmd = { "hc-rex", "wt-new", "--json", repo.path, branch }
      if #launch_cmd > 0 then
        table.insert(cmd, "--")
        for _, w in ipairs(launch_cmd) do
          table.insert(cmd, w)
        end
      end
      local created = exec_session_json(cmd, 30)
      if not created or not created.address then
        error("unexpected hc-rex wt-new output", 0)
      end
      local wt_name = created.worktree and created.worktree:match("([^/]+)$") or nil
      local win_label = display_name(created) .. " [" .. tostring(created.address) .. "]"
      if wt_name and wt_name ~= "" then
        win_label = wt_name .. ": " .. win_label
      end
      return M.open_block(
        ctx,
        win_label,
        attach_command(tostring(created.address)),
        created.cwd,
        "window"
      )
    end,
  })

  rex.action({
    name = "herdr_worktree_remove",
    title = "Herdr: Remove Current Worktree & Stop Session",
    run = function(ctx)
      local pids, cwds = inspect_focused_block(ctx)
      if not has_exec_session() then
        local cmd = { "hc-rex", "wt-rm" }
        append_source_args(cmd, pids, cwds)
        return M.open_block(ctx, "hc:wt-rm", cmd, nil, "float")
      end
      if not has_session_command("hc-rex") then
        error("hc-rex is not installed on the target host", 0)
      end

      local resolve_cmd = { "hc-rex", "wt-resolve", "--worktree", "--json" }
      append_source_args(resolve_cmd, pids, cwds)
      local wt = exec_session_json(resolve_cmd, 15)
      if not wt or not wt.worktree or wt.worktree == "" then
        error("current tab is not in a herdr worktree", 0)
      end

      local confirm_items
      if wt.dirty then
        confirm_items = {
          { id = "cancel", text = "Cancel", detail = "Keep worktree (has uncommitted changes)" },
          {
            id = "force",
            text = "Force remove " .. wt.id,
            detail = "DISCARD uncommitted changes, stop session(s), remove worktree & delete merged branch",
          },
        }
      else
        confirm_items = {
          {
            id = "remove",
            text = "Remove " .. wt.id,
            detail = "Stop session(s), remove worktree & delete merged branch",
          },
          { id = "cancel", text = "Cancel", detail = "Do nothing" },
        }
      end

      local decision = rex.ui.pick({
        prompt = "Confirm removal of " .. wt.id,
        items = confirm_items,
      })
      if decision ~= "remove" and decision ~= "force" then
        return nil
      end

      local cmd = { "hc-rex", "wt-rm", "--json" }
      if decision == "force" then
        table.insert(cmd, "--force")
      end
      table.insert(cmd, wt.worktree)
      return exec_session_json(cmd, 30)
    end,
  })

  if opts.bindings ~= false then
    local prefix = opts.prefix or "ctrl+g"
    local defaults = {
      herdr_attach_window = prefix .. ">h",
      herdr_attach_split = prefix .. ">s",
      herdr_watch = prefix .. ">w",
      herdr_new = prefix .. ">n",
      herdr_new_here = prefix .. ">shift+n",
      herdr_worktree_new = prefix .. ">t",
      herdr_worktree_remove = prefix .. ">x",
    }
    local overrides = type(opts.bindings) == "table" and opts.bindings or {}
    local order = {
      "herdr_attach_window",
      "herdr_attach_split",
      "herdr_watch",
      "herdr_new",
      "herdr_new_here",
      "herdr_worktree_new",
      "herdr_worktree_remove",
    }
    for _, action in ipairs(order) do
      local key = overrides[action]
      if key == nil then
        key = defaults[action]
      end
      if type(key) == "string" and key ~= "" then
        rex.bind(key, action)
      end
    end
  end
end

return M
