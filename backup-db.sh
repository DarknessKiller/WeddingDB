#!/usr/bin/env bash
set -euo pipefail
umask 077

COMPOSE_CONTAINER=$(docker compose ps -q postgres) || COMPOSE_CONTAINER=
CONTAINER=${COMPOSE_CONTAINER:-${CONTAINER:-}}
: "${CONTAINER:?No postgres container found; set CONTAINER if Compose is unavailable}"
DB_USER=${DB_USER:-weddingdb}
DB_NAME=${DB_NAME:-weddingdb}
BACKUP_DIR=${BACKUP_DIR:-./backups}
UPLOADS_VOLUME=${UPLOADS_VOLUME:-weddingdb_uploads}
BACKUP_KEEP_DAYS=${BACKUP_KEEP_DAYS:-30}
TIMESTAMP=$(date +%Y%m%d_%H%M%S)
BACKUP_FILE="${BACKUP_DIR}/weddingdb_${TIMESTAMP}.sql.gz"
UPLOADS_FILE="${BACKUP_DIR}/uploads_${TIMESTAMP}.tar.gz"

[[ "$BACKUP_KEEP_DAYS" =~ ^[0-9]+$ ]] || {
  echo "BACKUP_KEEP_DAYS must be a non-negative integer" >&2
  exit 1
}

# Refuse to write an incomplete backup unless uploads are deliberately skipped.
if [[ "${SKIP_UPLOADS:-}" != "1" ]] && ! docker volume inspect "$UPLOADS_VOLUME" >/dev/null 2>&1; then
  echo "ERROR: uploads volume '$UPLOADS_VOLUME' not found; refusing to write a partial backup." >&2
  echo "Set UPLOADS_VOLUME, or SKIP_UPLOADS=1 if uploads are stored elsewhere." >&2
  exit 1
fi

mkdir -p "$BACKUP_DIR"
TEMP_FILE=$(mktemp "$BACKUP_DIR/.backup.XXXXXX")
TEMP_UPLOADS=""
cleanup() {
  rm -f -- "$TEMP_FILE"
  if [[ -n "$TEMP_UPLOADS" ]]; then
    rm -f -- "$TEMP_UPLOADS"
  fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

echo "Backing up $DB_NAME from $CONTAINER..."
docker exec "$CONTAINER" pg_dump -U "$DB_USER" "$DB_NAME" | gzip > "$TEMP_FILE"
gzip -t "$TEMP_FILE"
[[ $(gzip -dc "$TEMP_FILE" | wc -c) -gt 0 ]]
mv -- "$TEMP_FILE" "$BACKUP_FILE"
echo "Saved: $BACKUP_FILE ($(du -h "$BACKUP_FILE" | cut -f1))"

if [[ "${SKIP_UPLOADS:-}" != "1" ]]; then
  echo "Backing up uploads volume $UPLOADS_VOLUME..."
  TEMP_UPLOADS=$(mktemp "$BACKUP_DIR/.uploads.XXXXXX")
  docker run --rm -v "${UPLOADS_VOLUME}:/uploads:ro" alpine:3.21 tar -C /uploads -czf - . > "$TEMP_UPLOADS"
  gzip -t "$TEMP_UPLOADS"
  mv -- "$TEMP_UPLOADS" "$UPLOADS_FILE"
  echo "Saved: $UPLOADS_FILE ($(du -h "$UPLOADS_FILE" | cut -f1))"
fi

# Retention: delete archives older than BACKUP_KEEP_DAYS, never the ones just written.
if [[ "$BACKUP_KEEP_DAYS" -gt 0 ]]; then
  find "$BACKUP_DIR" -maxdepth 1 -type f \
    \( -name 'weddingdb_*.sql.gz' -o -name 'uploads_*.tar.gz' \) \
    -mtime +"$BACKUP_KEEP_DAYS" \
    ! -name "$(basename "$BACKUP_FILE")" \
    ! -name "$(basename "$UPLOADS_FILE")" \
    -print -delete
fi
