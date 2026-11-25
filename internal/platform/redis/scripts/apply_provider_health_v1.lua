-- Media2API Provider Health Projection protocol v1.
-- KEYS[1] is the health epoch; remaining keys are one Channel/Credential
-- target, or both targets for RECOVERED.
if (#KEYS ~= 2 and #KEYS ~= 3) or #ARGV ~= 12 or ARGV[1] ~= "1" then
    return {"INVALID_ARGUMENT", "0"}
end

local mode = ARGV[2]
local expected_generation = ARGV[3]
local sequence = tonumber(ARGV[4])
local signal = ARGV[5]
local retry_after_ms = tonumber(ARGV[6])
local occurred_at_ms = tonumber(ARGV[7])
local base_cooldown_ms = tonumber(ARGV[8])
local maximum_cooldown_ms = tonumber(ARGV[9])
local maximum_retry_after_ms = tonumber(ARGV[10])
local failure_window_ms = tonumber(ARGV[11])
local state_ttl_ms = tonumber(ARGV[12])
if (mode ~= "STEADY" and mode ~= "REBUILD") or not sequence or sequence < 1 or
    not retry_after_ms or retry_after_ms < 0 or not occurred_at_ms or occurred_at_ms < 1 or
    not base_cooldown_ms or base_cooldown_ms < 0 or not maximum_cooldown_ms or maximum_cooldown_ms < base_cooldown_ms or
    not maximum_retry_after_ms or maximum_retry_after_ms < base_cooldown_ms or
    not failure_window_ms or failure_window_ms < 1 or not state_ttl_ms or state_ttl_ms < maximum_cooldown_ms then
    return {"INVALID_ARGUMENT", "0"}
end
if signal ~= "RECOVERED" and signal ~= "RATE_LIMITED" and signal ~= "AUTHENTICATION" and
    signal ~= "TRANSPORT" and signal ~= "PROVIDER" and signal ~= "INTERNAL" then
    return {"INVALID_ARGUMENT", "0"}
end
if (signal == "RECOVERED" and (#KEYS ~= 3 or retry_after_ms ~= 0)) or
    (signal ~= "RECOVERED" and #KEYS ~= 2) then
    return {"INVALID_ARGUMENT", "0"}
end

local redis_time = redis.call("TIME")
local now_ms = tonumber(redis_time[1]) * 1000 + math.floor(tonumber(redis_time[2]) / 1000)
if redis.call("TYPE", KEYS[1])["ok"] ~= "hash" or redis.call("HLEN", KEYS[1]) ~= 4 or
    redis.call("HGET", KEYS[1], "schema_version") ~= ARGV[1] then
    return {"EPOCH_NOT_READY", tostring(now_ms)}
end
local epoch_state = redis.call("HGET", KEYS[1], "state")
local generation = redis.call("HGET", KEYS[1], "generation")
if (mode == "STEADY" and epoch_state ~= "READY") or
    (mode == "REBUILD" and (epoch_state ~= "REBUILDING" or generation ~= expected_generation)) then
    return {"EPOCH_NOT_READY", tostring(now_ms)}
end

local existing = {}
for index = 2, #KEYS do
    local key_type = redis.call("TYPE", KEYS[index])["ok"]
    if key_type ~= "none" and key_type ~= "hash" then
        return {"CORRUPT_PROJECTION", tostring(now_ms), tostring(index - 1)}
    end
    if key_type == "hash" then
        if redis.call("HLEN", KEYS[index]) ~= 6 or redis.call("PTTL", KEYS[index]) < 0 or
            redis.call("HGET", KEYS[index], "schema_version") ~= ARGV[1] then
            return {"CORRUPT_PROJECTION", tostring(now_ms), tostring(index - 1)}
        end
        local last_sequence = tonumber(redis.call("HGET", KEYS[index], "last_sequence"))
        local failures = tonumber(redis.call("HGET", KEYS[index], "consecutive_failures"))
        local cooldown_until_ms = tonumber(redis.call("HGET", KEYS[index], "cooldown_until_ms"))
        local existing_signal = redis.call("HGET", KEYS[index], "signal")
        local updated_at_ms = tonumber(redis.call("HGET", KEYS[index], "updated_at_ms"))
        if not last_sequence or last_sequence < 1 or not failures or failures < 0 or
            not cooldown_until_ms or cooldown_until_ms < 0 or not updated_at_ms or updated_at_ms < 1 or
            (existing_signal ~= "RECOVERED" and existing_signal ~= "RATE_LIMITED" and existing_signal ~= "AUTHENTICATION" and
             existing_signal ~= "TRANSPORT" and existing_signal ~= "PROVIDER" and existing_signal ~= "INTERNAL") then
            return {"CORRUPT_PROJECTION", tostring(now_ms), tostring(index - 1)}
        end
        existing[index] = {last_sequence, failures, cooldown_until_ms, existing_signal, updated_at_ms}
    end
end

local changed = 0
for index = 2, #KEYS do
    local prior = existing[index]
    if not prior or sequence > prior[1] then
        local failures = 0
        local cooldown_until_ms = 0
        if signal ~= "RECOVERED" then
            failures = 1
            if prior and prior[4] ~= "RECOVERED" and occurred_at_ms >= prior[5] and
                occurred_at_ms - prior[5] <= failure_window_ms then
                failures = prior[2] + 1
            end
            local cooldown_ms = base_cooldown_ms
            for count = 2, failures do
                if cooldown_ms >= maximum_cooldown_ms then
                    cooldown_ms = maximum_cooldown_ms
                    break
                end
                cooldown_ms = math.min(cooldown_ms * 2, maximum_cooldown_ms)
            end
            cooldown_ms = math.max(cooldown_ms, math.min(retry_after_ms, maximum_retry_after_ms))
            if cooldown_ms > 0 then
                cooldown_until_ms = occurred_at_ms + cooldown_ms
            end
        end
        redis.call("DEL", KEYS[index])
        redis.call("HSET", KEYS[index],
            "schema_version", ARGV[1],
            "last_sequence", ARGV[4],
            "consecutive_failures", tostring(failures),
            "cooldown_until_ms", tostring(cooldown_until_ms),
            "signal", signal,
            "updated_at_ms", ARGV[7])
        redis.call("PEXPIRE", KEYS[index], state_ttl_ms)
        changed = changed + 1
    end
end
if changed == 0 then
    return {"STALE", tostring(now_ms)}
end
return {"APPLIED", tostring(now_ms), tostring(changed)}
