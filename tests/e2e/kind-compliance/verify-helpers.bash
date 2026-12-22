# shellcheck shell=bash
# @language: bash

verify_inventory() {
  jq -cse '
    def nonempty: type == "string" and test("\\S");
    if length == 1 and (.[0] | type == "object" and length == 2
        and all(to_entries[]; (.key | nonempty)
          and (.value | type == "object" and (.kubeconfig | nonempty) and (.context | nonempty))))
    then .[0] | to_entries | sort_by(.key)
    else error("expected two named clusters with kubeconfig and context")
    end
  ' "$1"
}

verify_kubectl() {
  local entry="$1" kubeconfig context
  shift
  kubeconfig="$(jq -er '.value.kubeconfig' <<<"$entry")" || return 1
  context="$(jq -er '.value.context' <<<"$entry")" || return 1
  kubectl --kubeconfig "$kubeconfig" --context "$context" "$@"
}

verification_budget() {
  local remaining=$(( $1 - SECONDS )) cap="$2"
  (( remaining > 0 )) || return 1
  echo "$(( remaining < cap ? remaining : cap ))"
}

registration_snapshot() {
  local inventory="$1" deadline="$2" entry name uid budget
  local live='{}'
  while IFS= read -r entry; do
    name="$(jq -er '.key' <<<"$entry")" || return 1
    budget="$(verification_budget "$deadline" 30)" || return 1
    if ! uid="$(verify_kubectl "$entry" --request-timeout="${budget}s" \
        get namespace kube-system -o jsonpath='{.metadata.uid}')" || [[ -z "$uid" ]]; then
      echo "could not read the live kube-system UID for '$name'" >&2
      return 1
    fi
    live="$(jq -c --arg name "$name" --arg uid "$uid" '.[$name] = $uid' <<<"$live")" || return 1
  done < <(jq -c '.[]' <<<"$inventory")

  budget="$(verification_budget "$deadline" 30)" || return 1
  # Match both names, live UIDs and IDs against one Central response.
  roxcurl /v1/clusters --connect-timeout 10 --max-time "$budget" | jq -cse --argjson live "$live" '
    if ($live | [.[]] | unique | length) != 2
    then error("duplicate live kube-system UIDs: \($live)")
    elif length != 1 or (.[0].clusters | type != "array")
    then error("invalid Central cluster list")
    else .[0].clusters as $records
    | $live | to_entries | map(
        . as $cluster
        | [$records[] | select(.name == $cluster.key)] as $named
        | if ($named | length) != 1
          then error("expected one Central record for \(.key), found \($named | length)")
          else $named[0] as $record
          | if ($record.id | type != "string" or (test("\\S") | not))
            then error("missing Central ID for \(.key)")
            elif $record.mostRecentSensorId.systemNamespaceId != .value
            then error("Central record for \(.key) reports systemNamespaceId \($record.mostRecentSensorId.systemNamespaceId | @json), live kube-system UID is \(.value | @json)")
            elif ([$records[] | select(.id == $record.id)] | length) != 1
            then error("duplicate Central ID \($record.id) for \(.key)")
            elif ([$records[] | select(.mostRecentSensorId.systemNamespaceId == $cluster.value)] | length) != 1
            then error("duplicate Central records with live kube-system UID \(.value) for \(.key)")
            else .value = $record.id
            end
          end
      ) | from_entries
    end
  '
}

verify_clusters() {
  local inventory="$1" deadline=$(( SECONDS + $2 )) result delay
  while (( SECONDS < deadline )); do
    if result="$(registration_snapshot "$inventory" "$deadline")"; then
      printf '%s\n' "$result"
      return 0
    fi
    delay="$(verification_budget "$deadline" 10)" || break
    sleep "$delay"
  done
  echo "Live cluster registration not verified within ${2}s" >&2
  return 1
}

# Check DeploymentComplete and nonzero serving capacity on the same snapshot.
component_serving() {
  local entry="$1" dep="$2" deadline="$3" budget state
  budget="$(verification_budget "$deadline" 30)" || return 1
  state="$(verify_kubectl "$entry" --request-timeout="${budget}s" -n "${ROX_NS:-stackrox}" \
    get deployment "$dep" -o json)" || return 1
  jq -e '
    .metadata.generation as $generation | .spec.replicas as $desired
    | .status
    | ($generation | type == "number")
      and ($desired | type == "number" and . > 0)
      and (.observedGeneration | type == "number" and . >= $generation)
      and .replicas == $desired
      and .updatedReplicas == $desired
      and .availableReplicas == $desired
      and all(.conditions[]?; .type != "Progressing" or .reason != "ProgressDeadlineExceeded")
  ' <<<"$state" >/dev/null
}

scan_probe() {
  local image="$1" deadline="$2" budget request response
  budget="$(verification_budget "$deadline" 240)" || return 1
  # Use an image unseen by Sensors. Force bypasses Central's cache, not the indexer's store.
  request="$(jq -cn --arg image "$image" '{image_name:$image,force:true}')" || return 1
  response="$(roxcurl /v1/images/scan -X POST -H 'Content-Type: application/json' \
    -d "$request" --connect-timeout 10 --max-time "$budget")" || return 1
  if ! jq -e '
    (.scan.scanTime | type == "string" and test("\\S"))
    and (.scan.scannerVersion | type == "string"
      and test("(^|&)indexer=[^&]+(&|$)") and test("(^|&)matcher=[^&]+(&|$)"))
  ' <<<"$response" >/dev/null; then
    echo "expected a completed scan with indexer and matcher versions" >&2
    jq -c '.scan | {scanTime, scannerVersion}' <<<"$response" >&2
    return 1
  fi
}

verify_scanning() {
  local entry="$1" image="$2" deadline=$(( SECONDS + $3 )) name dep delay result last
  name="$(jq -er '.key' <<<"$entry")" || return 1
  while (( SECONDS < deadline )); do
    if ! result="$(component_serving "$entry" scanner-v4-indexer "$deadline" 2>&1)"; then
      last="indexer rollout is not serving: $result"
    elif ! result="$(component_serving "$entry" scanner-v4-matcher "$deadline" 2>&1)"; then
      last="matcher rollout is not serving: $result"
    elif ! result="$(scan_probe "$image" "$deadline" 2>&1)"; then
      last="scan of '$image' failed: $result"
    else
      echo "Scanner V4 indexer and matcher scanned '$image' on '$name'"
      return 0
    fi
    delay="$(verification_budget "$deadline" 5)" || break
    sleep "$delay"
  done

  echo "Scanner V4 not verified on '$name' within ${3}s: ${last:-no complete probe}" >&2
  for dep in scanner-v4-indexer scanner-v4-matcher; do
    verify_kubectl "$entry" --request-timeout=10s -n "${ROX_NS:-stackrox}" \
      get deployment "$dep" -o wide >&2 || true
    verify_kubectl "$entry" --request-timeout=10s -n "${ROX_NS:-stackrox}" \
      get pods -l "app=$dep" -o wide >&2 || true
    verify_kubectl "$entry" --request-timeout=10s -n "${ROX_NS:-stackrox}" \
      logs "deployment/$dep" --tail=30 >&2 || true
  done
  return 1
}
