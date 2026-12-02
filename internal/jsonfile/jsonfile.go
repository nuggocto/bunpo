// Package jsonfile reads and writes Bunpō's versioned JSON files with one
// set of strict rules.
package jsonfile

import (
	"encoding/json/v2"
	"errors"
	"fmt"
)

var (
	ErrUnsupportedVersion = errors.New("unsupported version")
	ErrInvalid            = errors.New("invalid file")
)

// Versioned is a decoded wire struct that carries its schema version.
type Versioned interface {
	FileVersion() int64
}

// Decode reads v, rejecting unknown members, duplicate names and invalid
// UTF-8. On the happy path the JSON is parsed once; on error, the version is
// checked first so a newer file fails with its version rather than an unknown
// member.
func Decode(kind string, data []byte, maxBytes int, version int64, v Versioned) error {
	return DecodeRange(kind, data, maxBytes, version, version, v)
}

// DecodeRange behaves like Decode but accepts any schema version in the closed
// interval [minVersion, maxVersion].
func DecodeRange(kind string, data []byte, maxBytes int, minVersion, maxVersion int64, v Versioned) error {
	if len(data) > maxBytes {
		return fmt.Errorf("%w: %s is %d bytes, over the %d byte limit", ErrInvalid, kind, len(data), maxBytes)
	}

	if err := json.Unmarshal(data, v, json.RejectUnknownMembers(true)); err != nil {
		var header struct {
			Version int64 `json:"version"`
		}
		if hdrErr := json.Unmarshal(data, &header); hdrErr == nil && (header.Version < minVersion || header.Version > maxVersion) {
			return unsupportedVersionError(kind, header.Version, minVersion, maxVersion)
		}

		return fmt.Errorf("%w: %s: %v", ErrInvalid, kind, err)
	}

	if got := v.FileVersion(); got < minVersion || got > maxVersion {
		return unsupportedVersionError(kind, got, minVersion, maxVersion)
	}

	return nil
}

func unsupportedVersionError(kind string, got, minVersion, maxVersion int64) error {
	switch {
	case minVersion == maxVersion:
		return fmt.Errorf("%w: %s version %d; this build reads version %d", ErrUnsupportedVersion, kind, got, minVersion)
	case maxVersion == minVersion+1:
		return fmt.Errorf("%w: %s version %d; this build reads version %d or %d", ErrUnsupportedVersion, kind, got, minVersion, maxVersion)
	default:
		return fmt.Errorf("%w: %s version %d; this build reads versions %d to %d", ErrUnsupportedVersion, kind, got, minVersion, maxVersion)
	}
}

// Member names a required JSON member and whether the file had it.
type Member struct {
	Name    string
	Present bool
}

// Require fails on the first absent member. Decoding fills absent members
// with zero values, which would let an incomplete file pass for a valid one.
func Require(kind string, members ...Member) error {
	for _, m := range members {
		if !m.Present {
			return fmt.Errorf("%w: %s has no %q member", ErrInvalid, kind, m.Name)
		}
	}

	return nil
}

// Encode sorts map keys, so the same value always gives the same bytes.
func Encode(kind string, v any, maxBytes int) ([]byte, error) {
	data, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", kind, err)
	}

	if len(data) > maxBytes {
		return nil, fmt.Errorf("%w: encoded %s is %d bytes, over the %d byte limit", ErrInvalid, kind, len(data), maxBytes)
	}

	return data, nil
}
