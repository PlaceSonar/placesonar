# syntax=docker/dockerfile:1

###############################################################################
# Stage 1 — fetch the official Photon jar (OpenSearch)                        #
# The jar is baked into the image (reproducible build, no runtime download).  #
###############################################################################
FROM eclipse-temurin:21-jre-jammy AS fetch

ARG PHOTON_VERSION=1.2.0
# In 1.x the jar is unified (runs on OpenSearch). For 0.7.x releases the
# photon-opensearch-<ver>.jar variant was required: override PHOTON_JAR_URL.
ARG PHOTON_JAR_URL=https://github.com/komoot/photon/releases/download/${PHOTON_VERSION}/photon-${PHOTON_VERSION}.jar

RUN apt-get update \
 && apt-get install -y --no-install-recommends curl ca-certificates \
 && rm -rf /var/lib/apt/lists/*

RUN curl -fSL --retry 3 --retry-delay 5 -o /photon.jar "${PHOTON_JAR_URL}" \
 && test -s /photon.jar

###############################################################################
# Stage 2 — lightweight runtime                                               #
###############################################################################
FROM eclipse-temurin:21-jre-jammy

# pbzip2 = parallel bzip2 decompression (the planet dump is ~64 GB)
# curl   = download dumps + healthcheck
RUN apt-get update \
 && apt-get install -y --no-install-recommends curl ca-certificates pbzip2 tar \
 && rm -rf /var/lib/apt/lists/*

# Non-root user (PUID/PGID configurable at build time)
ARG PUID=9011
ARG PGID=9011
RUN groupadd -g ${PGID} photon \
 && useradd -u ${PUID} -g ${PGID} -d /data -M -s /usr/sbin/nologin photon \
 && mkdir -p /opt/photon /data \
 && chown -R photon:photon /data

# Keep the jar outside the data volume so the image can be upgraded without
# touching the photon_data volume.
COPY --from=fetch /photon.jar /opt/photon/photon.jar
COPY entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod +x /usr/local/bin/entrypoint.sh

USER photon
WORKDIR /data

ENV PHOTON_JAR=/opt/photon/photon.jar \
    DATA_ROOT=/data \
    PHOTON_HEAP=8G \
    PHOTON_REGION=planet \
    UPDATE_INTERVAL=24h \
    INITIAL_DOWNLOAD=true \
    ENABLE_METRICS=false \
    CORS_ANY=false \
    BASE_URL=https://download1.graphhopper.com/public

EXPOSE 2322

# /status returns 200 + the data date once Photon is ready.
# Long start-period: the first boot includes the dump download/extraction.
HEALTHCHECK --interval=30s --timeout=5s --start-period=300s --retries=10 \
  CMD curl -fsS http://localhost:2322/status || exit 1

ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
