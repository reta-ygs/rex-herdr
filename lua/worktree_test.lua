local function quote(s)
  return "'" .. s:gsub("'", "'\\''") .. "'"
end

local function run(cmd)
  local quoted = {}
  for i, arg in ipairs(cmd) do
    quoted[i] = quote(arg)
  end
  local pipe = assert(io.popen(table.concat(quoted, " ") .. " 2>&1"))
  local output = pipe:read("*a")
  assert(pipe:close(), output)
  return output
end

local function test(modern)
  local action, selected, created
  local help = modern and "  -fetch\n  -no-fetch\n" or ""
  rex = {
    set = function() error("setup must not enable resume by default") end,
    action = function(a)
      if a.name == "herdr_worktree_new" then action = a.run end
    end,
    call = function(method)
      if method == "session.attach" then return { client_id = "caller" } end
      if method == "session.focus_block" then return {} end
    end,
    layout = { block = function(b) return b end },
    ui = {
      input = function() return "topic" end,
      pick = function(q) return q.items[1].id end,
    },
    client = { queue = function(name, args)
      assert(name == "session.select" and args.window_id == "new" and args.session_id == "session")
      selected = true
    end },
    session = {
      new_window = function() return { window_id = "new", block_ids = {"pane"} } end,
      new_layer = function(req) return req.layout.options.command end,
    },
    json = { decode = function(x) return x end },
    exec = { session = function(cmd)
      if cmd[6] == "wt-resolve" then
        assert((cmd[8] == "--fetch") == modern)
        return { ok = true, output = { path = "/repo" } }
      elseif cmd[6] == "wt-new" then
        assert((cmd[8] == "--no-fetch") == modern)
        created = true
        return { ok = true, output = { address = "addr" } }
      end
      return { ok = true, output = cmd[7]:find("wt-resolve", 1, true) and help or "" }
    end },
  }
  dofile("lua/rex_herdr.lua").setup({ bindings = false })
  local ctx = { session_id = "session", block_id = "old" }
  action(ctx)
  assert(created and selected)
  rex.exec = nil
  local cmd = action(ctx)
  if arg[1] then
    local expected = arg[1] == "modern"
    local actual = run({"sh", "-c", "hc-rex wt-resolve --help 2>&1 && hc-rex wt-new --help 2>&1"})
    assert((actual:find("  -fetch\n", 1, true) ~= nil) == expected)
    assert((actual:find("  -no-fetch\n", 1, true) ~= nil) == expected)
    table.insert(cmd, "--help")
    table.insert(cmd, 2, "-x")
    local trace = run(cmd)
    assert(trace:find("Usage of hc-rex wt-new", 1, true))
    assert((trace:find("exec hc-rex wt-new --client caller", 1, true) ~= nil) == expected)
  end
end

test(false)
test(true)

local rule
rex = {
  match = { id = {} },
  set = function(name, config)
    assert(name == "resume.trust.hc-rex-attach")
    rule = config
  end,
}
local herdr = dofile("lua/rex_herdr.lua")
assert(rule == nil)
herdr.enable_attach_resume()
assert(rule.detect and #rule.command == 2)
assert(rule.command[1] == "hc-rex-attach" and rule.command[2] == rex.match.id)
