# Addok, the search engine of the Base Adresse Nationale, for the index that
# update.sh downloads. See "Base Adresse Nationale" in the README.
FROM python:3.15-slim-trixie AS build
RUN apt-get update && apt-get install -y --no-install-recommends gcc g++ libc6-dev
COPY requirements.txt .
RUN pip install --no-cache-dir --prefix=/install -r requirements.txt

FROM python:3.15-slim-trixie
COPY --from=build /install /usr/local
COPY entrypoint.sh /entrypoint.sh
# The index comes with its addresses in SQLite. Its addok.conf does not say so: Addok
# 1.0 used the plugin as soon as it was installed, Addok 1.3 finds nothing without it.
ENV ADDOK_CONFIG_MODULE=/data/addok.conf \
    ADDOK_DOCUMENT_STORE_PYPATH=addok_sqlite_store.SQLiteStore \
    SQLITE_DB_PATH=/data/addok.db \
    PYTHONDONTWRITEBYTECODE=1
USER nobody
EXPOSE 7878
ENTRYPOINT ["/entrypoint.sh"]
