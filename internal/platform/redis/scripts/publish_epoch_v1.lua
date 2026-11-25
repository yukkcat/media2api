-- Shared scheduler (v2) / provider health (v1) epoch publish protocol v1.
if #KEYS ~= 1 or #ARGV ~= 2 or (ARGV[1] ~= "1" and ARGV[1] ~= "3") or ARGV[2] == "" then
    return {"INVALID_ARGUMENT", "0"}
end

local redis_time = redis.call("TIME")
local now_ms = tonumber(redis_time[1]) * 1000 + math.floor(tonumber(redis_time[2]) / 1000)
local schema_version = redis.call("HGET", KEYS[1], "schema_version")
local state = redis.call("HGET", KEYS[1], "state")
local generation = redis.call("HGET", KEYS[1], "generation")
if redis.call("HLEN", KEYS[1]) ~= 4 or not schema_version or not state or not generation then
    return {"EPOCH_MISSING", tostring(now_ms)}
end
if schema_version ~= ARGV[1] or state ~= "REBUILDING" or generation ~= ARGV[2] then
    return {"GENERATION_MISMATCH", tostring(now_ms)}
end

redis.call("HSET", KEYS[1], "state", "READY", "changed_at_ms", tostring(now_ms))
return {"EPOCH_READY", tostring(now_ms)}
