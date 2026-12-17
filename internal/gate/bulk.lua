-- Homogeneous no-session admissions. Each request still has its own ID,
-- token reservation and decision. No client-side capacity is leased.
local rpm,tpm,streams=tonumber(ARGV[1]),tonumber(ARGV[2]),tonumber(ARGV[3])
local clock=redis.call('TIME')
local now=clock[1]*1000+math.floor(clock[2]/1000)
local bucket=redis.call('HMGET',KEYS[2],'balance','time')
local balance=tonumber(bucket[1] or tpm)
local last=tonumber(bucket[2] or now)
balance=math.min(tpm,balance+math.max(0,now-last)*tpm/60000)
redis.call('ZREMRANGEBYSCORE',KEYS[1],'-inf',now-60000)
local requests=redis.call('ZCARD',KEYS[1])
local active=0
if streams>0 then
 redis.call('ZREMRANGEBYSCORE',KEYS[4],'-inf',now)
 active=redis.call('ZCARD',KEYS[4])
end
local decisions,accepted,leases={},{},{}
for i=4,#ARGV,2 do
 local id,amount=ARGV[i],tonumber(ARGV[i+1])
 local reason=''
 if requests>=rpm then reason='rpm'
 elseif balance<amount then reason='tpm'
 elseif streams>0 and active>=streams then reason='sse'
 else
  balance=balance-amount
  requests=requests+1
  accepted[#accepted+1]=now
  accepted[#accepted+1]=id
  if streams>0 then
   active=active+1
   leases[#leases+1]=now+60000
   leases[#leases+1]=id
  end
 end
 decisions[#decisions+1]=reason
end
if #accepted>0 then
 redis.call('ZADD',KEYS[1],unpack(accepted))
 redis.call('PEXPIRE',KEYS[1],61000)
 redis.call('HSET',KEYS[2],'balance',balance,'time',math.max(last,now))
 redis.call('EXPIRE',KEYS[2],3600)
end
if #leases>0 then
 redis.call('ZADD',KEYS[4],unpack(leases))
 redis.call('PEXPIRE',KEYS[4],61000)
end
return decisions
