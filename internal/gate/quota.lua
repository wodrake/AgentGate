-- KEYS: sliding RPM, TPM bucket, session totals, stream leases.
local op,id=ARGV[1],ARGV[2]
local clock=redis.call('TIME')
local now=clock[1]*1000+math.floor(clock[2]/1000)
local rpm,tpm,streams = tonumber(ARGV[4]),tonumber(ARGV[5]),tonumber(ARGV[6])
local tokens,cost = tonumber(ARGV[7]),tonumber(ARGV[8])
local hasSession = ARGV[9]=='1'
-- KEYS 5..7 exist only for session requests. The hold is the
-- idempotency guard and shares a Redis hash slot with the session.
if hasSession and op=='dispatch' then
 if redis.call('HGET',KEYS[5],'state')~='reserved' then return 'lost' end
 redis.call('HSET',KEYS[5],'state','sent')
 return ''
end
if hasSession and op=='settle' then
 if redis.call('EXISTS',KEYS[5])==0 then return 'already_closed' end
 if redis.call('HGET',KEYS[5],'epoch')~=redis.call('HGET',KEYS[3],'epoch') then return 'expired' end
 redis.call('ZREM',KEYS[6],id)
 redis.call('ZREM',KEYS[7],id)
 redis.call('DEL',KEYS[5])
end
if op=='renew' then
 if tonumber(redis.call('ZSCORE',KEYS[4],id) or '0')<=now then return 'lost' end
 redis.call('ZADD',KEYS[4],now+60000,id)
 redis.call('PEXPIRE',KEYS[4],61000)
 return ''
end
local balance=tonumber(redis.call('HGET',KEYS[2],'balance') or tpm)
local last=tonumber(redis.call('HGET',KEYS[2],'time') or now)
balance=math.min(tpm,balance+math.max(0,now-last)*tpm/60000)
if op=='reserve' then
 if hasSession and redis.call('EXISTS',KEYS[5])==1 then return 'duplicate' end
 redis.call('ZREMRANGEBYSCORE',KEYS[1],'-inf',now-60000)
 if redis.call('ZCARD',KEYS[1])>=rpm then return 'rpm' end
 if balance<tokens then return 'tpm' end
 if hasSession then
  local used=tonumber(redis.call('HGET',KEYS[3],'tokens') or 0)
  local spent=tonumber(redis.call('HGET',KEYS[3],'cost') or 0)
  if used+tokens>tonumber(ARGV[10]) or spent+cost>tonumber(ARGV[11]) then
   return 'session_budget_exceeded'
  end
 end
 if streams>0 then
  redis.call('ZREMRANGEBYSCORE',KEYS[4],'-inf',now)
  if redis.call('ZCARD',KEYS[4])>=streams then return 'sse' end
  redis.call('ZADD',KEYS[4],now+60000,id)
  redis.call('PEXPIRE',KEYS[4],61000)
 end
 if hasSession then
  redis.call('HSETNX',KEYS[3],'epoch',id)
  redis.call('HSET',KEYS[5],'session',KEYS[3],'epoch',redis.call('HGET',KEYS[3],'epoch'),
             'tokens',tokens,'cost',cost,'state','reserved')
  redis.call('EXPIRE',KEYS[5],86400)
  redis.call('ZADD',KEYS[6],now+720000,id)
  redis.call('EXPIRE',KEYS[6],86400)
 end
 redis.call('ZADD',KEYS[1],now,id)
 redis.call('PEXPIRE',KEYS[1],61000)
else
 if streams>0 then redis.call('ZREM',KEYS[4],id) end
end
redis.call('HSET',KEYS[2],'balance',math.min(tpm,balance-tokens),'time',math.max(last,now))
redis.call('EXPIRE',KEYS[2],3600)
if hasSession then
 redis.call('HINCRBY',KEYS[3],'tokens',tokens)
 redis.call('HINCRBY',KEYS[3],'cost',cost)
 redis.call('EXPIRE',KEYS[3],86400)
end
return ''
