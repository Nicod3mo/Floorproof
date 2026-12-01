#!/bin/sh
# Container entrypoint: make sure the app user owns /data, then run the
# command (by default `floorproof serve`) as that user.
#
# Fly.io volumes and fresh bind mounts are owned by root, which would leave the
# unprivileged service unable to create its SQLite database. So the container
# starts as root, re-owns /data, and drops to app (uid/gid 10001) with setpriv
# from util-linux, an essential package in every Debian image. Re-owning on
# every start also repairs files that root may have left behind, for example
# after an operator ran a command over `fly ssh console`.
#
# Started as a non-root user (`docker run --user ...`), there is nothing to fix
# and the command runs unchanged.
set -eu

if [ "$(id -u)" = "0" ]; then
  chown -R app:app /data ||
    echo "docker-entrypoint: could not change the owner of /data; continuing" >&2
  exec setpriv --reuid=10001 --regid=10001 --init-groups "$@"
fi

exec "$@"
