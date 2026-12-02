-- Fixed-window counter.
-- KEYS[1] = counter key
-- ARGV[1] = limit, ARGV[2] = window in ms
-- Returns {allowed, remaining, reset_ms, retry_after_ms}.
local limit = tonumber(ARGV[1])
local window = tonumber(ARGV[2])

local count = tonumber(redis.call("GET", KEYS[1]) or "0")
if count >= limit then
  local ttl = redis.call("PTTL", KEYS[1])
  if ttl < 0 then
    redis.call("PEXPIRE", KEYS[1], window)
    ttl = window
  end
  return {0, 0, ttl, ttl}
end

count = redis.call("INCR", KEYS[1])
local ttl = redis.call("PTTL", KEYS[1])
if ttl < 0 then
  redis.call("PEXPIRE", KEYS[1], window)
  ttl = window
end
return {1, limit - count, ttl, 0}
