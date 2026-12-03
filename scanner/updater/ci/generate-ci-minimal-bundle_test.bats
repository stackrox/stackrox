#!/usr/bin/env bats

setup() {
  repo_root="$BATS_TEST_DIRNAME/../../.."
  work_dir="$(mktemp -d)"
  source_dir="$work_dir/source"
  output_file="$work_dir/vulnerabilities.zip"
  mkdir -p "$source_dir" "$work_dir/testdata" "$work_dir/groovy"
  printf '%s\n' 'CVE-2024-0001' > "$work_dir/testdata/cves.txt"
  printf '%s\n' '{"distributions":{"ubuntu/20.04":{"apt":true},"alpine/3.17":{"nghttp2":true}},"repositories":{"maven":{"org.apache.struts:struts2-core":true},"rhel":{"wanted":true}}}' > "$work_dir/packages.json"
  export CI_MINIMAL_PACKAGE_SELECTION="$work_dir/packages.json"
  export CI_MINIMAL_SCANNER_TEST_CASES="$work_dir/scanner-cases.json"
  printf '%s\n' '[]' > "$CI_MINIMAL_SCANNER_TEST_CASES"
  create_fixture
}

@test "active Scanner expectations require matching records" {
  cat > "$CI_MINIMAL_SCANNER_TEST_CASES" <<'JSON'
[
  {"namespace":"ubuntu:22.04","expected_features":[{"Name":"unrelated","Vulnerabilities":[{"Name":"CVE-2024-0001"}]}]},
  {"disabled_reason":"fixture disabled","namespace":"ubuntu:22.04","expected_features":[{"Name":"unrelated","Vulnerabilities":[{"Name":"CVE-2024-9990"}]}]}
]
JSON
  run_generator
  [ "$status" -eq 0 ]
  for change in '.[0].namespace = "ubuntu:22.10"' '.[0].expected_features[0].Name = "other-package"'; do
    jq "$change" "$work_dir/scanner-cases.json" > "$work_dir/missing.json"
    CI_MINIMAL_SCANNER_TEST_CASES="$work_dir/missing.json" run_generator
    [ "$status" -ne 0 ]
    [[ "$output" == *'missing Scanner test findings'*'CVE-2024-0001'* ]]
  done
}

teardown() {
  rm -rf "$work_dir"
}

create_record() {
  local kind=$1 name=$2 package=$3 did=$4 version=$5 fixed=$6 score=${7:-0}
  if [[ "$kind" == vulnerability ]]; then
    jq -cn --arg name "$name" --arg package "$package" --arg did "$did" \
      --arg version "$version" --arg fixed "$fixed" \
      '{Updater:"fixture",Fingerprint:"fixture",Date:"2026-01-01T00:00:00Z",Ref:"10000000-0000-4000-8000-000000000001",Kind:"vulnerability",Vuln:{name:$name,links:"https://example.test/\($name)",package:{name:$package},distribution:{did:$did,version_id:$version},fixed_in_version:$fixed}}'
  else
    jq -cn --arg name "$name" --argjson score "$score" \
      '{Updater:"fixture",Fingerprint:"fixture",Date:"2026-01-01T00:00:00Z",Ref:"10000000-0000-4000-8000-000000000001",Kind:"enrichment",Enrichment:{Tags:[$name],Enrichment:{id:$name,descriptions:[{value:"fixture description"}],references:[{url:"https://example.test/"}],metrics:{cvssMetricV3:[{cvssData:{baseScore:$score}}]}}}}'
  fi
}

create_fixture() {
  local alpine="$work_dir/alpine.json" debian="$work_dir/debian.json" nvd="$work_dir/nvd.json"
  {
    create_record vulnerability CVE-2024-0001 unrelated ubuntu 22.04 1
    create_record vulnerability CVE-2024-0001 busybox alpine 3.9 1
    create_record vulnerability CVE-2024-0002 busybox alpine 3.9 1
    create_record vulnerability CVE-2019-9511 nginx alpine 3.9 1
    create_record vulnerability CVE-2024-0003 nginx alpine 3.8 1
    create_record vulnerability CVE-2024-0004 nghttp2 alpine 3.17 1
    create_record vulnerability CVE-2024-0005 nghttp2 alpine 3.16 1
  } > "$alpine"
  {
    create_record vulnerability CVE-2024-0001 debian-pkg debian 12 1
    create_record vulnerability CVE-2024-0003 debian-pkg debian 12 2
  } > "$debian"
  {
    create_record enrichment CVE-2024-0001 '' '' '' '' '' 8
    create_record enrichment CVE-2024-0003 '' '' '' '' '' 8
    create_record enrichment CVE-2019-9511 '' '' '' '' '' 8
    create_record enrichment CVE-2017-7529 '' '' '' '' '' 4
    create_record enrichment CVE-2018-16843 '' '' '' '' '' 4
    create_record enrichment CVE-2018-16844 '' '' '' '' '' 4
    create_record enrichment CVE-2018-16845 '' '' '' '' '' 4
    create_record enrichment CVE-2019-9511 '' '' '' '' '' 8
    create_record enrichment CVE-2019-9513 '' '' '' '' '' 4
    create_record enrichment CVE-2019-9516 '' '' '' '' '' 4
    create_record enrichment CVE-2019-20372 '' '' '' '' '' 4
    create_record enrichment CVE-2017-5638 '' '' '' '' '' 10
    create_record enrichment CVE-2024-9999 '' '' '' '' '' 4
    create_record enrichment unused '' '' '' '' '' 4 | jq '.Enrichment = {Tags:null,Enrichment:null}'
  } > "$nvd"
  zstd -q -T1 -f "$alpine" -o "$source_dir/alpine.json.zst"
  zstd -q -T1 -f "$debian" -o "$source_dir/debian.json.zst"
  zstd -q -T1 -f "$nvd" -o "$source_dir/nvd.json.zst"
  {
    create_record vulnerability CVE-2024-0001 unrelated ubuntu 22.04 1 |
      jq '.Vuln.name += " on Ubuntu 22.04 LTS (jammy) - low"'
    create_record vulnerability CVE-2024-9999 apt ubuntu 20.04 1
    create_record vulnerability CVE-2024-9998 apt ubuntu 22.04 1
    create_record vulnerability CVE-2024-00010 unrelated ubuntu 22.04 1
  } | zstd -q -c > "$source_dir/ubuntu.json.zst"
  create_record vulnerability GHSA-example org.apache.struts:struts2-core '' '' 2.3.32 |
    jq '.Vuln |= (del(.distribution) + {repository:{name:"maven"}, Aliases:[{space:"CVE",name:"2017-5638"}]})' |
    zstd -q -c > "$source_dir/osv.json.zst"
  {
    zstd -dcq "$source_dir/osv.json.zst"
    create_record vulnerability CVE-2024-0001 '' '' '' 1
  } | zstd -qc > "$work_dir/osv-with-empty-package.json.zst"
  mv "$work_dir/osv-with-empty-package.json.zst" "$source_dir/osv.json.zst"
  create_record vulnerability CVE-2024-0001 manual-pkg '' '' 1 |
    jq '.Vuln |= (del(.distribution) + {repository:{name:"maven"}})' |
    zstd -q -c > "$source_dir/manual.json.zst"
  create_record vulnerability CVE-2024-0001 rhel-pkg '' '' 1 |
    jq '.Vuln |= (del(.distribution) + {repository:{name:"rhel",cpe:"cpe:2.3:o:redhat:enterprise_linux:9:*:*:*:*:*:*:*"},links:"https://example.test/RHSA-2024:0001"})' |
    zstd -q -c > "$source_dir/rhel-vex.json.zst"
  create_record enrichment RHSA-2024:0001 '' '' '' '' '' 8 |
    jq '.Enrichment.Enrichment |= {name:.id,severity:"Important"}' |
    zstd -q -c > "$source_dir/stackrox-rhel-csaf.json.zst"
  create_record vulnerability ALAS2-2024-2442 nss-sysinit amzn 2 1 |
    zstd -q -c > "$source_dir/aws.json.zst"
  create_record vulnerability ELSA-2024-0001 libgcrypt ol 8 1 |
    jq '.Vuln.links = "https://example.test/CVE-2024-0001.html"' |
    zstd -q -c > "$source_dir/oracle.json.zst"
  create_record vulnerability 'PHSA-2024:00001 curl Security Update.' curl photon 3.0 1 |
    jq '.Vuln.links = "https://example.test/detail?vulnId=CVE-2024-0001"' |
    zstd -q -c > "$source_dir/photon.json.zst"
  printf '%s\n' 'ALAS2-2024-2442' >> "$work_dir/testdata/cves.txt"
  (cd "$source_dir" && ZIPOPT='' zip -q -X source.zip ./*.json.zst)
}

@test "advisory identifiers and linked CVEs select native distro records" {
  run_generator
  [ "$status" -eq 0 ]
  for source in aws oracle photon; do
    unzip -p "$output_file" "$source.json.zst" | zstd -dc > "$work_dir/$source-output.jsonl"
    jq -e -s 'length > 0 and all(.[]; .Kind == "vulnerability")' "$work_dir/$source-output.jsonl"
  done
}

@test "RHEL advisory references select native CVEs and their enrichment" {
  {
    create_record vulnerability CVE-2024-7777 rhel-pkg '' '' 1 |
      jq '.Vuln.links = "https://example.test/RHSA-2024:0001"'
    create_record vulnerability CVE-2024-7777 rhel-pkg '' '' 2 |
      jq '.Vuln.Invert = true'
    create_record vulnerability CVE-2024-8888 wanted '' '' 1 |
      jq '.Vuln.repository.name = "rhel"'
    create_record vulnerability CVE-2024-8889 wanted '' '' 1 |
      jq '.Vuln.repository.name = "another-repository"'
  } | zstd -q -c > "$source_dir/rhel-vex.json.zst"
  (cd "$source_dir" && ZIPOPT='' zip -q -X source.zip rhel-vex.json.zst)
  printf '%s\n' 'RHSA-2024:0001' >> "$work_dir/testdata/cves.txt"
  run_generator
  [ "$status" -eq 0 ]
  unzip -p "$output_file" rhel-vex.json.zst | zstd -dc > "$work_dir/rhel-output.jsonl"
  jq -e -s 'length == 3 and any(.[]; .Vuln.Invert == true) and
    any(.[]; .Vuln.name == "CVE-2024-8888") and all(.[]; .Vuln.name != "CVE-2024-8889")' "$work_dir/rhel-output.jsonl"
  unzip -p "$output_file" stackrox-rhel-csaf.json.zst | zstd -dc > "$work_dir/csaf-output.jsonl"
  jq -e -s 'any(.[]; .Enrichment.Enrichment.name == "RHSA-2024:0001")' "$work_dir/csaf-output.jsonl"
}

run_generator() {
  local source_zip="$source_dir/source.zip"
  if [[ $# -gt 0 && "$1" == *.zip ]]; then
    source_zip=$1
    shift
  fi
  run env SOURCE_BUNDLE_ZIP="$source_zip" \
    CI_MINIMAL_OUTPUT_PATH="$output_file" \
    CI_MINIMAL_TEST_CVE_PATHS="$work_dir/testdata:$work_dir/groovy" \
    CI_MINIMAL_PACKAGE_SELECTION="$work_dir/packages.json" \
    "$repo_root/scanner/updater/ci/generate-ci-minimal-bundle.sh" "$@"
}

@test "QA sources retain package coverage, CVE aliases, and source-specific enrichment" {
  run_generator
  [ "$status" -eq 0 ]
  unzip -p "$output_file" ubuntu.json.zst | zstd -dc > "$work_dir/ubuntu-output.jsonl"
  jq -e -s 'any(.[]; .Vuln.name == "CVE-2024-9999") and all(.[]; .Vuln.name != "CVE-2024-9998")' "$work_dir/ubuntu-output.jsonl"
  jq -e -s 'any(.[]; .Vuln.name == "CVE-2024-0001 on Ubuntu 22.04 LTS (jammy) - low") and all(.[]; .Vuln.name != "CVE-2024-00010")' "$work_dir/ubuntu-output.jsonl"
  unzip -p "$output_file" osv.json.zst | zstd -dc > "$work_dir/osv-output.jsonl"
  jq -e -s 'all(.[]; .Vuln.package.name != "")' "$work_dir/osv-output.jsonl"
  jq -e -s 'any(.[]; .Vuln.Aliases[0].name == "2017-5638" and .Vuln.repository.name == "maven" and .Vuln.distribution == null)' "$work_dir/osv-output.jsonl"
  unzip -p "$output_file" stackrox-rhel-csaf.json.zst | zstd -dc > "$work_dir/csaf-output.jsonl"
  jq -e -s 'any(.[]; .Enrichment.Enrichment.name == "RHSA-2024:0001")' "$work_dir/csaf-output.jsonl"
  unzip -p "$output_file" nvd.json.zst | zstd -dc > "$work_dir/nvd-output.jsonl"
  jq -e -s 'any(.[]; .Enrichment.Enrichment.id == "CVE-2024-9999") and any(.[]; .Enrichment.Enrichment.id == "CVE-2017-5638")' "$work_dir/nvd-output.jsonl"
}

@test "filters preserve boundaries and validates required coverage" {
  run_generator "$@"
  [ "$status" -eq 0 ]
  unzip -t "$output_file"
  unzip -p "$output_file" alpine.json.zst > "$work_dir/output-alpine.zst"
  alpine_records="$(zstd -dc "$work_dir/output-alpine.zst")"
  [[ "$alpine_records" == *'"name":"CVE-2024-0001"'* ]]
  [[ "$alpine_records" == *'"name":"CVE-2024-0002"'* ]]
  [[ "$alpine_records" == *'"name":"CVE-2019-9511"'* ]]
  [[ "$alpine_records" != *'"name":"CVE-2024-0003"'* ]]
  [[ "$alpine_records" == *'"name":"CVE-2024-0004"'* ]]
  [[ "$alpine_records" != *'"name":"CVE-2024-0005"'* ]]
  unzip -p "$output_file" debian.json.zst | zstd -dc > "$work_dir/output-debian.jsonl"
  [ "$(wc -l < "$work_dir/output-debian.jsonl")" -eq 1 ]
  unzip -p "$output_file" nvd.json.zst | zstd -dc > "$work_dir/output-nvd.jsonl"
  [ "$(jq -s length "$work_dir/output-nvd.jsonl")" -eq 12 ]
}

@test "CVE aliases select records even without a package selector" {
  printf '%s\n' 'CVE-2017-5638' >> "$work_dir/testdata/cves.txt"
  printf '%s\n' '{"distributions":{},"repositories":{}}' > "$work_dir/packages.json"
  run_generator
  [ "$status" -eq 0 ]
  unzip -p "$output_file" osv.json.zst | zstd -dc | jq -e 'select(.Vuln.name == "GHSA-example")'
}

@test "missing QA matching data or enrichment prevents publication" {
  printf '%s\n' 'CVE-2017-5638' >> "$work_dir/testdata/cves.txt"
  printf one > "$output_file"
  zstd -dcq "$source_dir/osv.json.zst" | jq 'del(.Vuln.Aliases)' | zstd -qc > "$work_dir/osv.json.zst"
  (cd "$work_dir" && ZIPOPT='' zip -q -X "$source_dir/source.zip" osv.json.zst)
  run_generator
  [ "$status" -ne 0 ]
  [[ "$output" == *'missing QA vulnerability: CVE-2017-5638'* ]]
  [ "$(cat "$output_file")" = one ]

  create_fixture
  jq 'select(.Enrichment.Enrichment.id != "CVE-2017-5638")' "$work_dir/nvd.json" | zstd -qc > "$source_dir/nvd.json.zst"
  (cd "$source_dir" && ZIPOPT='' zip -q -X source.zip nvd.json.zst)
  run_generator
  [ "$status" -ne 0 ]
  [[ "$output" == *'missing QA enrichment: CVE-2017-5638'* ]]
  [ "$(cat "$output_file")" = one ]
}

@test "production bundles prefix is supported and ambiguous members fail safely" {
  mkdir "$work_dir/prefixed"
  cp -r "$source_dir" "$work_dir/prefixed/bundles"
  (cd "$work_dir/prefixed" && ZIPOPT='' zip -q -X "$work_dir/prefixed.zip" bundles/*.json.zst)
  run_generator "$work_dir/prefixed.zip"
  [ "$status" -eq 0 ]
  cp "$output_file" "$work_dir/original.zip"
  (cd "$source_dir" && ZIPOPT='' zip -q -X "$work_dir/prefixed.zip" alpine.json.zst)
  run_generator "$work_dir/prefixed.zip"
  [ "$status" -ne 0 ]
  cmp "$output_file" "$work_dir/original.zip"
}

@test "invalid envelopes among valid records and checksum mismatches fail before publication" {
  printf one > "$output_file"
  printf '%s\n' '{"Kind":"vulnerability"}' >> "$work_dir/alpine.json"
  zstd -q -c "$work_dir/alpine.json" > "$source_dir/alpine.json.zst"
  (cd "$source_dir" && ZIPOPT='' zip -q -X source.zip alpine.json.zst)
  run_generator
  [ "$status" -ne 0 ]
  [ "$(cat "$output_file")" = one ]
  export SOURCE_BUNDLE_SHA256=invalid
  run_generator
  [ "$status" -ne 0 ]
  [[ "$output" == *'source SHA256 mismatch'* ]]
  [ "$(cat "$output_file")" = one ]
}

@test "empty selections, malformed records, and missing members fail safely" {
  original_bundle="$work_dir/original-one"
  printf one > "$output_file"
  cp "$output_file" "$original_bundle"

  : > "$work_dir/testdata/cves.txt"
  run_generator "$@"
  [ "$status" -ne 0 ]
  cmp "$original_bundle" "$output_file"

  printf '{malformed\n' > "$work_dir/alpine.json"
  zstd -q -c "$work_dir/alpine.json" > "$source_dir/alpine.json.zst"
  (cd "$source_dir" && ZIPOPT='' zip -q -X source.zip alpine.json.zst)
  run_generator "$@"
  [ "$status" -ne 0 ]
  cmp "$original_bundle" "$output_file"

  cp "$source_dir/source.zip" "$work_dir/missing.zip"
  (cd "$work_dir" && zip -q -d missing.zip nvd.json.zst)
  run_generator "$work_dir/missing.zip"
  [ "$status" -ne 0 ]
  cmp "$original_bundle" "$output_file"
}

@test "corrupt NVD zstd fails before replacing the destination" {
  printf original > "$output_file"
  printf corrupt > "$source_dir/nvd.json.zst"
  (cd "$source_dir" && ZIPOPT='' zip -q -X source.zip nvd.json.zst)
  run_generator
  [ "$status" -ne 0 ]
  [[ "$output" == *'read ZIP member "nvd.json.zst"'*'magic number mismatch'* ]]
  [ "$(cat "$output_file")" = original ]
}

@test "file URL cannot overwrite its source archive" {
  local source="$work_dir/source archive.zip"
  cp "$source_dir/source.zip" "$source"
  run env SOURCE_BUNDLE_ZIP= SOURCE_BUNDLE_URL="file://localhost$work_dir/source%20archive.zip" \
    CI_MINIMAL_OUTPUT_PATH="$source" \
    "$repo_root/scanner/updater/ci/generate-ci-minimal-bundle.sh"
  [ "$status" -ne 0 ]
  [[ "$output" == *'source and output ZIP paths must differ'* ]]
  cmp "$source_dir/source.zip" "$source"
}

@test "cache reuse and URL download honor precedence" {
  cache="$work_dir/cache.zip"
  cp "$source_dir/source.zip" "$cache"
  run env SOURCE_BUNDLE_ZIP="$cache" SOURCE_BUNDLE_URL=http://127.0.0.1:1/absent \
    CI_MINIMAL_OUTPUT_PATH="$output_file" \
    CI_MINIMAL_TEST_CVE_PATHS="$work_dir/testdata:$work_dir/groovy" \
    "$repo_root/scanner/updater/ci/generate-ci-minimal-bundle.sh"
  [ "$status" -eq 0 ]

  download_cache="$work_dir/downloaded.zip"
  run env SOURCE_BUNDLE_ZIP="$download_cache" SOURCE_BUNDLE_URL="file://$source_dir/source.zip" \
    CI_MINIMAL_OUTPUT_PATH="$output_file" \
    CI_MINIMAL_TEST_CVE_PATHS="$work_dir/testdata:$work_dir/groovy" \
    "$repo_root/scanner/updater/ci/generate-ci-minimal-bundle.sh"
  [ "$status" -eq 0 ]
  [ -s "$download_cache" ]
}

@test "repeated generation is identical and ignores ZIPOPT" {
  run env ZIPOPT=-9 SOURCE_BUNDLE_ZIP="$source_dir/source.zip" \
    CI_MINIMAL_OUTPUT_PATH="$output_file" \
    CI_MINIMAL_TEST_CVE_PATHS="$work_dir/testdata:$work_dir/groovy" \
    "$repo_root/scanner/updater/ci/generate-ci-minimal-bundle.sh" --check-reproducible
  [ "$status" -eq 0 ]
}

@test "operation fingerprints change with selected payloads" {
  touch -d '2026-01-02T03:04:06Z' "$source_dir/source.zip"
  run_generator
  [ "$status" -eq 0 ]
  original=$(unzip -p "$output_file" debian.json.zst | zstd -dc | jq -r '.Fingerprint')

  jq '.Date = "2026-01-02T00:00:00Z" | .Ref = "10000000-0000-4000-8000-000000000002" | .Fingerprint = "updated"' \
    "$work_dir/debian.json" > "$work_dir/reissued.json"
  zstd -qf "$work_dir/reissued.json" -o "$source_dir/debian.json.zst"
  (cd "$source_dir" && ZIPOPT='' zip -q -X source.zip debian.json.zst)
  touch -d '2026-01-02T03:04:06Z' "$source_dir/source.zip"
  run_generator
  [ "$status" -eq 0 ]
  reissued=$(unzip -p "$output_file" debian.json.zst | zstd -dc | jq -r '.Fingerprint')
  [ "$original" = "$reissued" ]

  jq '.Vuln.fixed_in_version = "2"' "$work_dir/reissued.json" | zstd -qc > "$source_dir/debian.json.zst"
  (cd "$source_dir" && ZIPOPT='' zip -q -X source.zip debian.json.zst)
  touch -d '2026-01-02T03:04:06Z' "$source_dir/source.zip"
  run_generator
  [ "$status" -eq 0 ]
  changed=$(unzip -p "$output_file" debian.json.zst | zstd -dc | jq -r '.Fingerprint')
  [ "$original" != "$changed" ]
}

@test "a selector-only update advances the ZIP and operation revisions together" {
  touch -d '2026-01-02T03:04:05Z' "$source_dir/source.zip"
  run_generator
  [ "$status" -eq 0 ]
  cp "$output_file" "$work_dir/first.zip"
  previous=$(date -u -d '2026-01-02T03:04:06Z' +%s)
  printf '%s\n' CVE-2024-0003 >> "$work_dir/testdata/cves.txt"
  export CI_MINIMAL_PREVIOUS_MEMBER_REVISION="$previous"
  run_generator --check-reproducible
  [ "$status" -eq 0 ]

  python3 - "$work_dir/first.zip" "$output_file" <<'PY'
import sys
import zipfile

for filename, second in zip(sys.argv[1:], (6, 8)):
    with zipfile.ZipFile(filename) as archive:
        assert all(member.date_time == (2026, 1, 2, 3, 4, second)
                   for member in archive.infolist()), filename
PY
  unzip -p "$work_dir/first.zip" debian.json.zst | zstd -qdc |
    jq -es 'length == 1 and all(.[]; .Date == "2026-01-02T03:04:06Z")'
  unzip -p "$output_file" debian.json.zst | zstd -qdc |
    jq -es 'length == 2 and all(.[]; .Date == "2026-01-02T03:04:08Z") and any(.[]; .Vuln.name == "CVE-2024-0003")'
  unzip -p "$output_file" nvd.json.zst | zstd -qdc |
    jq -es 'all(.[]; .Date == "2026-01-02T03:04:08Z") and any(.[]; .Enrichment.Enrichment.id == "CVE-2024-0003")'

  touch -d '2026-01-02T03:04:19Z' "$source_dir/source.zip"
  run_generator
  [ "$status" -eq 0 ]
  unzip -p "$output_file" debian.json.zst | zstd -qdc |
    jq -es 'all(.[]; .Date == "2026-01-02T03:04:20Z")'
}

@test "only the historical cron findings in the original fixture are optional" {
  cat > "$CI_MINIMAL_SCANNER_TEST_CASES" <<'JSON'
[{"image":"quay.io/rhacs-eng/qa:apache-server-scannerci","namespace":"ubuntu:14.04","expected_features":[
  {"Name":"cron","Version":"3.0pl1-124ubuntu2","Vulnerabilities":[{"Name":"CVE-2017-9525"}]}
]}]
JSON
  run_generator
  [ "$status" -eq 0 ]
  for change in '.[0].image = "another-image"' '.[0].expected_features[0].Version = "1"'       '.[0].expected_features[0].Vulnerabilities[0].Name = "CVE-2017-9526"'; do
    jq "$change" "$work_dir/scanner-cases.json" > "$work_dir/current.json"
    CI_MINIMAL_SCANNER_TEST_CASES="$work_dir/current.json" run_generator
    [ "$status" -ne 0 ]
    [[ "$output" == *'missing Scanner test findings'* ]]
  done
}

@test "Spring coverage requires the advisory range for the installed branch" {
  cat > "$CI_MINIMAL_SCANNER_TEST_CASES" <<'JSON'
[{"namespace":"alpine:3.15","expected_features":[{"Name":"spring-webmvc","Version":"5.3.17",
  "Location":"jar:app.war","Vulnerabilities":[{"Name":"CVE-2022-22965"}]}]}]
JSON
  echo CVE-2022-22965 >> "$work_dir/testdata/cves.txt"
  zstd -qdc "$source_dir/manual.json.zst" > "$work_dir/manual.json"
  for fix in 5.2.20.RELEASE 5.3.18; do
    create_record vulnerability CVE-2022-22965 spring-webmvc '' '' "introduced=0&fixed=$fix" |
      jq -c '.Vuln |= (del(.distribution) + {repository:{name:"maven"}})' >> "$work_dir/manual.json"
    zstd -qc "$work_dir/manual.json" > "$source_dir/manual.json.zst"
    (cd "$source_dir" && zip -qX source.zip manual.json.zst)
    run_generator
    if [[ "$fix" == 5.2.20.RELEASE ]]; then
      [ "$status" -ne 0 ]
      [[ "$output" == *'missing Scanner test findings'*'CVE-2022-22965'*'5.3.17'* ]]
    else
      [ "$status" -eq 0 ]
    fi
  done
}
