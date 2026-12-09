package tagfetcher

import (
	"time"

	"github.com/stackrox/rox/generated/storage"
)

// CurrentMetadataVersion identifies the set of derived fields this package
// writes into the tag cache and how they are computed.
//
// Bump this whenever a cached field is added, removed, or its derivation
// changes. Cached rows stamped with a different version are treated as misses,
// so their next normal scan writes the fetched data with the current version.
// No data migration is needed.
//
// Version history:
//   - 1: added BaseImageTag.history.
//   - 2: moved layer_digests/history to per-platform Platforms entries; the
//     tag-level fields are no longer populated. Bumping ensures a rollback to a
//     pre-Platforms release sees these rows as stale (version mismatch) and
//     refetches them through its own code path, repopulating the tag-level
//     fields it reads directly.
const CurrentMetadataVersion uint32 = 2

// KnownTag is the cached state for a single tag, used to decide whether a
// fetch result is redundant.
type KnownTag struct {
	// ManifestDigest is the digest stored in the cache.
	ManifestDigest string
	// MetadataVersion is the version of the current cached tag.
	// Zero means the row predates versioning.
	MetadataVersion uint32
}

// TagMetadata holds metadata fetched for a single image tag.
// This struct aligns with storage.BaseImageTag for cache persistence and
// provides layer digests for base image matching.
type TagMetadata struct {
	// Tag is the image tag name (e.g., "8.10-1234").
	Tag string

	// ManifestDigest is the top-level digest: the manifest-list digest for a
	// multi-arch image, or the single manifest digest otherwise. It is the
	// change-detection key (compared against the previously cached digest).
	ManifestDigest string

	// IsManifestList is true when the tag points to a manifest list (multi-platform).
	IsManifestList bool

	// ListDigests maps "os/arch" (or "os/arch/variant" when a variant is present) to
	// that platform's manifest digest, allowing per-platform change detection.
	ListDigests map[string]string

	// Platforms holds per-platform metadata, one entry per linux platform. For a
	// single-platform image this has exactly one entry.
	Platforms []PlatformTagMetadata

	// Created is the primary platform's image creation timestamp (the caller's
	// architecture when present, otherwise the first platform). It is the tag-level
	// created used for ordering tags during promotion. Per-platform created lives in
	// Platforms.
	Created *time.Time

	// MetadataVersion is the tagfetcher version that produced this metadata.
	// The watcher copies it onto the cached tag so stale rows can be detected.
	MetadataVersion uint32

	// Error contains any error that occurred during metadata fetching.
	// If non-nil, only Tag is guaranteed to be populated.
	Error error
}

// PlatformTagMetadata holds metadata for a single platform of an image tag.
type PlatformTagMetadata struct {
	// OS, Architecture and Variant identify the platform. Variant distinguishes
	// platforms that share an os/architecture (e.g. arm v6/v7/v8), so os/architecture
	// alone is not a unique key.
	OS           string
	Architecture string
	Variant      string

	// ManifestDigest is this platform's (non-list) manifest digest.
	ManifestDigest string

	// Created is the image creation timestamp from the config blob.
	Created *time.Time

	// LayerDigests contains the SHA256 digests of all layers in order, for base image
	// matching via layer commonality.
	LayerDigests []string

	// History is config history in order, including empty lines.
	History []*storage.BaseImageHistoryEntry
}
