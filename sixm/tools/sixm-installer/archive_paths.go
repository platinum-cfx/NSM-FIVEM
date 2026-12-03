package main

import (
	"archive/zip"
	"fmt"
	"os"
	"strings"
	"unicode"
)

const sixmArchivePrefix = "SIXM-Client/"

type clientArchiveEntry struct {
	File *zip.File
	Path string
}

func safeClientArchivePath(name string, isDir bool) (string, error) {
	if name == "" || strings.HasPrefix(name, "/") || strings.ContainsAny(name, `\\:`) {
		return "", fmt.Errorf("unsafe ZIP member name %q", name)
	}
	if !strings.HasPrefix(name, sixmArchivePrefix) {
		return "", fmt.Errorf("ZIP member %q is outside %q", name, sixmArchivePrefix)
	}
	rel := strings.TrimPrefix(name, sixmArchivePrefix)
	if isDir && strings.HasSuffix(rel, "/") {
		rel = strings.TrimSuffix(rel, "/")
	} else if !isDir && strings.HasSuffix(rel, "/") {
		return "", fmt.Errorf("file ZIP member %q ends with a slash", name)
	}
	if rel == "" {
		if isDir {
			return "", nil
		}
		return "", fmt.Errorf("ZIP member %q has no relative path", name)
	}

	parts := strings.Split(rel, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return "", fmt.Errorf("unsafe ZIP path component in %q", name)
		}
		if strings.IndexFunc(part, func(r rune) bool {
			return unicode.IsControl(r) || strings.ContainsRune(`<>\"|?*`, r)
		}) >= 0 {
			return "", fmt.Errorf("invalid Windows path character in %q", name)
		}
		base := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
		if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" {
			return "", fmt.Errorf("reserved Windows path component in %q", name)
		}
		if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9' {
			return "", fmt.Errorf("reserved Windows path component in %q", name)
		}
	}
	return rel, nil
}

func validateClientArchive(zr *zip.Reader) ([]clientArchiveEntry, error) {
	// The map uses lower-case paths because Windows extraction is case-insensitive.
	// Value 1 denotes a directory (including implicit parent directories); value 2 a file.
	nodes := make(map[string]uint8)
	explicit := make(map[string]struct{})
	files := make(map[string]clientArchiveEntry)
	entries := make([]clientArchiveEntry, 0, len(zr.File))
	for _, file := range zr.File {
		isDir := file.FileInfo().IsDir()
		if file.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("client ZIP contains a symbolic link: %q", file.Name)
		}
		if !isDir && !file.Mode().IsRegular() {
			return nil, fmt.Errorf("client ZIP contains a non-regular file: %q", file.Name)
		}
		rel, err := safeClientArchivePath(file.Name, isDir)
		if err != nil {
			return nil, err
		}
		if rel == "" { // The optional SIXM-Client/ root directory entry.
			continue
		}

		key := strings.ToLower(rel)
		if _, ok := explicit[key]; ok {
			return nil, fmt.Errorf("duplicate case-insensitive ZIP member %q", file.Name)
		}
		explicit[key] = struct{}{}
		if isDir {
			if nodes[key] == 2 {
				return nil, fmt.Errorf("ZIP file/directory collision at %q", file.Name)
			}
			nodes[key] = 1
			continue
		}
		if nodes[key] != 0 {
			return nil, fmt.Errorf("ZIP file/directory collision at %q", file.Name)
		}

		parts := strings.Split(key, "/")
		for i := 1; i < len(parts); i++ {
			parent := strings.Join(parts[:i], "/")
			if nodes[parent] == 2 {
				return nil, fmt.Errorf("ZIP file is also used as a directory: %q", file.Name)
			}
			nodes[parent] = 1
		}
		nodes[key] = 2
		entry := clientArchiveEntry{File: file, Path: rel}
		files[key] = entry
		entries = append(entries, entry)

		base := strings.ToLower(parts[len(parts)-1])
		if key == "citizen/ros/ros.key" {
			return nil, fmt.Errorf("client ZIP contains a private signing key: %q", file.Name)
		}
		if base == "sixm-masterlist.exe" || base == "sixm-server.exe" || base == "sixm-server.zip" ||
			(strings.HasPrefix(base, "nsm") &&
			(strings.HasSuffix(base, ".exe") || strings.HasSuffix(base, ".zip") || strings.HasSuffix(base, ".msi"))) {
			return nil, fmt.Errorf("client ZIP contains a non-client product artifact: %q", file.Name)
		}
	}

	required := []string{
		"SIXM.exe",
		"CoreRT.dll",
		"citizen/ros/ros.crt",
		"legitimacy.dll",
		"citizen/ui.zip",
	}
	for _, rel := range required {
		if _, ok := files[strings.ToLower(rel)]; !ok {
			return nil, fmt.Errorf("client ZIP is missing required file %q", sixmArchivePrefix+rel)
		}
	}
	return entries, nil
}
