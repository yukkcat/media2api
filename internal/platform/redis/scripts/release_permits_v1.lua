-- Media2API remote-permit release protocol v1. Repeating this script is safe.
-- KEYS[1] is the scheduler epoch; KEYS[2..] are permit sets.
if #KEYS < 2 or #KEYS > 9 or #ARGV ~= 1 then
    return {"INVALID_ARGUMENT", "0"}
end

local redis_time = redis.call("TIME")
local now_ms = tonumber(redis_time[1]) * 1000 + math.floor(tonumber(redis_time[2]) / 1000)
if string.len(ARGV[1]) ~= 26 or not string.match(ARGV[1], "^[0-9A-HJKMNP-TV-Z]+$") then
    return {"INVALID_ARGUMENT", tostring(now_ms)}
end
if redis.call("TYPE", KEYS[1])["ok"] ~= "hash" then
    return {"EPOCH_NOT_READY", tostring(now_ms)}
end
local epoch_generation = redis.call("HGET", KEYS[1], "generation")
local epoch_changed_at = redis.call("HGET", KEYS[1], "changed_at_ms")
if redis.call("HLEN", KEYS[1]) ~= 4 or redis.call("HGET", KEYS[1], "schema_version") ~= "3" or
    redis.call("HGET", KEYS[1], "state") ~= "READY" or not epoch_generation or
    string.len(epoch_generation) == 0 or string.len(epoch_generation) > 128 or
    not string.match(epoch_changed_at or "", "^[1-9][0-9]*$") then
    return {"EPOCH_NOT_READY", tostring(now_ms)}
end
for index = 2, #KEYS do
    local permit_type = redis.call("TYPE", KEYS[index])["ok"]
    if permit_type ~= "none" and permit_type ~= "set" then
        return {"CORRUPT_PERMIT", tostring(now_ms), tostring(index - 1)}
    end
    local ttl = redis.call("PTTL", KEYS[index])
    if ttl >= 0 then
        return {"CORRUPT_PERMIT", tostring(now_ms), tostring(index - 1)}
    end
end

-- Validate the complete permit vector before changing any membership. A
-- corrupt later dimension must not partially release an active Attempt.
for index = 2, #KEYS do
    redis.call("SREM", KEYS[index], ARGV[1])
    if redis.call("SCARD", KEYS[index]) == 0 then
        redis.call("DEL", KEYS[index])
    end
end
return {"RELEASED", tostring(now_ms)}
