#!/bin/sh
# Starts Redis. If it is empty, fills database 0 with a shop and 1 with a book club.
set -eu
rm -f /tmp/ready # left behind when the container restarts

sample() {
  for i in $(seq 1 30); do
    echo "HSET user:$i name \"User $i\" email user$i@example.com age $((20 + i))"
    echo "RPUSH cart:$i mug poster"
    echo "SET session:$i '{\"user\": $i, \"theme\": \"dark\"}' EX 864000"
    echo "ZADD bestsellers $((i * 7)) product:$i"
    echo "XADD orders * user $i total $((i * 7)).50"
  done
  echo "SADD countries FI GB FR DE"
  echo "SET visitors 12345"
  echo "SELECT 1"
  for i in $(seq 1 6); do
    echo "HSET book:978-000$i title \"Book $i\" copies $i"
    echo "SADD genres:978-000$i classic fiction"
  done
}

# Functions belong to the server, so every database can use them.
functions() {
  cat <<'LUA'
#!lua name=shop
redis.register_function{
  function_name = 'average_age',
  flags = {'no-writes'},
  callback = function(users)
    if #users == 0 then return redis.error_reply('Name the keys of one or more users') end
    local sum = 0
    for _, user in ipairs(users) do sum = sum + redis.call('HGET', user, 'age') end
    return tostring(sum / #users)
  end,
}
redis.register_function('add_to_cart', function(carts, products)
  if #carts ~= 1 or #products == 0 then return redis.error_reply('Name the key of one cart, then the products') end
  return redis.call('RPUSH', carts[1], unpack(products))
end)
LUA
}

(
  until redis-cli ping 2>/dev/null | grep -q PONG; do sleep 0.2; done
  if [ "$(redis-cli dbsize)" = 0 ]; then
    sample | redis-cli >/dev/null
    functions | redis-cli -x FUNCTION LOAD REPLACE >/dev/null
  fi
  touch /tmp/ready
) &
exec redis-server --requirepass test
