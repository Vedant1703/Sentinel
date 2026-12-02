-- Sliding-window counter (Cloudflare-style approximation).
-- Keeps the counts of the current and previous fixed windows in one hash and
-- weights the previous count by how much of it still overlaps the sliding
-- window. O(1) memory per key, unlike a sliding log.
-- KEYS[1] = hash key
-- ARGV[1] = limit, ARGV[2] = window in ms
-- Returns {allowed, remaining, reset_ms, retry_after_ms}.
local limit = tonumber(ARGV[1])
local window = tonumber(ARGV[2])

local t = redis.call("TIME")
local now = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
local idx = math.floor(now / window)
local offset = now - idx * window

local data = redis.call("HMGET", KEYS[1], "idx", "curr", "prev")
local stored = tonumber(data[1])
local curr = tonumber(data[2]) or 0
local prev = tonumber(data[3]) or 0

if stored == nil or stored < idx - 1 then
  curr, prev = 0, 0
elseif stored == idx - 1 then
  prev, curr = curr, 0
end

local weight = (window - offset) / window
local estimate = prev * weight + curr
local until_window_end = window - offset

if estimate + 1 > limit then
  local retry
  if curr + 1 > limit or prev == 0 then
    retry = until_window_end
  else
    -- Wait until prev * weight' + curr + 1 <= limit.
    local needed_weight = (limit - curr - 1) / prev
    retry = math.ceil(window - offset - needed_weight * window)
    if retry < 1 then retry = 1 end
  end
  return {0, 0, until_window_end, retry}
end

curr = curr + 1
redis.call("HSET", KEYS[1], "idx", idx, "curr", curr, "prev", prev)
redis.call("PEXPIRE", KEYS[1], window * 2)
local remaining = math.floor(limit - (prev * weight + curr))
if remaining < 0 then remaining = 0 end
return {1, remaining, until_window_end, 0}
