# Same base and tools as the real image, with a fake JVM and a faulty mirror.
FROM ubuntu:22.04
RUN apt-get update \
 && apt-get install -y --no-install-recommends curl ca-certificates pbzip2 tar python3 \
 && rm -rf /var/lib/apt/lists/* \
 && useradd -u 9011 -d /data -M photon && mkdir -p /data && chown photon /data
COPY tests/fake-java /usr/local/bin/java
COPY tests/mirror.py /mirror.py
COPY entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod +x /usr/local/bin/java /usr/local/bin/entrypoint.sh
USER photon
WORKDIR /data
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
