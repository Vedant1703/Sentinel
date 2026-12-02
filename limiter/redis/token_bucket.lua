-- Token bucket: holds up to `limit` tokens and refills at limit/window.
-- Allows short bursts up to the bucket size while enforcing the average rate.
-- KEYS[1] = hash key
-- ARGV[1] = limit (bucket capacity), ARGV[2] = window in ms
-- Returns {allowed, remaining, reset_ms, retry_after_ms}.
local capacity = tonumber(ARGV[1])
local window = tonumber(ARGV[2])
local rate = capacity / window -- tokens per ms

local t = redis.call("TIME")
local now = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)

local data = redis.call("HMGET", KEYS[1], "tokens", "ts")
local tokens = tonumber(data[1]) or capacity
local ts = tonumber(data[2]) or now

local elapsed = now - ts
if elapsed < 0 then elapsed = 0 end
tokens = math.min(capacity, tokens + elapsed * rate)

local allowed = 0
local retry = 0
if tokens >= 1 then
  tokens = tokens - 1
  allowed = 1
else
  retry = math.ceil((1 - tokens) / rate)
end

redis.call("HSET", KEYS[1], "tokens", tokens, "ts", now)
redis.call("PEXPIRE", KEYS[1], window)
local reset = math.ceil((capacity - tokens) / rate)
return {allowed, math.floor(tokens), reset, retry}
