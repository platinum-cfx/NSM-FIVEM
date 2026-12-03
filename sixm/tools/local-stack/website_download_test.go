package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func isolateDownloadWorkingDir(t *testing.T) {
	t.Helper()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(old); err != nil {
			t.Errorf("restore working directory: %v", err)
		}
	})
}

func TestDownloadRoutesTargetSIXMNamedAssets(t *testing.T) {
	isolateDownloadWorkingDir(t)
	h := setupTest(t)

	for _, tc := range []struct {
		path string
		want string
	}{
		{path: "/download", want: sixmClientReleaseURL},
		{path: "/download-server", want: sixmServerReleaseURL},
	} {
		t.Run(tc.path, func(t *testing.T) {
			w := request(h, "GET", tc.path, "")
			if w.Code != 302 {
				t.Fatalf("status = %d, want 302; body: %s", w.Code, w.Body.String())
			}
			if got := w.Header().Get("Location"); got != tc.want {
				t.Fatalf("Location = %q, want %q", got, tc.want)
			}
			location := w.Header().Get("Location")
			if strings.HasSuffix(location, "/NSM.exe") || strings.HasSuffix(location, "/NSM-Server.zip") {
				t.Fatalf("SIXM download route points at an NSM-named asset: %q", location)
			}
		})
	}
}

func TestDownloadRoutesServeLocalSIXMArtifacts(t *testing.T) {
	isolateDownloadWorkingDir(t)
	if err := os.MkdirAll("downloads", 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path     string
		file     string
		content  string
		mimeType string
	}{
		{path: "/download", file: filepath.Join("downloads", "SIXM.exe"), content: "SIXM-client-fixture", mimeType: "application/octet-stream"},
		{path: "/download-server", file: filepath.Join("downloads", "SIXM-Server.zip"), content: "SIXM-server-fixture", mimeType: "application/zip"},
	} {
		if err := os.WriteFile(tc.file, []byte(tc.content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	h := setupTest(t)
	for _, tc := range []struct {
		path     string
		content  string
		mimeType string
		filename string
	}{
		{path: "/download", content: "SIXM-client-fixture", mimeType: "application/octet-stream", filename: `attachment; filename="SIXM.exe"`},
		{path: "/download-server", content: "SIXM-server-fixture", mimeType: "application/zip", filename: `attachment; filename="SIXM-Server.zip"`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			w := request(h, "GET", tc.path, "")
			if w.Code != 200 {
				t.Fatalf("status = %d, want 200; body: %s", w.Code, w.Body.String())
			}
			if got := w.Body.String(); got != tc.content {
				t.Fatalf("body = %q, want %q", got, tc.content)
			}
			if got := w.Header().Get("Content-Type"); !strings.HasPrefix(got, tc.mimeType) {
				t.Fatalf("Content-Type = %q, want prefix %q", got, tc.mimeType)
			}
			if got := w.Header().Get("Content-Disposition"); got != tc.filename {
				t.Fatalf("Content-Disposition = %q, want %q", got, tc.filename)
			}
		})
	}
}
