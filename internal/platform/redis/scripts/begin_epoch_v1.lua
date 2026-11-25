-- Shared scheduler (v2) / provider health (v1) epoch begin protocol v1.
if #KEYS ~= 1 or #ARGV ~= 2 or (ARGV[1] ~= "1" and ARGV[1] ~= "3") or ARGV[2] == "" then
    return {"INVALID_ARGUMENT", "0"}
end

local redis_time = redis.call("TIME")
local now_ms = tonumber(redis_time[1]) * 1000 + math.floor(tonumber(redis_time[2]) / 1000)
redis.call("DEL", KEYS[1])
redis.call("HSET", KEYS[1],
    "schema_version", ARGV[1],
    "state", "REBUILDING",
    "generation", ARGV[2],
    "changed_at_ms", tostring(now_ms))
return {"REBUILD_STARTED", tostring(now_ms)}
