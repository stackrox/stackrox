// Package uuid is a wrapper for an external uuid library.
// It is to be used for all uuid's within stackrox.
package uuid

import (
	"crypto/fips140"
	"crypto/sha256"
	"database/sql/driver"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

// UUID in a universally unique identifier. The type is a wrapper around the uuid library.
type UUID struct {
	uuid uuid.UUID
}

// Length is the string length of an UUID
var StringLength = len(NewV4().String())

// Nil UUID is special form of UUID that is specified to have all
// 128 bits set to zero.
var Nil = UUID{
	uuid: uuid.Nil,
}

// Equal returns true if u1 and u2 equals, otherwise returns false.
func Equal(u1 UUID, u2 UUID) bool {
	return u1.uuid == u2.uuid
}

// Bytes returns bytes slice representation of UUID.
func (u UUID) Bytes() []byte {
	return u.uuid[:16]
}

// String returns the canonical string representation of UUID:
// xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx.
func (u UUID) String() string {
	return u.uuid.String()
}

// MarshalText implements the encoding.TextMarshaler interface.
// The encoding is the same as returned by String.
func (u UUID) MarshalText() (text []byte, err error) {
	return u.uuid.MarshalText()
}

// UnmarshalText implements the encoding.TextUnmarshaler interface.
// Following formats are supported:
// "6ba7b810-9dad-11d1-80b4-00c04fd430c8",
// "{6ba7b810-9dad-11d1-80b4-00c04fd430c8}",
// "urn:uuid:6ba7b810-9dad-11d1-80b4-00c04fd430c8"
func (u *UUID) UnmarshalText(text []byte) (err error) {
	return u.uuid.UnmarshalText(text)
}

// MarshalBinary implements the encoding.BinaryMarshaler interface.
func (u UUID) MarshalBinary() (data []byte, err error) {
	return u.uuid.MarshalBinary()
}

// UnmarshalBinary implements the encoding.BinaryUnmarshaler interface.
// It will return error if the slice isn't 16 bytes long.
func (u *UUID) UnmarshalBinary(data []byte) (err error) {
	return u.uuid.UnmarshalBinary(data)
}

// Value implements the driver.Valuer interface.
func (u UUID) Value() (driver.Value, error) {
	return u.uuid.Value()
}

// Scan implements the sql.Scanner interface.
// A 16-byte slice is handled by UnmarshalBinary, while
// a longer byte slice or a string is handled by UnmarshalText.
func (u *UUID) Scan(src interface{}) error {
	return u.uuid.Scan(src)
}

// FromBytes returns UUID converted from raw byte slice input.
// It will return error if the slice isn't 16 bytes long.
func FromBytes(input []byte) (u UUID, err error) {
	err = u.UnmarshalBinary(input)
	return
}

// FromBytesOrNil returns UUID converted from raw byte slice input.
// Same behavior as FromBytes, but returns a Nil UUID on error.
func FromBytesOrNil(input []byte) UUID {
	id, err := FromBytes(input)
	if err != nil {
		return Nil
	}
	return id
}

// FromString returns UUID parsed from string input.
// Input is expected in a form accepted by UnmarshalText.
func FromString(input string) (u UUID, err error) {
	err = u.UnmarshalText([]byte(input))
	return
}

// FromStringOrNil returns UUID parsed from string input.
// Same behavior as FromString, but returns a Nil UUID on error.
func FromStringOrNil(input string) UUID {
	id, err := FromString(input)
	if err != nil {
		return Nil
	}
	return id
}

// FromStringOrPanic returns UUID parsed from string input.
// If the provided string is invalid, function panics.
// This func should only be used for testing.
func FromStringOrPanic(input string) UUID {
	if id, err := FromString(input); err == nil {
		return id
	}

	panic("Provided string is not in valid uuid format")
}

// NewV4 returns random generated UUID.
func NewV4() UUID {
	return UUID{
		uuid: uuid.New(),
	}
}

// NewV7 returns a time-ordered UUID with millisecond precision (RFC 9562).
// The high bits encode the current timestamp, making these IDs monotonically
// increasing and friendly to B-tree indexes.
func NewV7() UUID {
	return UUID{
		uuid: uuid.Must(uuid.NewV7()),
	}
}

// NewV5FromNonUUIDs is like NewV5, but accepts non-UUIDs for the name.
// It converts the name to a UUID using SHA-256 hashing.
// The output will be deterministic.
func NewV5FromNonUUIDs(ns, name string) UUID {
	nsSha256 := sha256.Sum256([]byte(ns))
	nsUUID, err := uuid.FromBytes(nsSha256[:16])
	// This should never error out since we're passing 16 bytes, as expected by UUID.
	if err != nil {
		panic(err)
	}
	return newV5(nsUUID, []byte(name))
}

// NewV5 returns UUID based on SHA-1 hash of namespace UUID and name.
func NewV5(ns UUID, name string) UUID {
	return newV5(ns.uuid, []byte(name))
}

// newV5 implements UUIDv5, which is defined as SHA-1 based (RFC 4122).
// The hash derives an identifier and is not used as a security mechanism.
//
// ALLOW-NOTE(fips140=only): SHA-1 is inherent to the UUIDv5 format.
func newV5(nsUUID uuid.UUID, name []byte) UUID {
	var u uuid.UUID
	fips140.WithoutEnforcement(func() {
		u = uuid.NewSHA1(nsUUID, name)
	})
	return UUID{
		uuid: u,
	}
}

// NewDummy returns a uuid for testing purposes
func NewDummy() UUID {
	return FromStringOrNil("aaaaaaaa-bbbb-4011-0000-111111111111")
}

// NewTestUUID returns a UUID for testing purposes with the given number.
// If number is negative or greater than 9999 then zeroes are returned.
// Examples:
// - 1    -> 00010001-0001-0001-0001-000100010001.
// - 1111 -> 11111111-1111-1111-1111-111111111111.
func NewTestUUID(d int) UUID {
	s := fmt.Sprintf("%04d", d)
	return FromStringOrNil(strings.Repeat(s, 2+1+1+1+3))
}
