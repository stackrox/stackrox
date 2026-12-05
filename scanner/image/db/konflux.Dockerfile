FROM registry.redhat.io/rhel9/postgresql-15:latest@sha256:b58a19dab304e1eff71770947867910221511d0ff147bf5eb3a522c4458e40cd AS pg15-source
FROM registry.redhat.io/rhel9/postgresql-16:latest@sha256:cb212b8e183cb56efb2afd5854c88286c07e7a3f3ab85e9fc4b0240e2847d730

ARG BUILD_TAG
RUN if [[ "$BUILD_TAG" == "" ]]; then >&2 echo "error: required BUILD_TAG arg is unset"; exit 6; fi

LABEL \
    com.redhat.component="rhacs-scanner-v4-db-container" \
    com.redhat.license_terms="https://www.redhat.com/agreements" \
    description="Scanner v4 Database Image for Red Hat Advanced Cluster Security for Kubernetes" \
    io.k8s.description="Scanner v4 Database Image for Red Hat Advanced Cluster Security for Kubernetes" \
    io.k8s.display-name="scanner-v4-db" \
    io.openshift.tags="rhacs,scanner-v4-db,stackrox" \
    maintainer="Red Hat, Inc." \
    name="advanced-cluster-security/rhacs-scanner-v4-db-rhel9" \
    # Custom Snapshot creation in `operator-bundle-pipeline` depends on source-location label to be set correctly.
    source-location="https://github.com/stackrox/stackrox" \
    summary="Scanner v4 DB for Red Hat Advanced Cluster Security for Kubernetes" \
    url="https://catalog.redhat.com/software/container-stacks/detail/60eefc88ee05ae7c5b8f041c" \
    # We must set version label to prevent inheriting value set in the base stage.
    version="${BUILD_TAG}" \
    # Release label is required by EC although has no practical semantics.
    # We also set it to not inherit one from a base stage in case it's RHEL or UBI.
    release="1"

# Bake the image version in so init-entrypoint.sh can detect downgrades without
# relying on the version being parsed out of the image ref at deploy time.
ENV BUILD_TAG="${BUILD_TAG}"

USER root

RUN update-crypto-policies --set DEFAULT:PQ

# Copy required PG15 extensions from the PG15 image to PG15 lib directory for fallback
COPY --from=pg15-source /usr/lib64/pgsql/uuid-ossp.so /usr/lib64/pgsql/postgresql-15/lib/

COPY \
     scanner/image/db/scripts/docker-entrypoint.sh \
     scanner/image/db/scripts/init-entrypoint.sh \
     scanner/image/db/scripts/cert-watcher.sh \
     /usr/local/bin/

RUN dnf install -y --setopt=install_weak_deps=0 --nodocs pg_repack && \
    localedef -f UTF-8 -i en_US en_US.UTF-8 && \
    mkdir -p /var/lib/postgresql && \
    groupmod -g 70 postgres && \
    usermod -u 70 postgres -d /var/lib/postgresql && \
    chown -R postgres:postgres /var/lib/postgresql && \
    chown -R postgres:postgres /var/run/postgresql && \
    # Update ownership of directories that are owned by the original postgres uid.
    chown -R postgres /var/lib/pgsql && chown -R postgres /opt/app-root && \
    dnf clean all && \
    rpm --verbose -e --nodeps $(rpm -qa \
        # Not needed by postgres, carry unfixable CVEs
        'libcurl*' 'vim*' 'rsync*' \
        # Flagged by "Curl in Image" and "Red Hat Package Manager in Image" default policies
        'curl*' '*rpm*' '*dnf*' '*libsolv*' '*hawkey*' 'yum*') && \
    rm -rf /var/cache/dnf /var/cache/yum

COPY LICENSE /licenses/LICENSE

ENV LANG=en_US.utf8

STOPSIGNAL SIGINT

USER 70:70

ENTRYPOINT ["docker-entrypoint.sh"]

EXPOSE 5432
CMD ["postgres", "-c", "config_file=/etc/stackrox.d/config/postgresql.conf"]
