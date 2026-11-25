-- Media2API action-lease delay protocol v1. It is an execution-yield helper;
-- durable retries must already have been recorded in PostgreSQL.
if #KEYS ~= 4 or #ARGV ~= 6 then
    return {"INVALID_ARGUMENT", "0"}
end

local redis_time = redis.call("TIME")
local now_ms = tonumber(redis_time[1]) * 1000 + math.floor(tonumber(redis_time[2]) / 1000)
local available_at_ms = tonumber(ARGV[6])
local base = string.gsub(KEYS[1], ":work:[^:]+$", "")
if base == KEYS[1] or KEYS[2] ~= base .. ":active" or KEYS[3] ~= base .. ":delayed" or
    KEYS[4] ~= base .. ":lease:" .. ARGV[2] or ARGV[1] ~= "1" or
    not string.match(ARGV[6], "^[1-9][0-9]*$") then
    return {"INVALID_ARGUMENT", tostring(now_ms)}
end
if available_at_ms <= now_ms then
    available_at_ms = now_ms + 1
end

local function tenants_key(priority)
    return base .. ":ready:tenants:p" .. priority
end

local function tenant_key(tenant_id, priority)
    return base .. ":ready:" .. tenant_id .. ":p" .. priority
end

local function valid_ulid(value)
    return value and string.len(value) == 26 and string.match(value, "^[0-9A-HJKMNP-TV-Z]+$") ~= nil
end

if not valid_ulid(ARGV[2]) or not valid_ulid(ARGV[3]) or not string.match(ARGV[4], "^[1-9][0-9]*$") or string.len(ARGV[5]) ~= 43 then
    return {"INVALID_ARGUMENT", tostring(now_ms)}
end

local function read_work()
    if redis.call("TYPE", KEYS[1])["ok"] ~= "hash" then
        return nil
    end
    if redis.call("HLEN", KEYS[1]) ~= 8 then
        return nil
    end
    local values = redis.call("HMGET", KEYS[1],
        "schema_version", "outbox_id", "job_id", "job_version",
        "tenant_id", "action", "priority", "available_at")
    if values[1] ~= "1" or not valid_ulid(values[2]) or values[3] ~= ARGV[2] or
        not string.match(values[4] or "", "^[1-9][0-9]*$") or not valid_ulid(values[5]) or
        (values[6] ~= "PREPARE_INPUTS" and values[6] ~= "EXECUTE") or
        not string.match(values[7] or "", "^[0-3]$") or
        not string.match(values[8] or "", "^[1-9][0-9]*$") then
        return nil
    end
    return values
end

local function remove_visible(tenant_id)
    redis.call("ZREM", KEYS[3], ARGV[2])
    for priority = 0, 3 do
        local ready_key = tenant_key(tenant_id, priority)
        redis.call("ZREM", ready_key, ARGV[2])
        if redis.call("ZCARD", ready_key) == 0 then
            redis.call("ZREM", tenants_key(priority), tenant_id)
        end
    end
end

local function restore_current(values)
    local tenant_id = values[5]
    local priority = tonumber(values[7])
    local available_at_ms = tonumber(values[8])
    remove_visible(tenant_id)
    if available_at_ms <= now_ms then
        redis.call("ZADD", tenant_key(tenant_id, priority), available_at_ms, ARGV[2])
        redis.call("ZADD", tenants_key(priority), "NX", now_ms, tenant_id)
    else
        redis.call("ZADD", KEYS[3], available_at_ms, ARGV[2])
    end
end

local lease_type = redis.call("TYPE", KEYS[4])["ok"]
if lease_type ~= "none" and lease_type ~= "string" then
    return {"CORRUPT_LEASE", tostring(now_ms)}
end
if redis.call("GET", KEYS[4]) ~= ARGV[5] then
    return {"LEASE_LOST", tostring(now_ms)}
end
redis.call("DEL", KEYS[4])
redis.call("ZREM", KEYS[2], ARGV[2])

local values = read_work()
if not values then
    return {"CORRUPT_PROJECTION", tostring(now_ms)}
end
if values[1] ~= ARGV[1] or values[2] ~= ARGV[3] or values[4] ~= ARGV[4] then
    restore_current(values)
    return {"DELAY_SKIPPED_SUPERSEDED", tostring(now_ms)}
end
remove_visible(values[5])
redis.call("HSET", KEYS[1], "available_at", available_at_ms)
redis.call("ZADD", KEYS[3], available_at_ms, ARGV[2])
return {"DELAYED", tostring(now_ms)}
