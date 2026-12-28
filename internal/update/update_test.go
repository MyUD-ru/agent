package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

type releaseFixture struct {
	tag       string
	asset     string
	bundle    []byte
	checksum  string
	requested []string
}

func newReleaseServer(t *testing.T, fixture *releaseFixture) *httptest.Server {
	t.Helper()
	asset := fixture.asset
	if asset == "" {
		asset = "myud-linux-amd64.tar.gz"
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		fixture.requested = append(fixture.requested, request.URL.Path)
		switch request.URL.Path {
		case "/releases/latest":
			http.Redirect(writer, request, "/releases/tag/"+fixture.tag, http.StatusFound)
		case "/releases/download/" + fixture.tag + "/" + asset:
			_, _ = writer.Write(fixture.bundle)
		case "/releases/download/" + fixture.tag + "/" + asset + ".sha256":
			_, _ = writer.Write([]byte(fixture.checksum))
		default:
			http.NotFound(writer, request)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestUpdateUsesARMv6ArchiveFor32BitARM(t *testing.T) {
	t.Parallel()
	release := fixture(t, "v0.6.0", map[string]string{
		"myud": "new arm binary", "myud.service": "agent unit",
		"myud-update.service": "update unit", "myud-update.timer": "update timer",
	})
	release.asset = "myud-linux-armv6.tar.gz"
	release.checksum = strings.Replace(release.checksum, "myud-linux-amd64.tar.gz", release.asset, 1)
	updater := newTestUpdater(t, newReleaseServer(t, release), "v0.5.0")
	updater.Arch = "arm"

	result, err := updater.Update(context.Background())
	if err != nil || !result.Updated {
		t.Fatalf("Update = %+v, %v", result, err)
	}
}

func newTestUpdater(t *testing.T, server *httptest.Server, current string) *Updater {
	t.Helper()
	root := t.TempDir()
	return &Updater{
		Client:         server.Client(),
		LatestURL:      server.URL + "/releases/latest",
		CurrentVersion: current,
		Arch:           "amd64",
		BinaryPath:     filepath.Join(root, "bin", "myud"),
		UnitDir:        filepath.Join(root, "systemd"),
	}
}

func buildBundle(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	gzipWriter := gzip.NewWriter(&buffer)
	tarWriter := tar.NewWriter(gzipWriter)
	for name, content := range files {
		header := &tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(content)),
			Typeflag: tar.TypeReg,
		}
		if err := tarWriter.WriteHeader(header); err != nil {
			t.Fatalf("WriteHeader(%q): %v", name, err)
		}
		if _, err := io.WriteString(tarWriter, content); err != nil {
			t.Fatalf("Write(%q): %v", name, err)
		}
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatalf("tar.Close: %v", err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatalf("gzip.Close: %v", err)
	}
	return buffer.Bytes()
}

func fixture(t *testing.T, tag string, files map[string]string) *releaseFixture {
	t.Helper()
	bundle := buildBundle(t, files)
	sum := sha256.Sum256(bundle)
	return &releaseFixture{
		tag:      tag,
		bundle:   bundle,
		checksum: hex.EncodeToString(sum[:]) + "  myud-linux-amd64.tar.gz\n",
	}
}

func TestCheckFindsNewerRelease(t *testing.T) {
	t.Parallel()
	server := newReleaseServer(t, &releaseFixture{tag: "v0.4.0"})
	updater := newTestUpdater(t, server, "v0.3.0")

	result, err := updater.Check(context.Background())
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if !result.UpdateAvailable || result.LatestVersion != "v0.4.0" || result.CurrentVersion != "v0.3.0" {
		t.Fatalf("result = %+v", result)
	}
}

func TestCheckDoesNotOfferSameOrOlderRelease(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		current string
	}{
		{name: "same", current: "v0.4.0"},
		{name: "newer", current: "v0.5.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := newReleaseServer(t, &releaseFixture{tag: "v0.4.0"})
			updater := newTestUpdater(t, server, tc.current)
			result, err := updater.Check(context.Background())
			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			if result.UpdateAvailable {
				t.Fatalf("update should not be available: %+v", result)
			}
		})
	}
}

func TestUpdateInstallsBinaryAndUnits(t *testing.T) {
	t.Parallel()
	fixture := fixture(t, "v0.4.0", map[string]string{
		"myud":                "new-binary",
		"myud.service":        "new-service",
		"myud-update.service": "new-update-service",
		"myud-update.timer":   "new-update-timer",
		"ignored":             "ignored",
	})
	server := newReleaseServer(t, fixture)
	updater := newTestUpdater(t, server, "v0.3.0")
	if err := os.MkdirAll(filepath.Dir(updater.BinaryPath), 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	if err := os.WriteFile(updater.BinaryPath, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("write old binary: %v", err)
	}
	if err := os.MkdirAll(updater.UnitDir, 0o755); err != nil {
		t.Fatalf("mkdir units: %v", err)
	}
	if err := os.WriteFile(filepath.Join(updater.UnitDir, "myud.service"), []byte("old-service"), 0o644); err != nil {
		t.Fatalf("write old unit: %v", err)
	}

	var events []string
	updater.Reload = func(context.Context) error {
		events = append(events, "reload")
		return nil
	}
	updater.Restart = func(context.Context) error {
		events = append(events, "restart")
		return nil
	}
	updater.EnableTimer = func(context.Context) error {
		events = append(events, "timer")
		return nil
	}

	result, err := updater.Update(context.Background())
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if !result.Updated {
		t.Fatalf("result = %+v", result)
	}

	binary, err := os.ReadFile(updater.BinaryPath)
	if err != nil {
		t.Fatalf("read binary: %v", err)
	}
	if string(binary) != "new-binary" {
		t.Fatalf("binary = %q", binary)
	}
	info, err := os.Stat(updater.BinaryPath)
	if err != nil {
		t.Fatalf("stat binary: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o755 {
		t.Fatalf("binary mode = %o", info.Mode().Perm())
	}
	for name, want := range map[string]string{
		"myud.service":        "new-service",
		"myud-update.service": "new-update-service",
		"myud-update.timer":   "new-update-timer",
	} {
		content, err := os.ReadFile(filepath.Join(updater.UnitDir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if string(content) != want {
			t.Fatalf("%s = %q", name, content)
		}
	}
	if !reflect.DeepEqual(events, []string{"reload", "restart", "timer"}) {
		t.Fatalf("events = %v", events)
	}
}

func TestUpdateDoesNotInstallWhenReleaseIsCurrent(t *testing.T) {
	t.Parallel()
	fixture := fixture(t, "v0.3.0", map[string]string{"myud": "binary", "myud.service": "service"})
	server := newReleaseServer(t, fixture)
	updater := newTestUpdater(t, server, "v0.3.0")

	result, err := updater.Update(context.Background())
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if result.Updated || result.UpdateAvailable {
		t.Fatalf("result = %+v", result)
	}
	for _, path := range fixture.requested {
		if strings.Contains(path, "/download/") {
			t.Fatalf("unexpected asset request: %s", path)
		}
	}
	if _, err := os.Stat(updater.BinaryPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("binary should not exist: %v", err)
	}
}

func TestUpdateRejectsChecksumMismatch(t *testing.T) {
	t.Parallel()
	fixture := fixture(t, "v0.4.0", map[string]string{"myud": "new-binary", "myud.service": "new-service"})
	fixture.checksum = strings.Repeat("0", 64) + "  myud-linux-amd64.tar.gz\n"
	server := newReleaseServer(t, fixture)
	updater := newTestUpdater(t, server, "v0.3.0")
	if err := os.MkdirAll(filepath.Dir(updater.BinaryPath), 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	if err := os.WriteFile(updater.BinaryPath, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("write old binary: %v", err)
	}
	calls := 0
	updater.Reload = func(context.Context) error {
		calls++
		return nil
	}

	if _, err := updater.Update(context.Background()); err == nil {
		t.Fatal("Update succeeded with a wrong checksum")
	}
	content, err := os.ReadFile(updater.BinaryPath)
	if err != nil {
		t.Fatalf("read binary: %v", err)
	}
	if string(content) != "old-binary" {
		t.Fatalf("binary changed: %q", content)
	}
	if calls != 0 {
		t.Fatalf("reload calls = %d", calls)
	}
}

func TestVersionParsing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		value string
		want  [3]int
	}{
		{value: "v0.4.0", want: [3]int{0, 4, 0}},
		{value: "0.4.1", want: [3]int{0, 4, 1}},
		{value: "v12.34.56", want: [3]int{12, 34, 56}},
	} {
		got, err := parseVersion(tc.value)
		if err != nil {
			t.Fatalf("parseVersion(%q): %v", tc.value, err)
		}
		if got != tc.want {
			t.Fatalf("parseVersion(%q) = %v, want %v", tc.value, got, tc.want)
		}
	}
	for _, value := range []string{"dev", "v1.2", "v1.2.3-rc1", "v1.2.x"} {
		if _, err := parseVersion(value); err == nil {
			t.Fatalf("parseVersion(%q) succeeded", value)
		}
	}
}
