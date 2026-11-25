-- Media2API fair reservation protocol v1. Every dynamically derived key keeps
-- the same scheduling-domain hash tag as KEYS[1].
if #KEYS ~= 4 or #ARGV ~= 7 then
    return {"INVALID_ARGUMENT", "0"}
end

local redis_time = redis.call("TIME")
local now_ms = tonumber(redis_time[1]) * 1000 + math.floor(tonumber(redis_time[2]) / 1000)
local base = string.gsub(KEYS[1], ":epoch$", "")
if base == KEYS[1] or KEYS[2] ~= base .. ":active" or KEYS[3] ~= base .. ":delayed" or KEYS[4] ~= base .. ":fairness" then
    return {"INVALID_ARGUMENT", tostring(now_ms)}
end

local function positive_integer(value, maximum)
    if not string.match(value, "^[1-9][0-9]*$") then
        return nil
    end
    local number = tonumber(value)
    if not number or number > maximum or math.floor(number) ~= number then
        return nil
    end
    return number
end

local function valid_lease_token(value)
    return value and string.len(value) == 43 and string.match(value, "^[A-Za-z0-9_-]+$") ~= nil
end

if ARGV[1] ~= "1" then
    return {"UNSUPPORTED_SCHEMA", tostring(now_ms)}
end
local lease_duration_ms = positive_integer(ARGV[3], 600000)
local maximum_stale = positive_integer(ARGV[4], 1024)
local maximum_expired = positive_integer(ARGV[5], 1024)
local maximum_delayed = positive_integer(ARGV[6], 1024)
local maximum_high_run = positive_integer(ARGV[7], 1024)
if not lease_duration_ms or not maximum_stale or not maximum_expired or not maximum_delayed or not maximum_high_run or string.len(ARGV[2]) ~= 43 then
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

local function work_key(job_id)
    return base .. ":work:" .. job_id
end

local function lease_key(job_id)
    return base .. ":lease:" .. job_id
end

local function delayed_key()
    return KEYS[3]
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

local function read_work(job_id)
    local key = work_key(job_id)
    if redis.call("TYPE", key)["ok"] ~= "hash" then
        return nil
    end
    if redis.call("HLEN", key) ~= 8 then
        return nil
    end
    local values = redis.call("HMGET", key,
        "schema_version", "outbox_id", "job_id", "job_version",
        "tenant_id", "action", "priority", "available_at")
    if values[1] ~= "1" or not valid_ulid(values[2]) or values[3] ~= job_id or
        not string.match(values[4] or "", "^[1-9][0-9]*$") or not valid_ulid(values[5]) or
        (values[6] ~= "PREPARE_INPUTS" and values[6] ~= "EXECUTE") or
        not string.match(values[7] or "", "^[0-3]$") or
        not string.match(values[8] or "", "^[1-9][0-9]*$") then
        return nil
    end
    return values
end

local function remove_visible(job_id, tenant_id)
    redis.call("ZREM", delayed_key(), job_id)
    for priority = 0, 3 do
        local ready_key = tenant_key(tenant_id, priority)
        redis.call("ZREM", ready_key, job_id)
        if redis.call("ZCARD", ready_key) == 0 then
            redis.call("ZREM", tenants_key(priority), tenant_id)
        end
    end
end

local function restore_work(job_id)
    local values = read_work(job_id)
    if not values then
        -- A stale delayed member can outlive a damaged Work Hash. Remove the
        -- index now; PostgreSQL rebuild is the only authority that can put it
        -- back after the projection is repaired.
        redis.call("ZREM", delayed_key(), job_id)
        return false
    end
    local tenant_id = values[5]
    local priority = tonumber(values[7])
    local available_at_ms = tonumber(values[8])
    remove_visible(job_id, tenant_id)
    if available_at_ms <= now_ms then
        redis.call("ZADD", tenant_key(tenant_id, priority), available_at_ms, job_id)
        redis.call("ZADD", tenants_key(priority), "NX", now_ms, tenant_id)
    else
        redis.call("ZADD", delayed_key(), available_at_ms, job_id)
    end
    return true
end

local expired = redis.call("ZRANGEBYSCORE", KEYS[2], "-inf", now_ms, "LIMIT", 0, maximum_expired)
for _, job_id in ipairs(expired) do
    local current_lease_key = lease_key(job_id)
    local lease_type = redis.call("TYPE", current_lease_key)["ok"]
    if lease_type ~= "none" and lease_type ~= "string" then
        return {"CORRUPT_LEASE", tostring(now_ms)}
    end
    local ttl = redis.call("PTTL", current_lease_key)
    if ttl == -1 then
        return {"CORRUPT_LEASE", tostring(now_ms)}
    end
    if ttl > 0 then
        redis.call("ZADD", KEYS[2], now_ms + ttl, job_id)
    else
        redis.call("DEL", current_lease_key)
        redis.call("ZREM", KEYS[2], job_id)
        restore_work(job_id)
    end
end

local due = redis.call("ZRANGEBYSCORE", delayed_key(), "-inf", now_ms, "LIMIT", 0, maximum_delayed)
for _, job_id in ipairs(due) do
    restore_work(job_id)
end

local high_burst = tonumber(redis.call("HGET", KEYS[4], "high_burst")) or 0
local lower_cursor = tonumber(redis.call("HGET", KEYS[4], "lower_cursor")) or 0
if high_burst < 0 or high_burst > maximum_high_run then
    high_burst = 0
end
if lower_cursor < 0 or lower_cursor > 2 then
    lower_cursor = 0
end

local function select_lower_priority()
    local priorities = {2, 1, 0}
    for offset = 0, 2 do
        local position = ((lower_cursor + offset) % 3) + 1
        local priority = priorities[position]
        if redis.call("ZCARD", tenants_key(priority)) > 0 then
            return priority, position % 3
        end
    end
    return nil, lower_cursor
end

local priority = nil
local next_lower_cursor = lower_cursor
if redis.call("ZCARD", tenants_key(3)) > 0 and high_burst < maximum_high_run then
    priority = 3
else
    priority, next_lower_cursor = select_lower_priority()
    if not priority and redis.call("ZCARD", tenants_key(3)) > 0 then
        priority = 3
    end
end
if not priority then
    return {"EMPTY", tostring(now_ms)}
end

local stale = 0
while stale < maximum_stale do
    local tenant_ids = redis.call("ZRANGE", tenants_key(priority), 0, 0)
    if #tenant_ids == 0 then
        return {"EMPTY", tostring(now_ms)}
    end
    local tenant_id = tenant_ids[1]
    local queue_key = tenant_key(tenant_id, priority)
    local job_ids = redis.call("ZRANGE", queue_key, 0, 0)
    if #job_ids == 0 then
        redis.call("ZREM", tenants_key(priority), tenant_id)
        stale = stale + 1
    else
        local job_id = job_ids[1]
        local values = read_work(job_id)
        if not values then
            redis.call("ZREM", queue_key, job_id)
            redis.call("ZREM", delayed_key(), job_id)
            if redis.call("ZCARD", queue_key) == 0 then
                redis.call("ZREM", tenants_key(priority), tenant_id)
            end
            stale = stale + 1
        elseif values[5] ~= tenant_id or tonumber(values[7]) ~= priority or tonumber(values[8]) > now_ms then
            -- The Ready member is stale, but the Work Hash may be a valid
            -- future/current projection. Restore it through the canonical
            -- placement helper instead of deleting a valid Delayed member.
            redis.call("ZREM", queue_key, job_id)
            if redis.call("ZCARD", queue_key) == 0 then
                redis.call("ZREM", tenants_key(priority), tenant_id)
            end
            restore_work(job_id)
            stale = stale + 1
        else
            local current_lease_key = lease_key(job_id)
            local lease_type = redis.call("TYPE", current_lease_key)["ok"]
            if lease_type ~= "none" and lease_type ~= "string" then
                return {"CORRUPT_LEASE", tostring(now_ms)}
            end
            local active_lease = redis.call("GET", current_lease_key)
            if active_lease then
                if not valid_lease_token(active_lease) then
                    return {"CORRUPT_LEASE", tostring(now_ms)}
                end
                local active_deadline = redis.call("ZSCORE", KEYS[2], job_id)
                local lease_ttl = redis.call("PTTL", current_lease_key)
                if lease_ttl < 0 then
                    return {"CORRUPT_LEASE", tostring(now_ms)}
                end
                -- The token TTL is authoritative. Repair a missing or stale
                -- active score while retaining the valid lease.
                if not active_deadline or tonumber(active_deadline) ~= now_ms + lease_ttl then
                    redis.call("ZADD", KEYS[2], now_ms + lease_ttl, job_id)
                end
                remove_visible(job_id, tenant_id)
                stale = stale + 1
            else
                redis.call("ZREM", KEYS[2], job_id)
                local set_result = redis.call("SET", current_lease_key, ARGV[2], "PX", lease_duration_ms, "NX")
                if not set_result then
                    remove_visible(job_id, tenant_id)
                    stale = stale + 1
                else
                    local prior_finish = tonumber(redis.call("ZSCORE", tenants_key(priority), tenant_id)) or now_ms
                    remove_visible(job_id, tenant_id)
                    redis.call("ZADD", KEYS[2], now_ms + lease_duration_ms, job_id)
                    if redis.call("ZCARD", queue_key) > 0 then
                        redis.call("ZADD", tenants_key(priority), math.max(prior_finish, now_ms) + 1, tenant_id)
                    end
                    if priority == 3 then
                        high_burst = math.min(maximum_high_run, high_burst + 1)
                    else
                        high_burst = 0
                        lower_cursor = next_lower_cursor
                    end
                    redis.call("DEL", KEYS[4])
                    redis.call("HSET", KEYS[4], "high_burst", tostring(high_burst), "lower_cursor", tostring(lower_cursor))
                    return {
                        "RESERVED", tostring(now_ms), tostring(now_ms + lease_duration_ms),
                        values[1], values[2], values[3], values[4], values[5], values[6], values[7], values[8]
                    }
                end
            end
        end
    end
end

return {"EMPTY", tostring(now_ms)}
