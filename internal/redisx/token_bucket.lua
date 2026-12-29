-- Seau à jetons. Redis exécute le script en entier sans interruption : deux
-- serveurs ne peuvent pas dépenser le même jeton.
-- KEYS[1] : seau du client. ARGV[1] : jetons par seconde. ARGV[2] : capacité.
local rate, burst = tonumber(ARGV[1]), tonumber(ARGV[2])

-- L'heure vient de Redis : les horloges des serveurs peuvent différer.
local time = redis.call('TIME')
local now = tonumber(time[1]) + tonumber(time[2]) / 1000000

local bucket = redis.call('HMGET', KEYS[1], 'tokens', 'at')
local tokens = tonumber(bucket[1]) or burst
local at = tonumber(bucket[2]) or now

tokens = math.min(burst, tokens + math.max(0, now - at) * rate)
local allowed = 0
if tokens >= 1 then
  tokens = tokens - 1
  allowed = 1
end

-- %.6f : sans ce format, Lua arrondit l'heure à la seconde près.
redis.call('HSET', KEYS[1], 'tokens', string.format('%.6f', tokens), 'at', string.format('%.6f', now))
redis.call('EXPIRE', KEYS[1], math.ceil(burst / rate) + 1)
return allowed
