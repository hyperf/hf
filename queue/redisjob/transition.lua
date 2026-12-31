-- One job hash and two shared indexes. Every deadline is in Redis milliseconds.
-- The client never has to compare a remote timestamp with its own clock.
local job, due, dead = KEYS[1], KEYS[2], KEYS[3]
local op, id = ARGV[1], ARGV[2]
-- A result may outlive a successful job. A producer that paused before
-- dispatch must not schedule the same ID while its result still exists.
if op == 'dispatch' and KEYS[4] then
    local value = redis.call('GET', KEYS[4])
    if value then return {'result', value} end
end
local clock = redis.call('TIME')
local now = tonumber(clock[1]) * 1000 + math.floor(tonumber(clock[2]) / 1000)
local state = redis.call('HGET', job, 'state')

-- A Lua error does not roll back earlier commands. Check both indexes before
-- mutating a job so an accidental wrong-type key cannot orphan the entry.
for i = 2, 3 do
    local kind = redis.call('TYPE', KEYS[i]).ok
    if kind ~= 'none' and kind ~= 'zset' then
        return redis.error_reply('redisjob: invalid index type')
    end
end

local function schedule(at, reason)
    redis.call('ZADD', due, at, id)
    redis.call('HSET', job, 'state', 'scheduled', 'at', at, 'reason', reason)
    redis.call('HDEL', job, 'ticket', 'publisher')
end

local function park(reason)
    redis.call('ZADD', dead, now, id)
    redis.call('ZREM', due, id)
    redis.call('HSET', job, 'state', 'dead', 'reason', reason, 'at', 0)
    redis.call('HDEL', job, 'ticket', 'publisher')
end

if op == 'dispatch' then
    if state then
        if redis.call('HGET', job, 'body') == ARGV[3] then return {'ok'} end
        return {'conflict'}
    end
    redis.call('HSET', job, 'body', ARGV[3], 'attempts', 0, 'generation', 0,
        'max', ARGV[5], 'delays', ARGV[6])
    schedule(now + tonumber(ARGV[4]), '')
    return {'ok'}
end

if op == 'claim' then
    if not state then
        redis.call('ZREM', due, id)
        return {'skip'}
    end
    if state == 'done' or state == 'dead' or tonumber(redis.call('HGET', job, 'at')) > now then
        return {'skip'}
    end
    if state == 'running' then
        if tonumber(redis.call('HGET', job, 'attempts')) >= tonumber(redis.call('HGET', job, 'max')) then
            park('lease_expired')
            return {'skip'}
        end
        redis.call('HSET', job, 'reason', 'lease_expired')
    end
    -- A delayed broker receipt can still start the same attempt. Only rotate
    -- the ticket after a handler has actually claimed the previous attempt.
    local ticket = ARGV[3]
    if state == 'publishing' or state == 'published' then
        ticket = redis.call('HGET', job, 'ticket')
    end
    local untilTime = now + tonumber(ARGV[4])
    redis.call('HSET', job, 'state', 'publishing', 'at', untilTime, 'ticket', ticket, 'publisher', ARGV[3])
    redis.call('ZADD', due, untilTime, id)
    return {'send', ticket, redis.call('HGET', job, 'generation')}
end

if op == 'published' then
    -- Consumption may beat a publisher confirm or a network timeout.
    if state == 'publishing' and redis.call('HGET', job, 'publisher') == ARGV[3] then
        redis.call('HSET', job, 'state', 'published')
    end
    return {'ok'}
end

if op == 'begin' then
    if (state ~= 'published' and state ~= 'publishing')
        or redis.call('HGET', job, 'ticket') ~= ARGV[3]
        or redis.call('HGET', job, 'generation') ~= ARGV[4] then
        return {'skip'}
    end
    local untilTime = now + tonumber(ARGV[5])
    local n = redis.call('HINCRBY', job, 'attempts', 1)
    redis.call('HSET', job, 'state', 'running', 'at', untilTime)
    redis.call('ZADD', due, untilTime, id)
    return {'work', redis.call('HGET', job, 'body'), tostring(n), redis.call('HGET', job, 'delays')}
end

if op == 'finish' then
    if state ~= 'running' or redis.call('HGET', job, 'ticket') ~= ARGV[3]
        or tonumber(redis.call('HGET', job, 'at')) <= now then
        return {'lost'}
    end
    if ARGV[4] == 'done' then
        redis.call('ZREM', due, id)
        redis.call('HSET', job, 'state', 'done', 'reason', '', 'at', 0)
        redis.call('HDEL', job, 'ticket', 'publisher')
        redis.call('PEXPIRE', job, ARGV[6])
    elseif ARGV[4] == 'permanent'
        or tonumber(redis.call('HGET', job, 'attempts')) >= tonumber(redis.call('HGET', job, 'max')) then
        park(ARGV[4])
    else
        schedule(now + tonumber(ARGV[5]), ARGV[4])
    end
    return {'ok'}
end

if op == 'replay' then
    if not state then return {'missing'} end
    if state ~= 'dead' or redis.call('HGET', job, 'generation') ~= ARGV[3] then
        return {'conflict'}
    end
    redis.call('HINCRBY', job, 'generation', 1)
    redis.call('HSET', job, 'attempts', 0)
    redis.call('ZREM', dead, id)
    schedule(now + tonumber(ARGV[4]), '')
    return {'ok'}
end

return redis.error_reply('redisjob: unsupported operation')
