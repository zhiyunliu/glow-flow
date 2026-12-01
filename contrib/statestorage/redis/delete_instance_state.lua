redis.call("DEL", KEYS[1])
redis.call("SREM", KEYS[2], ARGV[1])
redis.call("DEL", KEYS[3])
redis.call("SREM", KEYS[4], ARGV[1])
return 1