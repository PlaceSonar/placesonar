#!/bin/bash
# The errors of Addok and gunicorn hold the address being typed: sed takes it out
# of the logs. There is no access log for the same reason.
exec gunicorn -w "${BAN_WORKERS:-4}" --timeout 30 -b 0.0.0.0:7878 --worker-tmp-dir /dev/shm \
  --no-control-socket \
  addok.http.wsgi 2> >(exec sed -uE 's/\?[^ ]*/?…/g' >&2)
