#!/usr/bin/env bash
# Daily backup of the iqlater database and the magpie, MinIO (chat history attachments and archives) and
# chat history spill volumes.
# cron: 30 4 * * * /opt/iqlater/deploy/iqlater/scripts/backup.sh >> /var/log/iqlater-backup.log 2>&1
#
# Restore (stop magpie and axonhub first; never run a restored magpie volume
# beside the original, both would refresh the same sign-ins):
#   openssl enc -d -aes-256-cbc -pbkdf2 -pass env:BACKUP_PASSPHRASE -in backups/pg-<stamp>.dump.enc \
#     | docker compose exec -T postgres pg_restore -U iqlater -d iqlater --clean --if-exists
#   openssl enc -d -aes-256-cbc -pbkdf2 -pass env:BACKUP_PASSPHRASE -in backups/magpie-<stamp>.tar.gz.enc \
#     | docker run --rm -i -v iqlater_magpie_config:/config alpine:3 tar -C /config -xzf -
#   The magpie archive excludes /config/cache, so after restoring run:
#     docker compose exec magpie magpie claude-code install
#   Chat history (stop axonhub and minio first; the spill files keep their 65532 owner):
#   openssl enc -d -aes-256-cbc -pbkdf2 -pass env:BACKUP_PASSPHRASE -in backups/minio-<stamp>.tar.gz.enc \
#     | docker run --rm -i -v iqlater_minio_data:/data alpine:3 tar -C /data -xzf -
#   openssl enc -d -aes-256-cbc -pbkdf2 -pass env:BACKUP_PASSPHRASE -in backups/spill-<stamp>.tar.gz.enc \
#     | docker run --rm -i -v iqlater_chat_history_spill:/spill alpine:3 tar -C /spill -xzf -
set -euo pipefail

cd "$(dirname "$0")/.."
set -a
# shellcheck disable=SC1091
source .env
set +a
: "${BACKUP_PASSPHRASE:?BACKUP_PASSPHRASE is not set in deploy/iqlater/.env}"

stamp=$(date +%Y%m%d-%H%M%S)
dir=backups
keep=7
umask 077
mkdir -p "$dir"

pg_out="$dir/pg-$stamp.dump.enc"
pg_tmp="${pg_out}.tmp"
magpie_out="$dir/magpie-$stamp.tar.gz.enc"
magpie_tmp="${magpie_out}.tmp"
minio_out="$dir/minio-$stamp.tar.gz.enc"
minio_tmp="${minio_out}.tmp"
spill_out="$dir/spill-$stamp.tar.gz.enc"
spill_tmp="${spill_out}.tmp"
# a failed run must not leave half-written encrypted files behind
trap 'rm -f -- "$pg_tmp" "$magpie_tmp" "$minio_tmp" "$spill_tmp"' EXIT
docker compose exec -T postgres pg_dump -U iqlater -d iqlater --format=custom \
  | openssl enc -aes-256-cbc -pbkdf2 -salt -pass env:BACKUP_PASSPHRASE -out "$pg_tmp"
mv "$pg_tmp" "$pg_out"

# ./cache is Bun, the model catalog and other re-downloadable data
docker run --rm -v iqlater_magpie_config:/config:ro alpine:3 tar -C /config --exclude=./cache -czf - . \
  | openssl enc -aes-256-cbc -pbkdf2 -salt -pass env:BACKUP_PASSPHRASE -out "$magpie_tmp"
mv "$magpie_tmp" "$magpie_out"

# MinIO is copied while running: an object written during the copy may be missing, never half-restored
# (the chat history archive re-uploads from the spill volume and pending attachments are retried).
docker run --rm -v iqlater_minio_data:/data:ro alpine:3 tar -C /data -czf - . \
  | openssl enc -aes-256-cbc -pbkdf2 -salt -pass env:BACKUP_PASSPHRASE -out "$minio_tmp"
mv "$minio_tmp" "$minio_out"

# spill, dead-letter and local archive files: events not yet in PostgreSQL or MinIO
docker run --rm -v iqlater_chat_history_spill:/spill:ro alpine:3 tar -C /spill -czf - . \
  | openssl enc -aes-256-cbc -pbkdf2 -salt -pass env:BACKUP_PASSPHRASE -out "$spill_tmp"
mv "$spill_tmp" "$spill_out"

for prefix in pg magpie minio spill; do
  ls -1t "$dir"/"$prefix"-*.enc 2>/dev/null | tail -n +$((keep + 1)) | xargs -r rm --
done

if [ -n "${BACKUP_RCLONE_REMOTE:-}" ]; then
  # Remote copies are not pruned by this script; manage retention on the rclone destination separately.
  rclone copy "$dir" "$BACKUP_RCLONE_REMOTE" --include "*-$stamp.*"
fi

echo "backup $stamp done"
