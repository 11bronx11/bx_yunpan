-- A single scope key: safe in Redis Cluster and no cross-slot atomicity claim.
local mode=ARGV[1]
local epoch=ARGV[2]
local now=tonumber(ARGV[3])
local function revision(v)
  return type(v)=='string' and v:match('^[1-9][0-9]*$') and
    (#v<19 or (#v==19 and v<='9223372036854775807'))
end
local function compare(a,b)
  if #a~=#b then if #a<#b then return -1 else return 1 end end
  if a==b then return 0 elseif a<b then return -1 else return 1 end
end
local raw=redis.call('GET',KEYS[1])
local current=nil
if raw then
  local ok,decoded=pcall(cjson.decode,raw)
  if ok and type(decoded)=='table' and decoded.epoch==epoch and
      revision(decoded.revision) and type(decoded.valid_until_ms)=='number' and
      (decoded.state=='readable' or decoded.state=='deleted' or decoded.state=='untrusted' or
      (decoded.state=='filling' and type(decoded.fill_until_ms)=='number' and type(decoded.nonce)=='string')) then
    current=decoded
  elseif mode~='begin' then return 'corrupt_record' end
end
if mode=='begin' then
  if current and ((current.state=='filling' and current.fill_until_ms>now) or
      (current.state~='filling' and current.state~='untrusted' and current.valid_until_ms>now and ARGV[6]~='force')) then return 'busy' end
  local fill={epoch=epoch,revision='1',state='filling',nonce=ARGV[4],valid_until_ms=0,fill_until_ms=now+tonumber(ARGV[5])}
  if current then fill.revision=current.revision;fill.deleted=current.state=='deleted' or current.deleted end
  redis.call('SET',KEYS[1],cjson.encode(fill),'PX',tonumber(ARGV[5])+1000)
  return 'begun'
end
local ok,incoming=pcall(cjson.decode,ARGV[4])
if not ok or incoming.epoch~=epoch then return 'wrong_epoch' end
if not revision(incoming.revision) or (incoming.state~='readable' and incoming.state~='deleted') or
    type(incoming.valid_until_ms)~='number' or incoming.valid_until_ms<=now or
    incoming.observed_at_ms>now+tonumber(ARGV[6]) then return 'expired_evidence' end
if mode=='finish' then
  if not current or current.state~='filling' or current.nonce~=ARGV[5] or
      current.fill_until_ms<=now then return 'fill_rejected' end
  if compare(incoming.revision,current.revision)<0 or
      (current.deleted and incoming.state~='deleted') then return 'fill_rejected' end
elseif mode=='advance' then
  if current then
    local order=compare(incoming.revision,current.revision)
    if order<0 then return 'newer_present' end
    if order==0 and current.state~='filling' then return 'unchanged' end
    if (current.state=='deleted' or current.deleted) and incoming.state~='deleted' then return 'newer_present' end
  end
else return 'corrupt_record' end
redis.call('SET',KEYS[1],ARGV[4],'PX',math.max(1,incoming.valid_until_ms-now+1000))
return 'advanced'
