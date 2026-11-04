# Backup runner: scripts/backup.sh in BACKUP_MODE=direct (pg_dump + mc + zstd + GNU tar).
# Used by the compose `backup` service (scripts/backup-loop.sh) and by the Helm backup CronJob
# (backup.sh is invoked directly there, without the loop).
#
# Build from the repo root:
#   docker build -f deploy/docker/backup.Dockerfile -t docarchive-backup:dev .
#
# Versions: pg_dump comes from postgres:16-alpine (matches the server major version);
# mc is copied from the official minio/mc image (static binary).

FROM minio/mc:latest AS mc

FROM postgres:16-alpine
RUN apk add --no-cache bash tar zstd findutils coreutils
COPY --from=mc /usr/bin/mc /usr/local/bin/mc
COPY scripts/backup.sh scripts/backup-loop.sh /usr/local/bin/
# Git on Windows may drop the exec bit and convert line endings; normalise both here.
RUN sed -i 's/\r$//' /usr/local/bin/backup.sh /usr/local/bin/backup-loop.sh \
 && chmod 0755 /usr/local/bin/backup.sh /usr/local/bin/backup-loop.sh \
 && mkdir -p /backups && chown postgres:postgres /backups
ENV BACKUP_MODE=direct OUT_DIR=/backups
USER postgres
ENTRYPOINT ["/usr/local/bin/backup-loop.sh"]
