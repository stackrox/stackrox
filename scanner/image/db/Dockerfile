FROM quay.io/sclorg/postgresql-15-c9s:latest AS pg15-source
FROM quay.io/sclorg/postgresql-16-c9s:latest

USER root

ENV LANG="en_US.utf8"

# This will be ignored if empty in the init script.
COPY --link init-bundles/db-init.dump.zst /db-init.dump.zst

# Copy PG15 extensions from the PG15 image to PG15 lib directory for fallback
COPY --from=pg15-source /usr/lib64/pgsql/uuid-ossp.so /usr/lib64/pgsql/postgresql-15/lib/

RUN --mount=type=cache,target=/var/cache/dnf,sharing=locked \
    --mount=type=cache,target=/var/cache/yum,sharing=locked \
    dnf upgrade -y --nobest && \
    dnf install -y --setopt=install_weak_deps=0 --nodocs pg_repack && \
    update-crypto-policies --set DEFAULT:PQ && \
    localedef -f UTF-8 -i en_US en_US.UTF-8 && \
    mkdir -p /var/lib/postgresql && \
    groupmod -g 70 postgres && \
    usermod -u 70 postgres -d /var/lib/postgresql && \
    chown -R postgres:postgres /var/lib/postgresql && \
    chown -R postgres:postgres /var/run/postgresql && \
    chown -R postgres /var/lib/pgsql && \
    chown -R postgres /opt/app-root && \
    # Cleanup - cache mounts are automatically unmounted, no need to clean
    rpm --verbose -e --nodeps $(rpm -qa \
        # Not needed by postgres, carry unfixable CVEs
        'libcurl*' 'vim*' \
        # Flagged by "Curl in Image" and "Red Hat Package Manager in Image" default policies
        'curl*' '*rpm*' '*dnf*' '*libsolv*' '*hawkey*' 'yum*') && \
    mkdir /docker-entrypoint-initdb.d

COPY --link scripts/docker-entrypoint.sh scripts/init-entrypoint.sh scripts/cert-watcher.sh /usr/local/bin/

ARG LABEL_VERSION
ARG LABEL_RELEASE
ARG QUAY_TAG_EXPIRATION

# Bake the image version in so init-entrypoint.sh can detect downgrades without
# relying on the version being parsed out of the image ref at deploy time.
ENV BUILD_TAG="${LABEL_VERSION}"

LABEL name="scanner-v4-db" \
      vendor="StackRox" \
      maintainer="https://stackrox.io/" \
      summary="Static vulnerability scanner database for the StackRox Security Platform" \
      description="This image supports static vulnerability scanning for the StackRox Security Platform." \
      version="${LABEL_VERSION}" \
      release="${LABEL_RELEASE}" \
      quay.expires-after="${QUAY_TAG_EXPIRATION}"

STOPSIGNAL SIGINT

# This is equivalent to postgres:postgres.
USER 70:70

ENTRYPOINT ["docker-entrypoint.sh"]

EXPOSE 5432
CMD ["postgres", "-c", "config_file=/etc/stackrox.d/config/postgresql.conf"]
