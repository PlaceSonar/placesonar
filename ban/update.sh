#!/bin/sh
# Downloads the index of the Base Adresse Nationale (Addok format, 2.5 GB, rebuilt
# every night by its publisher) into /data. Does nothing when it is already there,
# unless BAN_UPDATE=1. The index in place is only replaced by a complete one.
set -eu
cd /data
if [ -f ready ] && [ "${BAN_UPDATE:-0}" != 1 ]; then
  echo "ban: index already there ($(cat ready))"
  exit 0
fi
rm -rf new
mkdir new
echo "ban: downloading $BAN_DATA_URL"
i=0
until wget -c -q -O new/bundle.zip "$BAN_DATA_URL"; do
  i=$((i + 1))
  [ "$i" -lt 10 ] || { echo "ban: download failed" >&2; rm -rf new; exit 1; }
  sleep 5
done
# unzip checks the CRC of each file.
unzip -q new/bundle.zip -d new || { echo "ban: corrupt archive" >&2; rm -rf new; exit 1; }
rm new/bundle.zip
for f in addok.conf addok.db dump.rdb; do
  [ -s "new/$f" ] || { echo "ban: $f missing from the archive" >&2; rm -rf new; exit 1; }
done
rm -f ready
mv new/addok.conf new/addok.db new/dump.rdb .
rm -rf new
date -u +%Y-%m-%d > ready
echo "ban: index ready"
