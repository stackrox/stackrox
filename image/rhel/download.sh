#!/usr/bin/env bash

set -euo pipefail

arch=$(uname -m)
postgres_major="${PG_VERSION:-15}"
goarch="$arch"
dnf_list_args=()
if [[ "$arch" == "x86_64" ]]; then
    goarch="amd64"
elif [[ "$arch" == "aarch64" ]]; then
    goarch="arm64"
    dnf_list_args=('--nogpgcheck')
elif [[ "$arch" == "arm64" ]]; then
    arch="aarch64"
    dnf_list_args=('--nogpgcheck')
fi

output_dir="/output"
mkdir -p "${output_dir}/go/bin"
if [[ "$DEBUG_BUILD" == "yes" ]]; then
  if [[ "$goarch" == "amd64" || "$goarch" == "arm64" ]]; then
    dnf install -y golang
    if [[ "$OSTYPE" != "linux-gnu"* ]]; then
      GOBIN='' GOOS=linux GOARCH="${goarch}" GOPATH="${output_dir}/go" go install github.com/go-delve/delve/cmd/dlv@latest
      mv "${output_dir}/go/bin/linux_${goarch}/dlv" "${output_dir}/go/bin/dlv"
      rm -r "${output_dir}/go/bin/linux_${goarch}"
    else
      GOBIN="${output_dir}/go/bin" go install github.com/go-delve/delve/cmd/dlv@latest
    fi
  else
    echo "WARNING: Architecture ${goarch} is not supported by delve. Debugging won't be available"
  fi
fi

mkdir -p "$output_dir/rpms"

if [[ "$arch" == "s390x" ]]; then
  # PGDG publishes no s390x RPMs, so the clients come from CentOS Stream instead.
  # The module stream must be enabled explicitly: plain "postgresql" resolves to
  # the distro default, which is older than the central-db server and so cannot
  # dump it.
  rpm --import /tmp/RPM-GPG-KEY-CentOS-Official
  centos_repo="--repofrompath=centos-appstream,https://mirror.stream.centos.org/9-stream/AppStream/${arch}/os/"
  dnf "$centos_repo" module enable -y "postgresql:${postgres_major}"
  dnf "$centos_repo" install -y --downloadonly --downloaddir=/tmp postgresql postgresql-private-libs
  mv /tmp/postgresql-private-libs-*.rpm "${output_dir}/rpms/postgres-libs.rpm"
  mv /tmp/postgresql-*.rpm "${output_dir}/rpms/postgres.rpm"
else
  pg_rhel_major=9

  repo_url="https://download.postgresql.org/pub/repos/yum/${postgres_major}/redhat/rhel-${pg_rhel_major}-${arch}/"
  # TEMPORARY workaround (2026-12-12), remove once the CDN entry expires:
  # The download.postgresql.org CDN serves a stale repomd.xml for the
  # yum/15/redhat/rhel-9-ppc64le repository whose repodata files return 404,
  # which breaks all ppc64le main image builds. An extra slash after "yum"
  # resolves to the same repository but is a different cache key, and that
  # entry currently serves the up-to-date index.
  if [[ "$arch" == "ppc64le" && "$postgres_major" == "15" ]]; then
    repo_url="https://download.postgresql.org/pub/repos/yum//${postgres_major}/redhat/rhel-${pg_rhel_major}-${arch}/"
  fi
  postgres_rpm_url="$(dnf -y download --destdir=. --disablerepo='*' "--repofrompath=temp,${repo_url}" -y "postgresql${postgres_major}.${arch}" --url --quiet)"
  postgres_libs_rpm_url="$(dnf -y download --destdir=. --disablerepo='*' "--repofrompath=temp,${repo_url}" -y "postgresql${postgres_major}-libs.${arch}" --url --quiet)"

  echo "Downloading ${postgres_rpm_url}..."
  curl --retry 3 -sS --fail -o "${output_dir}/rpms/postgres.rpm" "${postgres_rpm_url}"
  echo "Downloading ${postgres_libs_rpm_url}..."
  curl --retry 3 -sS --fail -o "${output_dir}/rpms/postgres-libs.rpm" "${postgres_libs_rpm_url}"
fi

echo "Done"
