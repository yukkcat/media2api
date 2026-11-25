-- Media2API action-lease renewal protocol v1.
if #KEYS ~= 2 or #ARGV ~= 3 then
    return {"INVALID_ARGUMENT", "0"}
end

local redis_time = redis.call("TIME")
local now_ms = tonumber(redis_time[1]) * 1000 + math.floor(tonumber(redis_time[2]) / 1000)
local base = string.gsub(KEYS[1], ":active$", "")
if base == KEYS[1] or KEYS[2] ~= base .. ":lease:" .. ARGV[1] then
    return {"INVALID_ARGUMENT", tostring(now_ms)}
end
if not string.match(ARGV[3], "^[1-9][0-9]*$") then
    return {"INVALID_ARGUMENT", tostring(now_ms)}
end
if string.len(ARGV[1]) ~= 26 or not string.match(ARGV[1], "^[0-9A-HJKMNP-TV-Z]+$") or string.len(ARGV[2]) ~= 43 then
    return {"INVALID_ARGUMENT", tostring(now_ms)}
end
local duration_ms = tonumber(ARGV[3])
if not duration_ms or duration_ms > 600000 then
    return {"INVALID_ARGUMENT", tostring(now_ms)}
end

local lease_type = redis.call("TYPE", KEYS[2])["ok"]
if lease_type ~= "none" and lease_type ~= "string" then
    return {"CORRUPT_LEASE", tostring(now_ms)}
end
if redis.call("GET", KEYS[2]) ~= ARGV[2] or not redis.call("ZSCORE", KEYS[1], ARGV[1]) then
    return {"LEASE_LOST", tostring(now_ms)}
end
redis.call("SET", KEYS[2], ARGV[2], "PX", duration_ms)
local deadline_ms = now_ms + duration_ms
redis.call("ZADD", KEYS[1], deadline_ms, ARGV[1])
return {"RENEWED", tostring(now_ms), tostring(deadline_ms)}
