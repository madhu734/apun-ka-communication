#!/usr/bin/env bash
set -euo pipefail
tmp=$(mktemp -d)
export BOOTSTRAP_USER1_EMAIL=one@example.com BOOTSTRAP_USER2_EMAIL=two@example.com
export BOOTSTRAP_USER1_PASSWORD=$(openssl rand -hex 18)
export BOOTSTRAP_USER2_PASSWORD=$(openssl rand -hex 18)
export APP_PROXY_HOST=localhost
base=http://127.0.0.1:18090
"$1" serve --http=127.0.0.1:18090 --dir="$tmp/data" &
pid=$!
trap 'kill "$pid" || true; rm -rf "$tmp"' EXIT
curl --retry 10 --retry-connrefused --retry-delay 1 -fsS "$base/api/app/health" | jq -e '.maxUploadBytes == 524288000'
device="X-App-Device: $(cat /proc/sys/kernel/random/uuid)"
curl -fsS --haproxy-protocol "$base/api/app/health" | jq -e '.status == "ok"'
login=$(curl -fsS -H "$device" -H 'Content-Type: application/json' \
  -d "{\"identity\":\"$BOOTSTRAP_USER1_EMAIL\",\"password\":\"$BOOTSTRAP_USER1_PASSWORD\"}" \
  "$base/api/collections/users/auth-with-password")
token=$(jq -er '.token' <<< "$login")
member=$(jq -er '.record.id' <<< "$login")
auth="Authorization: $token"
curl -fsS -H "$auth" "$base/api/app/account/session" | jq -e '.active'
chat=$(curl -fsS -H "$auth" "$base/api/collections/conversations/records" | jq -er '.items[0].id')
file="$tmp/photo.png"
echo 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=' | base64 -d > "$file"
for route in messages messages/view-once; do
  for size in 524288000 524288001; do
    truncate -s "$size" "$file"
    code=$(curl -sS -o "$tmp/result" -w '%{http_code}' -H "$auth" -H "$device" \
      -F "conversation=$chat" -F kind=image -F "client_message_id=$(cat /proc/sys/kernel/random/uuid)" \
      -F "attachment=@$file" "$base/api/app/$route")
    echo "$route $size bytes: HTTP $code"
    if [ "$size" = 524288000 ]; then
      test "$code" = 201
      jq -e '.attachment_bytes == 524288000' "$tmp/result"
    else
      test "$code" = 413
    fi
  done
done
for size in 524288000 524288001; do
  truncate -s "$size" "$file"
  code=$(curl -sS -X PATCH -o "$tmp/result" -w '%{http_code}' -H "$auth" -H "$device" \
    -F "avatar=@$file" "$base/api/collections/users/records/$member")
  echo "avatar $size bytes: HTTP $code"
  if [ "$size" = 524288000 ]; then
    test "$code" = 200
    jq -e '.avatar != ""' "$tmp/result"
  else
    test "$code" = 400 || test "$code" = 413
  fi
done
