package main

import (
	"encoding/binary"
	"strings"
)

const (
	sfxTrailerSize = 48
	sfxBuildIDSize = 23
	sfxMagic       = "SIXMSFX01"
)

func parseSFXTrailer(trailer []byte, fileSize uint64) (payloadOffset, payloadSize uint64, buildID string, ok bool) {
	if len(trailer) != sfxTrailerSize || fileSize < sfxTrailerSize || string(trailer[16+sfxBuildIDSize:]) != sfxMagic {
		return 0, 0, "", false
	}

	payloadOffset = binary.LittleEndian.Uint64(trailer[0:8])
	payloadSize = binary.LittleEndian.Uint64(trailer[8:16])
	payloadLimit := fileSize - sfxTrailerSize
	if payloadOffset > payloadLimit || payloadSize > payloadLimit-payloadOffset {
		return 0, 0, "", false
	}
	buildID = strings.TrimRight(string(trailer[16:16+sfxBuildIDSize]), "\x00 ")
	return payloadOffset, payloadSize, buildID, true
}
