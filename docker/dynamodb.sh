#!/bin/bash
# Starts DynamoDB Local and fills it with two groups of sample tables.
set -euo pipefail
trap exit TERM
rm -f /tmp/ready # left behind when the container restarts
java -jar DynamoDBLocal.jar -inMemory -sharedDb &

call() { # DynamoDB Local wants a signature but does not check it
  curl -sS --fail-with-body -o /dev/null http://127.0.0.1:8000 \
    -H "X-Amz-Target: DynamoDB_20120810.$1" -H 'Content-Type: application/x-amz-json-1.0' \
    -H 'Authorization: AWS4-HMAC-SHA256 Credential=test/20250101/eu-west-1/dynamodb/aws4_request, SignedHeaders=host, Signature=0' -d "$2"
}
table() { # name, partition key, optional sort key
  local keys="{\"AttributeName\":\"$2\",\"KeyType\":\"HASH\"}" attrs="{\"AttributeName\":\"$2\",\"AttributeType\":\"S\"}"
  if [ $# -gt 2 ]; then
    keys+=",{\"AttributeName\":\"$3\",\"KeyType\":\"RANGE\"}" attrs+=",{\"AttributeName\":\"$3\",\"AttributeType\":\"S\"}"
  fi
  call CreateTable "{\"TableName\":\"$1\",\"BillingMode\":\"PAY_PER_REQUEST\",\"KeySchema\":[$keys],\"AttributeDefinitions\":[$attrs]}"
}
put() { call PutItem "{\"TableName\":\"$1\",\"Item\":$2}"; }

until call ListTables '{}' 2>/dev/null; do sleep 0.2; done

table shop-users email
table shop-orders email orderedAt
countries=(FI GB FR DE)
statuses=(pending paid shipped)
for i in {1..30}; do
  newsletter=false
  if ((i % 2)); then newsletter=true; fi
  put shop-users "{\"email\":{\"S\":\"user$i@example.com\"},\"name\":{\"S\":\"User $i\"},\"country\":{\"S\":\"${countries[i % 4]}\"},\"age\":{\"N\":\"$((20 + i))\"},\"newsletter\":{\"BOOL\":$newsletter}}"
  put shop-orders "{\"email\":{\"S\":\"user$((1 + i % 10))@example.com\"},\"orderedAt\":{\"S\":\"2025-10-$(printf %02d "$i")T09:00:00Z\"},\"status\":{\"S\":\"${statuses[i % 3]}\"},\"total\":{\"N\":\"$((i * 7)).50\"},\"items\":{\"L\":[{\"M\":{\"product\":{\"S\":\"Mug\"},\"quantity\":{\"N\":\"$((1 + i % 3))\"}}}]}}"
done

table bookclub-books isbn
table bookclub-loans isbn loanedOn
titles=("Pride and Prejudice" "Crime and Punishment" "The Summer Book" "Things Fall Apart" "The Dispossessed" "The Odyssey")
for i in "${!titles[@]}"; do
  put bookclub-books "{\"isbn\":{\"S\":\"978-000$i\"},\"title\":{\"S\":\"${titles[i]}\"},\"copies\":{\"N\":\"$((1 + i))\"},\"genres\":{\"SS\":[\"classic\",\"fiction\"]}}"
  for day in 03 11 24; do
    put bookclub-loans "{\"isbn\":{\"S\":\"978-000$i\"},\"loanedOn\":{\"S\":\"2025-0$((1 + i))-$day\"},\"member\":{\"S\":\"Member $((i * 3 + 1))\"}}"
  done
done

touch /tmp/ready
wait
