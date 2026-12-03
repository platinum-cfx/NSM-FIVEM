package main

import (
	"encoding/binary"
	"strings"
	"testing"
)

func makeTestSFXTrailer(offset, size uint64, buildID string) []byte {
	trailer := make([]byte, sfxTrailerSize)
	binary.LittleEndian.PutUint64(trailer[0:8], offset)
	binary.LittleEndian.PutUint64(trailer[8:16], size)
	copy(trailer[16:16+sfxBuildIDSize], []byte(buildID))
	copy(trailer[16+sfxBuildIDSize:], []byte(sfxMagic))
	return trailer
}

func TestParseSFXTrailer(t *testing.T) {
	const (
		bootstrapperSize = uint64(64)
		payloadSize      = uint64(1234)
	)
	buildID := "sixm-0.8.0-123456789012"
	trailer := makeTestSFXTrailer(bootstrapperSize, payloadSize, buildID)
	fileSize := bootstrapperSize + payloadSize + sfxTrailerSize

	offset, size, gotID, ok := parseSFXTrailer(trailer, fileSize)
	if !ok {
		t.Fatal("parseSFXTrailer() rejected a valid installer trailer")
	}
	if offset != bootstrapperSize || size != payloadSize || gotID != buildID {
		t.Fatalf("parseSFXTrailer() = (%d, %d, %q), want (%d, %d, %q)", offset, size, gotID, bootstrapperSize, payloadSize, buildID)
	}
}

func TestParseSFXStubTrailerAllowsZeroPayload(t *testing.T) {
	const bootstrapperSize = uint64(64)
	trailer := makeTestSFXTrailer(bootstrapperSize, 0, "sixm-0.8.0-123456789012")
	offset, size, _, ok := parseSFXTrailer(trailer, bootstrapperSize+sfxTrailerSize)
	if !ok || offset != bootstrapperSize || size != 0 {
		t.Fatalf("parseSFXTrailer() = (%d, %d, %v), want valid zero-payload stub", offset, size, ok)
	}
}

func TestParseSFXTrailerRejectsInvalidBoundsAndMagic(t *testing.T) {
	valid := makeTestSFXTrailer(64, 100, "sixm-0.8.0-123456789012")
	tests := []struct {
		name      string
		trailer   []byte
		fileSize  uint64
	}{
		{name: "too short", trailer: valid[:sfxTrailerSize-1], fileSize: 64 + 100 + sfxTrailerSize},
		{name: "bad magic", trailer: append([]byte(nil), valid...), fileSize: 64 + 100 + sfxTrailerSize},
		{name: "offset outside payload", trailer: makeTestSFXTrailer(200, 1, "id"), fileSize: 64 + 100 + sfxTrailerSize},
		{name: "size past trailer", trailer: makeTestSFXTrailer(64, 101, "id"), fileSize: 64 + 100 + sfxTrailerSize},
		{name: "file shorter than trailer", trailer: valid, fileSize: sfxTrailerSize - 1},
	}
	tests[1].trailer[16+sfxBuildIDSize] ^= 1
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, _, ok := parseSFXTrailer(tc.trailer, tc.fileSize); ok {
				t.Fatal("parseSFXTrailer() unexpectedly accepted an invalid trailer")
			}
		})
	}
}

func TestParseSFXTrailerTrimsPadding(t *testing.T) {
	trailer := makeTestSFXTrailer(16, 0, "sixm")
	_, _, buildID, ok := parseSFXTrailer(trailer, 16+sfxTrailerSize)
	if !ok || strings.TrimSpace(buildID) != "sixm" {
		t.Fatalf("parseSFXTrailer() build ID = %q, valid = %v; want sixm", buildID, ok)
	}
}
