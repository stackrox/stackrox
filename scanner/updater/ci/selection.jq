# Use identities, not descriptions: Ubuntu decorates CVE names and OSV uses aliases.
def validate_record:
  if (type == "object" and (.Kind == "vulnerability" or .Kind == "enrichment") and
      (.Updater | type == "string") and (.Fingerprint | type == "string") and
      (.Ref | type == "string") and (.Date | type == "string") and
      ((.Kind == "vulnerability" and (.Vuln | type == "object") and (.Vuln.package.name | type == "string")) or
       (.Kind == "enrichment" and (.Enrichment | type == "object") and
        (((.Enrichment.Enrichment | type == "object") and (.Enrichment.Tags | type == "array")) or
         (.Enrichment.Enrichment == null and .Enrichment.Tags == null)))))
  then . else error("invalid importer record") end;

def vulnerability_ids:
  .Vuln |
  [(.name // ""), (.links // ""),
   ((.Self // {}) | ((.space // "") + "-" + (.name // ""))),
   ((.Aliases // [])[] | ((.space // "") + "-" + (.name // "")))] |
  .[] | scan("CVE-[0-9]{4}-[0-9]+|RH[BS]A-[0-9]{4}:[0-9]+|ALAS[0-9]*-[0-9]{4}-[0-9]+|GO-[0-9]{4}-[0-9]+|GHSA-[a-z0-9-]+");

def vulnerability_scope:
  if .distribution then "\(.distribution.did):\(.distribution.version_id)"
  else (.repository.name // "") as $repo | ($repo | split(":")) as $cpe |
    if $cpe[0:2] == ["cpe", "2.3"] and $cpe[3] == "redhat" then
      if ($cpe[7] // "" | test("^el[0-9]+$")) then "rhel:\($cpe[7] | ltrimstr("el"))"
      elif ($cpe[4] // "" | . == "enterprise_linux" or startswith("rhel_")) then
        "rhel:\($cpe[5] | split(".")[0])"
      else $repo end
    else $repo end
  end;

def fixture_source_packages:
  # These binary subpackages are matched through their native source packages.
  {"alpine:3.16":{"libssl1.1":"openssl"},
   "alpine:3.17":{"nghttp2-libs":"nghttp2"},
   "rhel:8":{"nodejs-full-i18n":"nodejs"}};

def vulnerability_findings:
  select(.Vuln.Invert != true) |
  (.Vuln | vulnerability_scope) as $scope | .Vuln.package.name as $package |
  [($package), ((fixture_source_packages[$scope] // {}) | to_entries[] |
    select(.value == $package) | .key)] as $names |
  vulnerability_ids as $id | $names[] | [$id, $scope, .] | @tsv;

def fixture_findings:
  .[] | select((.disabled_reason // "") == "") | .namespace as $namespace |
  .expected_features[]? | .Name as $name |
  ((.Location // "") | split(":")[0]) as $detector |
  (if $detector == "jar" or $detector == "maven" then "maven"
   elif $detector == "nodejs" then "npm"
   elif $detector == "go" then "go"
   else $namespace end) as $scope |
  .Vulnerabilities[]? | [.Name, $scope, $name] | @tsv;

def selected_vulnerability($ids):
  .Vuln as $v |
  ($ids[$v.name] // false) or
  ($ids[($v.name | split(" ")[0])] // false) or
  any(($v.Aliases // [])[]; $ids[(.space + "-" + .name)] // false) or
  any(($v.links // "" | scan("CVE-[0-9]{4}-[0-9]+|RH[BS]A-[0-9]{4}:[0-9]+|ALAS[0-9]*-[0-9]{4}-[0-9]+")); $ids[.] // false);

def selected_package($packages):
  .Vuln as $v |
  ($packages.distributions[((($v.distribution.did // "") + "/" + ($v.distribution.version_id // "")))][$v.package.name] // false) or
  ($packages.repositories[$v.repository.name // ""][$v.package.name] // false);

def select_record($selection; $test_cves; $ids; $packages; $alpine_packages; $did; $version):
  if $selection == "enrichment" then
    select(.Kind == "enrichment") |
    select(any((.Enrichment.Tags // [])[]; $ids[.] // false))
  else
    select(.Kind == "vulnerability" and .Vuln.package.name != "") |
    select(
      $selection == "all" or
      selected_vulnerability($test_cves) or
      (($selection == "packages" or $selection == "alpine") and selected_package($packages)) or
      ($selection == "alpine" and .Vuln.distribution.did == $did and
       .Vuln.distribution.version_id == $version and ($alpine_packages[.Vuln.package.name] // false)))
  end;
