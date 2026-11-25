-- Media2API enqueue protocol v1. All keys must share one scheduling-domain hash tag.
if #KEYS ~= 10 or #ARGV ~= 8 then
    return {"INVALID_ARGUMENT", "0"}
end

local redis_time = redis.call("TIME")
local now_ms = tonumber(redis_time[1]) * 1000 + math.floor(tonumber(redis_time[2]) / 1000)

if ARGV[1] ~= "1" then
    return {"UNSUPPORTED_SCHEMA", tostring(now_ms)}
end
if not string.match(ARGV[4], "^%d+$") or not string.match(ARGV[7], "^%d+$") or not string.match(ARGV[8], "^[1-9][0-9]*$") then
    return {"INVALID_ARGUMENT", tostring(now_ms)}
end

local priority = tonumber(ARGV[7])
local available_at_ms = tonumber(ARGV[8])
if priority < 0 or priority > 3 or math.floor(priority) ~= priority or available_at_ms < 1 or math.floor(available_at_ms) ~= available_at_ms then
    return {"INVALID_ARGUMENT", tostring(now_ms)}
end

local function canonical_decimal(value)
    local canonical = string.gsub(value, "^0+", "")
    if canonical == "" then
        return "0"
    end
    return canonical
end

local function compare_decimal(left, right)
    left = canonical_decimal(left)
    right = canonical_decimal(right)
    if string.len(left) < string.len(right) then
        return -1
    end
    if string.len(left) > string.len(right) then
        return 1
    end
    if left < right then
        return -1
    end
    if left > right then
        return 1
    end
    return 0
end

local work_type = redis.call("TYPE", KEYS[1])["ok"]
if work_type ~= "none" and work_type ~= "hash" then
    return {"CORRUPT_PROJECTION", tostring(now_ms)}
end
local current_version = redis.call("HGET", KEYS[1], "job_version")
local result_code = nil
if current_version then
    local current_outbox = redis.call("HGET", KEYS[1], "outbox_id")
    local current_job = redis.call("HGET", KEYS[1], "job_id")
    local current_tenant = redis.call("HGET", KEYS[1], "tenant_id")
    if not current_outbox or not current_job or not current_tenant then
        return {"CORRUPT_PROJECTION", tostring(now_ms)}
    end
    if current_job ~= ARGV[3] or current_tenant ~= ARGV[5] then
        return {"IDENTITY_CONFLICT", tostring(now_ms)}
    end

    local version_order = compare_decimal(ARGV[4], current_version)
    if version_order < 0 then
        return {"STALE", tostring(now_ms)}
    end
    if version_order == 0 then
        if ARGV[2] == current_outbox then
            result_code = "DUPLICATE"
        end
        if not result_code and ARGV[2] < current_outbox then
            return {"STALE", tostring(now_ms)}
        end
    end
end

redis.call("ZREM", KEYS[2], ARGV[3])
for index = 7, 10 do
    redis.call("ZREM", KEYS[index], ARGV[3])
    if redis.call("ZCARD", KEYS[index]) == 0 then
        redis.call("ZREM", KEYS[index - 4], ARGV[5])
    end
end

-- Rebuild the Hash exactly so a duplicate delivery repairs missing queue
-- indexes and removes fields that are not part of the Work Item contract.
redis.call("DEL", KEYS[1])
redis.call("HSET", KEYS[1],
    "schema_version", ARGV[1],
    "outbox_id", ARGV[2],
    "job_id", ARGV[3],
    "job_version", canonical_decimal(ARGV[4]),
    "tenant_id", ARGV[5],
    "action", ARGV[6],
    "priority", ARGV[7],
    "available_at", ARGV[8])

if available_at_ms <= now_ms then
    local tenant_key_index = 7 + priority
    local tenants_key_index = 3 + priority
    redis.call("ZADD", KEYS[tenant_key_index], available_at_ms, ARGV[3])
    redis.call("ZADD", KEYS[tenants_key_index], "NX", now_ms, ARGV[5])
    if result_code then
        return {result_code, tostring(now_ms)}
    end
    return {"ENQUEUED_READY", tostring(now_ms)}
end

redis.call("ZADD", KEYS[2], available_at_ms, ARGV[3])
if result_code then
    return {result_code, tostring(now_ms)}
end
return {"ENQUEUED_DELAYED", tostring(now_ms)}
