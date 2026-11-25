-- Media2API privileged remote-permit restoration protocol v1.
-- KEYS[1] is the scheduler epoch; KEYS[2..] are permit sets.
-- Unlike ordinary acquisition, restoration mirrors durable active Attempts
-- and therefore repairs partial membership without applying capacity limits.
if #KEYS < 2 or #KEYS > 9 or #ARGV ~= 3 or ARGV[1] ~= "3" or ARGV[2] == "" then
    return {"INVALID_ARGUMENT", "0"}
end

local redis_time = redis.call("TIME")
local now_ms = tonumber(redis_time[1]) * 1000 + math.floor(tonumber(redis_time[2]) / 1000)
local attempt_id = ARGV[3]
if string.len(attempt_id) ~= 26 or not string.match(attempt_id, "^[0-9A-HJKMNP-TV-Z]+$") then
    return {"INVALID_ARGUMENT", tostring(now_ms)}
end
if redis.call("TYPE", KEYS[1])["ok"] ~= "hash" or redis.call("HLEN", KEYS[1]) ~= 4 or
    redis.call("HGET", KEYS[1], "schema_version") ~= ARGV[1] or
    redis.call("HGET", KEYS[1], "generation") ~= ARGV[2] then
    return {"EPOCH_NOT_READY", tostring(now_ms)}
end
local state = redis.call("HGET", KEYS[1], "state")
if state ~= "REBUILDING" then
    return {"EPOCH_NOT_READY", tostring(now_ms)}
end

local held_count = 0
for index = 2, #KEYS do
    local permit_type = redis.call("TYPE", KEYS[index])["ok"]
    if permit_type ~= "none" and permit_type ~= "set" then
        return {"CORRUPT_PERMIT", tostring(now_ms), tostring(index - 1)}
    end
    if redis.call("PTTL", KEYS[index]) >= 0 then
        return {"CORRUPT_PERMIT", tostring(now_ms), tostring(index - 1)}
    end
    held_count = held_count + redis.call("SISMEMBER", KEYS[index], attempt_id)
end

for index = 2, #KEYS do
    redis.call("SADD", KEYS[index], attempt_id)
end
if held_count == #KEYS - 1 then
    return {"RESTORED_EXISTING", tostring(now_ms)}
end
if held_count == 0 then
    return {"RESTORED_NEW", tostring(now_ms)}
end
return {"RESTORED_PARTIAL", tostring(now_ms)}
