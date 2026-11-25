-- Media2API remote-permit protocol v1. Permit sets intentionally have no TTL.
-- KEYS[1] is the scheduler epoch; KEYS[2..] are permit sets.
if #KEYS < 2 or #KEYS > 9 or #ARGV ~= #KEYS then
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
local held_count = 0
for index = 2, #KEYS do
    local permit_type = redis.call("TYPE", KEYS[index])["ok"]
    if permit_type ~= "none" and permit_type ~= "set" then
        return {"CORRUPT_PERMIT", tostring(now_ms), tostring(index - 1)}
    end
    local ttl = redis.call("PTTL", KEYS[index])
    if ttl >= 0 then
        return {"CORRUPT_PERMIT", tostring(now_ms), tostring(index - 1)}
    end
    if ARGV[index] ~= "0" and not string.match(ARGV[index], "^[1-9][0-9]*$") then
        return {"INVALID_ARGUMENT", tostring(now_ms)}
    end
    local limit = tonumber(ARGV[index])
    if not limit or limit > 1000000 then
        return {"INVALID_ARGUMENT", tostring(now_ms)}
    end
    local held = redis.call("SISMEMBER", KEYS[index], ARGV[1])
    held_count = held_count + held
end

local permit_count = #KEYS - 1
if held_count > 0 and held_count < permit_count then
    return {"CORRUPT_PERMIT", tostring(now_ms), "0"}
end
if held_count == permit_count then
    return {"ACQUIRED_EXISTING", tostring(now_ms)}
end

for index = 2, #KEYS do
    local limit = tonumber(ARGV[index])
    if limit > 0 and redis.call("SCARD", KEYS[index]) >= limit then
        return {"CAPACITY_EXHAUSTED", tostring(now_ms), tostring(index - 1)}
    end
end

for index = 2, #KEYS do
    redis.call("SADD", KEYS[index], ARGV[1])
end
return {"ACQUIRED_NEW", tostring(now_ms)}
