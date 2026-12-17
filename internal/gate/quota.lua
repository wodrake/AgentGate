-- KEYS: sliding RPM, TPM bucket, session totals, stream leases.
local op,id=ARGV[1],ARGV[2]
local clock=redis.call('TIME')
local now=clock[1]*1000+math.floor(clock[2]/1000)
local rpm,tpm,streams = tonumber(ARGV[4]),tonumber(ARGV[5]),tonumber(ARGV[6])
local tokens,cost = tonumber(ARGV[7]),tonumber(ARGV[8])
local hasSession = ARGV[9]=='1'
if op=='renew' then
 if not redis.call('ZSCORE',KEYS[4],id) then return 'lost' end
 redis.call('ZADD',KEYS[4],now+60000,id)
 redis.call('PEXPIRE',KEYS[4],61000)
 return ''
end
local balance=tonumber(redis.call('HGET',KEYS[2],'balance') or tpm)
local last=tonumber(redis.call('HGET',KEYS[2],'time') or now)
balance=math.min(tpm,balance+math.max(0,now-last)*tpm/60000)
if op=='reserve' then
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
