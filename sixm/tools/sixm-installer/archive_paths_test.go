package main

import (
	"archive/zip"
	"strings"
	"testing"
)

func TestSafeClientArchivePath(t *testing.T) {
	tests := []struct {
		name  string
		isDir bool
		want  string
		bad   bool
	}{
		{name: "SIXM-Client/SIXM.exe", want: "SIXM.exe"},
		{name: "SIXM-Client/citizen/ros/", isDir: true, want: "citizen/ros"},
		{name: "SIXM-Client/../outside.exe", bad: true},
		{name: "SIXM-Client/citizen\\outside.exe", bad: true},
		{name: "SIXM-Client/C:/outside.exe", bad: true},
		{name: "SIXM-Client/NUL.txt", bad: true},
		{name: "SIXM-Client/trailing./file", bad: true},
		{name: "NSM-FIVEM/SIXM.exe", bad: true},
		{name: "SIXM-Client/", isDir: true, want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := safeClientArchivePath(tc.name, tc.isDir)
				if tc.bad {
					if err == nil {
						t.Fatalf("safeClientArchivePath(%q) = %q, want error", tc.name, got)
					}
				return
			}
			if err != nil {
				t.Fatalf("safeClientArchivePath(%q): %v", tc.name, err)
			}
			if got != tc.want {
				t.Fatalf("safeClientArchivePath(%q) = %q, want %q", tc.name, got, tc.want)
			}
		})
	}
}

func TestValidateClientArchiveRejectsTraversalAndDuplicates(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files []string
	}{
		{name: "traversal", files: []string{"SIXM-Client/../outside.exe"}},
		{name: "case-insensitive duplicate", files: []string{"SIXM-Client/SIXM.exe", "SIXM-Client/sixm.exe"}},
		{name: "file-directory collision", files: []string{"SIXM-Client/citizen", "SIXM-Client/citizen/ui.zip"}},
		{name: "masterlist executable", files: []string{"SIXM-Client/SIXM-Masterlist.exe"}},
		{name: "SIXM server archive", files: []string{"SIXM-Client/SIXM-Server.zip"}},
		{name: "NSM executable", files: []string{"SIXM-Client/NSM.exe"}},
		{name: "NSM archive", files: []string{"SIXM-Client/tools/NSM-debug.ZIP"}},
		{name: "ROS signing key", files: []string{"SIXM-Client/citizen/ros/ros.key"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var data strings.Builder
			writer := zip.NewWriter(&data)
			for _, name := range tc.files {
				if _, err := writer.Create(name); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			reader, err := zip.NewReader(strings.NewReader(data.String()), int64(data.Len()))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := validateClientArchive(reader); err == nil {
				t.Fatal("validateClientArchive() unexpectedly accepted invalid ZIP paths")
			}
		})
	}
}
