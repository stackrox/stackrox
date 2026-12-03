"""Identify each filtered operation by its bundle revision and selected records."""

import hashlib
import itertools
import json
import sys
import uuid


def write_operations(lines, revision):
    for source_ref, group in itertools.groupby(map(json.loads, lines), key=lambda r: r["Ref"]):
        records = list(group)
        # The importer skips any retained fingerprint, including superseded
        # operations. Restoring an earlier payload needs a new identity.
        digest = hashlib.sha256(revision.encode("ascii") + b"\n")
        for record in records:
            # The source can reissue the same records with different metadata.
            payload = {key: value for key, value in record.items()
                       if key not in ("Ref", "Fingerprint", "Date")}
            digest.update(json.dumps(payload, sort_keys=True, separators=(",", ":")).encode())
            digest.update(b"\n")
        fingerprint = "sha256:" + digest.hexdigest()
        ref = str(uuid.uuid5(uuid.NAMESPACE_OID, source_ref + fingerprint))
        for record in records:
            record.update(Ref=ref, Fingerprint=fingerprint, Date=revision)
            print(json.dumps(record, separators=(",", ":")))


if __name__ == "__main__":
    write_operations(sys.stdin, sys.argv[1])
