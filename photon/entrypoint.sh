#!/usr/bin/env bash
###############################################################################
# Photon entrypoint — lightweight single-container supervisor:                #
#   1. Download/extract the GraphHopper prebuilt index on first boot.         #
#   2. Serve the Photon API (embedded OpenSearch) on :2322.                   #
#   3. Update loop (UPDATE_INTERVAL, default 24h) with a remote MD5 check     #
#      -> only re-download when the upstream dump actually changed.           #
#   4. Index swap: the new index is prepared alongside, the JVM is stopped,   #
#      the directories are renamed, then the new index must ANSWER before the #
#      previous one is deleted. Otherwise the previous index comes back.      #
#                                                                             #
# No Docker socket access: everything is driven internally via signals.       #
# Tests: photon/tests/run.py                                                  #
###############################################################################
set -uo pipefail

# --- Paths -------------------------------------------------------------------
DATA_ROOT="${DATA_ROOT:-/data}"
DATA="${DATA_ROOT}/photon_data"          # active index (served by Photon)
NEW="${DATA_ROOT}/photon_data_new"       # downloaded index awaiting the swap
OLD="${DATA_ROOT}/photon_data_old"       # previous index, kept until validation
BAD="${DATA_ROOT}/photon_data_bad"       # rejected index being deleted
CHUNK="${DATA_ROOT}/.dump_chunk"         # download buffers
SWAP_FLAG="${DATA_ROOT}/.swap_pending"   # NEW is complete, swap to do
VALIDATING="${DATA_ROOT}/.validating"    # DATA is new and has not answered yet
SHUTDOWN_FLAG="${DATA_ROOT}/.shutdown"
CUR_MD5="${DATA_ROOT}/.current_md5"      # version (md5) of DATA
NEW_MD5="${DATA_ROOT}/.new_md5"          # version of NEW
OLD_MD5="${DATA_ROOT}/.old_md5"          # version of OLD
REJECTED_MD5="${DATA_ROOT}/.rejected_md5" # version that failed the validation

# --- Configuration (overridable via environment / .env) ----------------------
PHOTON_JAR="${PHOTON_JAR:-/opt/photon/photon.jar}"
PHOTON_HEAP="${PHOTON_HEAP:-8G}"
PHOTON_REGION="${PHOTON_REGION:-planet}"
UPDATE_INTERVAL="${UPDATE_INTERVAL:-24h}"
INITIAL_DOWNLOAD="${INITIAL_DOWNLOAD:-true}"
ENABLE_METRICS="${ENABLE_METRICS:-false}"
CORS_ANY="${CORS_ANY:-false}"
SKIP_MD5_CHECK="${SKIP_MD5_CHECK:-false}"
DOWNLOAD_CHUNK_MB="${DOWNLOAD_CHUNK_MB:-256}"      # two chunks are kept on disk
DOWNLOAD_MAX_RETRIES="${DOWNLOAD_MAX_RETRIES:-10}" # per chunk
DOWNLOAD_RETRY_DELAY="${DOWNLOAD_RETRY_DELAY:-5}"  # doubled each time, 300 s at most
VALIDATION_TIMEOUT="${VALIDATION_TIMEOUT:-900}"    # seconds for a new index to answer
STOP_TIMEOUT="${STOP_TIMEOUT:-45}"                 # seconds before SIGKILL (< stop_grace_period)
BASE_URL="${BASE_URL:-https://download1.graphhopper.com/public}"

# Dump URL: overridable via DUMP_URL (handy to test a small country extract
# before running the planet). Otherwise built from the region.
DUMP_URL="${DUMP_URL:-${BASE_URL}/photon-db-${PHOTON_REGION}-1.0-latest.tar.bz2}"
MD5_URL="${DUMP_URL}.md5"

# A stalled connection must fail (and be retried) instead of hanging forever.
CURL=( curl -fsSL --connect-timeout 20 )

MAIN_PID=$$
JVM_PID=""
UPDATER_PID=""
KILLER_PID=""

# On stderr: download_into runs inside a pipeline whose stdout is the archive.
log() { echo "[$(date -u '+%Y-%m-%dT%H:%M:%SZ')] [photon-sup] $*" >&2; }

is_empty() { [ -z "$(ls -A "$1" 2>/dev/null)" ]; }

# Sleep that a signal interrupts at once (bash only runs traps between commands,
# or during `wait`).
pause() { sleep "$1" & wait $!; }

# --- Download + extraction (the tarball is never stored in full) -------------
# The dump is fetched in chunks, each one retried on its own: losing the
# connection after 60 GB costs one chunk, not the whole download. A plain
# `curl --retry` cannot do that into a pipe: it does not retry a cut transfer,
# and it would send the beginning of the file again.
# Integrity is guaranteed by the bzip2 + tar CRCs (pipefail aborts on a corrupted
# stream). The remote MD5 is used as a version token (did it change?).
fetch_remote_md5() {
  "${CURL[@]}" --max-time 60 --retry 3 --retry-delay 5 "${MD5_URL}" 2>/dev/null | awk '{print $1; exit}'
}

fetch_chunk() {
  # $1: first byte, $2: last byte, $3: output file, $4: header identifying the file
  local want=$(( $2 - $1 + 1 )) delay="${DOWNLOAD_RETRY_DELAY}" try=0 code
  while true; do
    # --max-filesize: a server ignoring the range must not fill the disk.
    code="$("${CURL[@]}" --speed-limit 10240 --speed-time 60 --max-filesize "${want}" \
              -H "$4" -r "$1-$2" -o "$3" -w '%{http_code}' "${DUMP_URL}")"
    if [ "${code}" = "206" ] && [ "$(stat -c %s "$3" 2>/dev/null)" = "${want}" ]; then
      return 0
    fi
    if [ "${code}" = "412" ]; then
      log "ERROR: the dump was replaced upstream during the download."
      return 1
    fi
    try=$(( try + 1 ))
    if [ "${try}" -gt "${DOWNLOAD_MAX_RETRIES}" ]; then
      log "ERROR: giving up at byte $1 after ${DOWNLOAD_MAX_RETRIES} retries."
      return 1
    fi
    log "Transfer interrupted at byte $1 (HTTP ${code}), retry ${try}/${DOWNLOAD_MAX_RETRIES} in ${delay}s."
    sleep "${delay}"
    delay=$(( delay * 2 > 300 ? 300 : delay * 2 ))
  done
}

header() { awk -v h="$2:" 'tolower($1) == h { sub(/^[^:]*:[ \t]*/, ""); sub(/\r$/, ""); v = $0 } END { print v }' <<< "$1"; }

stream_dump() {
  # Writes the archive to stdout.
  local headers size etag same free chunk start=0 end next_pid percent=0
  if ! headers="$("${CURL[@]}" -I --max-time 60 --retry 3 --retry-delay 5 "${DUMP_URL}")"; then
    log "ERROR: ${DUMP_URL} is unavailable."
    return 1
  fi
  size="$(header "${headers}" content-length)"
  etag="$(header "${headers}" etag)"
  free=$(( $(df -Pk "${DATA_ROOT}" | awk 'NR == 2 { print $4 }') * 1024 ))
  if [[ "${size}" =~ ^[0-9]+$ ]] && [ "${free}" -lt "${size}" ]; then
    log "ERROR: not enough disk space: $(( free >> 20 )) MB free, the archive alone is $(( size >> 20 )) MB."
    return 1
  fi

  # Every chunk must come from the same version of the file.
  case "${etag}" in
    '"'*) same="If-Match: ${etag}" ;;
    *)    same="If-Unmodified-Since: $(header "${headers}" last-modified)" ;;
  esac
  if [ "$(header "${headers}" accept-ranges)" != "bytes" ] || ! [[ "${size}" =~ ^[1-9][0-9]*$ ]] \
     || [ "${same}" = "If-Unmodified-Since: " ]; then
    log "The server does not support partial downloads: an interruption will not be recovered."
    "${CURL[@]}" --speed-limit 10240 --speed-time 60 "${DUMP_URL}"
    return
  fi

  chunk=$(( DOWNLOAD_CHUNK_MB * 1024 * 1024 ))
  end=$(( chunk < size ? chunk - 1 : size - 1 ))
  fetch_chunk 0 "${end}" "${CHUNK}.cur" "${same}" || return 1
  while true; do
    # Fetch the next chunk while the current one is being extracted.
    start=$(( end + 1 ))
    next_pid=""
    if [ "${start}" -lt "${size}" ]; then
      end=$(( start + chunk < size ? start + chunk - 1 : size - 1 ))
      fetch_chunk "${start}" "${end}" "${CHUNK}.next" "${same}" >/dev/null &
      next_pid=$!
    fi
    if ! cat "${CHUNK}.cur"; then
      [ -n "${next_pid}" ] && kill "${next_pid}" 2>/dev/null
      return 1
    fi
    if [ $(( start * 100 / size )) -ge $(( percent + 5 )) ]; then
      percent=$(( start * 100 / size ))
      log "Download: ${percent}% of $(( size >> 20 )) MB."
    fi
    [ -z "${next_pid}" ] && return 0
    wait "${next_pid}" || return 1
    mv -f "${CHUNK}.next" "${CHUNK}.cur"
  done
}

download_into() {
  # $1: target directory that will become the `photon_data` index dir
  local target="$1" tmp="$1.dl" rc=0
  rm -rf "${tmp}" "${target}"
  mkdir -p "${tmp}"
  log "Streaming download + extraction: ${DUMP_URL}"
  stream_dump | pbzip2 -dc | tar -x -C "${tmp}" || rc=1
  rm -f "${CHUNK}".*
  # The GraphHopper dump contains a top-level 'photon_data' directory. Anything
  # else is not an index.
  if [ "${rc}" -ne 0 ]; then
    log "ERROR: download/extraction failed."
  elif is_empty "${tmp}/photon_data"; then
    log "ERROR: the archive does not contain a photon_data directory."
    rc=1
  else
    mv "${tmp}/photon_data" "${target}" || rc=1
  fi
  rm -rf "${tmp}"
  [ "${rc}" -eq 0 ] && log "Extraction finished into ${target}."
  return "${rc}"
}

# --- Photon JVM start/stop ---------------------------------------------------
start_jvm() {
  local opts=( -Xmx"${PHOTON_HEAP}" -jar "${PHOTON_JAR}" serve
               -data-dir "${DATA_ROOT}" -listen-ip 0.0.0.0 -listen-port 2322 )
  [ "${ENABLE_METRICS}" = "true" ] && opts+=( -metrics-enable )
  [ "${CORS_ANY}" = "true" ]       && opts+=( -cors-any )
  java "${opts[@]}" &
  JVM_PID=$!
  log "Photon started (PID ${JVM_PID}, heap ${PHOTON_HEAP})."
  # A signal received just before JVM_PID was set did not reach the JVM.
  if [ -f "${SHUTDOWN_FLAG}" ] || [ -f "${SWAP_FLAG}" ]; then stop_jvm; fi
}

# Asks the JVM to stop; wait_jvm waits for it. SIGKILL if it hangs.
stop_jvm() {
  [ -n "${JVM_PID}" ] && kill -TERM "${JVM_PID}" 2>/dev/null || return 0
  [ -n "${KILLER_PID}" ] && return 0
  ( sleep "${STOP_TIMEOUT}"
    log "Photon did not stop within ${STOP_TIMEOUT}s: SIGKILL."
    kill -KILL "${JVM_PID}" 2>/dev/null ) &
  KILLER_PID=$!
}

# `wait` also returns when a signal is received: only trust the end of the
# process. Renaming the index under a live JVM corrupts it.
wait_jvm() {
  while [ -n "${JVM_PID}" ] && kill -0 "${JVM_PID}" 2>/dev/null; do wait "${JVM_PID}"; done
  JVM_PID=""
  [ -n "${KILLER_PID}" ] && kill "${KILLER_PID}" 2>/dev/null
  KILLER_PID=""
}

# --- Signals -----------------------------------------------------------------
# USR1 (sent by the updater) = new index ready -> stop the JVM to swap.
# shellcheck disable=SC2329  # called by trap
on_swap() {
  log "Swap requested by the updater: stopping the current Photon instance."
  stop_jvm
}
# TERM/INT (container stop) = full clean shutdown.
# shellcheck disable=SC2329  # called by trap
on_term() {
  log "Shutdown signal received: clean stop."
  touch "${SHUTDOWN_FLAG}"
  [ -n "${UPDATER_PID}" ] && kill -TERM "${UPDATER_PID}" 2>/dev/null
  stop_jvm
}
trap on_swap USR1
trap on_term TERM INT

# --- Index swap --------------------------------------------------------------
# Every step is a rename and the flags tell which ones are done, so that a
# container killed at any point resumes at the next boot (see recover).
swap_index() {
  log "Index swap in progress..."
  touch "${VALIDATING}"
  if ! is_empty "${DATA}"; then
    rm -rf "${OLD}"
    [ -f "${CUR_MD5}" ] && cp -f "${CUR_MD5}" "${OLD_MD5}"
    mv "${DATA}" "${OLD}" || return 1
  fi
  mv "${NEW}" "${DATA}" || return 1
  finish_swap
}

finish_swap() {
  [ -f "${NEW_MD5}" ] && mv -f "${NEW_MD5}" "${CUR_MD5}"
  rm -f "${SWAP_FLAG}"
  log "Swap done. The previous index is kept until the new one answers."
}

accept_index() {
  rm -f "${VALIDATING}" "${OLD_MD5}" "${REJECTED_MD5}"
  rm -rf "${OLD}" &
  log "The new index answers: previous index removed."
}

restore_old_index() {
  # $1: reason
  log "ERROR: $1. Restoring the previous index."
  if ! is_empty "${DATA}"; then
    # Do not download this version again.
    [ -f "${CUR_MD5}" ] && cp -f "${CUR_MD5}" "${REJECTED_MD5}"
    rm -rf "${BAD}"
    mv "${DATA}" "${BAD}"
  fi
  mv "${OLD}" "${DATA}"
  if [ -f "${OLD_MD5}" ]; then mv -f "${OLD_MD5}" "${CUR_MD5}"; else rm -f "${CUR_MD5}"; fi
  rm -f "${VALIDATING}"
  rm -rf "${BAD}" &
}

# 0: the index answers, 1: it does not, 2: stopped or swapped meanwhile.
validate_index() {
  local deadline=$(( SECONDS + VALIDATION_TIMEOUT ))
  while kill -0 "${JVM_PID}" 2>/dev/null; do
    [ -f "${SHUTDOWN_FLAG}" ] && return 2
    if curl -fsS --max-time 5 -o /dev/null "http://localhost:2322/status" 2>/dev/null \
       && curl -fsS --max-time 30 -o /dev/null "http://localhost:2322/api?q=a&limit=1" 2>/dev/null; then
      return 0
    fi
    [ "${SECONDS}" -ge "${deadline}" ] && return 1
    pause 2
  done
  [ -f "${SHUTDOWN_FLAG}" ] && return 2
  return 1
}

# Resumes whatever the previous container left unfinished.
recover() {
  rm -rf "${BAD}" "${NEW}.dl" "${DATA}.dl" "${CHUNK}".*
  if [ -f "${SWAP_FLAG}" ]; then
    # NEW was complete: swap now (missing DATA = stopped between two renames).
    if ! is_empty "${NEW}"; then swap_index; else finish_swap; fi
  elif is_empty "${DATA}" && ! is_empty "${OLD}"; then
    restore_old_index "no active index at startup"
  fi
  if [ ! -f "${VALIDATING}" ]; then rm -rf "${OLD}" "${OLD_MD5}"; fi
  rm -rf "${NEW}" "${NEW_MD5}"
}

# --- Update loop (background process) -----------------------------------------
updater() {
  while true; do
    pause "${UPDATE_INTERVAL}"
    [ -f "${SHUTDOWN_FLAG}" ] && return 0
    if [ -f "${SWAP_FLAG}" ] || [ -f "${VALIDATING}" ]; then
      log "Previous update still in progress, will check again on the next cycle."
      continue
    fi

    log "Checking for a new dump version..."
    local rmd5 cur
    rmd5="$(fetch_remote_md5)"
    if [ -z "${rmd5}" ]; then
      log "Remote MD5 unavailable, will retry on the next cycle."
      continue
    fi
    cur="$(cat "${CUR_MD5}" 2>/dev/null || echo '')"

    if [ "${SKIP_MD5_CHECK}" != "true" ]; then
      if [ "${rmd5}" = "${cur}" ]; then
        log "Index already up to date (${rmd5}). No download."
        continue
      fi
      if [ "${rmd5}" = "$(cat "${REJECTED_MD5}" 2>/dev/null)" ]; then
        log "WARNING: version ${rmd5} was rejected (it did not answer). Waiting for the next one."
        continue
      fi
    fi

    log "New version detected (${cur:-<none>} -> ${rmd5}). Downloading in the background..."
    if download_into "${NEW}"; then
      echo "${rmd5}" > "${NEW_MD5}"
      touch "${SWAP_FLAG}"
      log "New index ready -> triggering the swap."
      kill -USR1 "${MAIN_PID}" 2>/dev/null || true
    else
      log "Download failed: keeping the current index."
      rm -rf "${NEW}" "${NEW_MD5}"
    fi
  done
}

# --- Bootstrap ---------------------------------------------------------------
if ! [[ "${UPDATE_INTERVAL}" =~ ^[0-9]+(\.[0-9]+)?[smhd]?$ ]]; then
  log "ERROR: invalid UPDATE_INTERVAL '${UPDATE_INTERVAL}' (expected e.g. 24h, 90m)."
  exit 1
fi
rm -f "${SHUTDOWN_FLAG}"
recover

if is_empty "${DATA}"; then
  if [ "${INITIAL_DOWNLOAD}" = "true" ]; then
    log "No index present: initial download (${PHOTON_REGION})."
    rmd5_initial="$(fetch_remote_md5)"
    # In the background, so that `docker stop` does not wait for the download.
    download_into "${DATA}" &
    download_pid=$!
    while kill -0 "${download_pid}" 2>/dev/null && [ ! -f "${SHUTDOWN_FLAG}" ]; do wait "${download_pid}"; done
    if [ -f "${SHUTDOWN_FLAG}" ]; then
      log "Stopped during the initial download."
      exit 0
    fi
    if is_empty "${DATA}"; then
      log "Initial download FAILED. Container will exit in 60s (restart policy)."
      pause 60
      exit 1
    fi
    echo "${rmd5_initial}" > "${CUR_MD5}"
    log "Initial index installed (version ${rmd5_initial:-unknown})."
  else
    log "INITIAL_DOWNLOAD=false and no index: starting Photon without data (likely to fail)."
  fi
fi

# Start the updater in the background.
updater &
UPDATER_PID=$!

# --- JVM supervisor loop -----------------------------------------------------
crashes=0          # of the index being validated
while [ ! -f "${SHUTDOWN_FLAG}" ]; do
  if [ -f "${SWAP_FLAG}" ]; then
    crashes=0
    if ! swap_index; then
      rm -f "${SWAP_FLAG}"
      if is_empty "${DATA}"; then restore_old_index "the swap failed"; else rm -f "${VALIDATING}"; fi
    fi
  fi

  start_jvm
  if [ -f "${VALIDATING}" ]; then
    validate_index
    case $? in
      0) accept_index ;;
      1)
        # A crash may be transient, silence for VALIDATION_TIMEOUT is not.
        crashes=$(( crashes + 1 ))
        if kill -0 "${JVM_PID}" 2>/dev/null || [ "${crashes}" -ge 3 ]; then
          stop_jvm
          wait_jvm
          if is_empty "${OLD}"; then
            rm -f "${VALIDATING}"      # nothing to go back to
          else
            restore_old_index "the new index does not answer"
          fi
          continue
        fi ;;
    esac
  fi
  wait_jvm

  if [ -f "${SHUTDOWN_FLAG}" ]; then break; fi
  if [ -f "${SWAP_FLAG}" ]; then continue; fi

  # Unexpected JVM exit (crash): restart with a backoff.
  log "Photon exited without swap or shutdown. Restarting in 5s."
  pause 5
done

log "Shutdown confirmed, supervisor terminated."
exit 0
