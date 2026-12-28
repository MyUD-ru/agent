package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultLatestURL points to GitHub's "latest release" redirect. Reading
	// the Location header avoids the unauthenticated GitHub API rate limit.
	DefaultLatestURL = "https://github.com/MyUD-ru/agent/releases/latest"

	DefaultBinaryPath = "/usr/bin/myud"
	DefaultUnitDir    = "/etc/systemd/system"

	maxBundleBytes        = 64 << 20
	maxChecksumBytes      = 4 << 10
	maxExtractedFileBytes = 32 << 20
)

// Result describes a completed update check or update attempt.
type Result struct {
	CurrentVersion  string
	LatestVersion   string
	UpdateAvailable bool
	Updated         bool
}

// Updater checks GitHub Releases and installs a newer agent build.
type Updater struct {
	Client         *http.Client
	LatestURL      string
	CurrentVersion string
	Arch           string
	BinaryPath     string
	UnitDir        string
	Reload         func(context.Context) error
	Restart        func(context.Context) error
	EnableTimer    func(context.Context) error
}

// New returns an updater configured for the installed Ubuntu service.
func New(currentVersion string) *Updater {
	return &Updater{
		Client:         &http.Client{Timeout: 2 * time.Minute},
		LatestURL:      DefaultLatestURL,
		CurrentVersion: currentVersion,
		Arch:           runtime.GOARCH,
		BinaryPath:     DefaultBinaryPath,
		UnitDir:        DefaultUnitDir,
		Reload: func(ctx context.Context) error {
			return runSystemctl(ctx, "daemon-reload")
		},
		Restart: func(ctx context.Context) error {
			return runSystemctl(ctx, "try-restart", "myud.service")
		},
		EnableTimer: func(ctx context.Context) error {
			return runSystemctl(ctx, "enable", "--now", "myud-update.timer")
		},
	}
}

func (u *Updater) client() *http.Client {
	if u.Client != nil {
		return u.Client
	}
	return &http.Client{Timeout: 2 * time.Minute}
}

func (u *Updater) userAgent() string {
	return "myud-agent/" + u.CurrentVersion
}

// Check compares the installed version with the latest stable GitHub release.
func (u *Updater) Check(ctx context.Context) (Result, error) {
	result := Result{CurrentVersion: u.CurrentVersion}

	latest, err := u.latestTag(ctx)
	if err != nil {
		return result, err
	}
	result.LatestVersion = latest

	currentVersion, err := parseVersion(u.CurrentVersion)
	if err != nil {
		return result, fmt.Errorf("текущая версия %q не подходит для обновления: %w", u.CurrentVersion, err)
	}
	latestVersion, err := parseVersion(latest)
	if err != nil {
		return result, err
	}
	result.UpdateAvailable = compareVersions(currentVersion, latestVersion) < 0
	return result, nil
}

// Update checks for a newer release and, if one exists, installs it.
func (u *Updater) Update(ctx context.Context) (Result, error) {
	result, err := u.Check(ctx)
	if err != nil {
		return result, err
	}
	if !result.UpdateAvailable {
		return result, nil
	}
	if err := u.apply(ctx, result.LatestVersion); err != nil {
		return result, err
	}
	result.Updated = true
	return result, nil
}

func (u *Updater) apply(ctx context.Context, latest string) error {
	architecture := u.Arch
	switch architecture {
	case "amd64", "arm64":
	case "arm":
		architecture = "armv6"
	default:
		return fmt.Errorf("неподдерживаемая архитектура %q", u.Arch)
	}

	bundleName := "myud-linux-" + architecture + ".tar.gz"
	bundle, err := u.downloadVerifiedBundle(ctx, latest, bundleName)
	if err != nil {
		return err
	}

	files, err := extractBundle(bundle)
	if err != nil {
		return err
	}
	if err := u.installFiles(files); err != nil {
		return err
	}

	if u.Reload != nil {
		if err := u.Reload(ctx); err != nil {
			return fmt.Errorf("перечитать systemd: %w", err)
		}
	}
	if u.Restart != nil {
		if err := u.Restart(ctx); err != nil {
			return fmt.Errorf("перезапустить службу агента: %w", err)
		}
	}
	if files["myud-update.timer"] != nil && u.EnableTimer != nil {
		if err := u.EnableTimer(ctx); err != nil {
			return fmt.Errorf("включить таймер обновления: %w", err)
		}
	}
	return nil
}

func (u *Updater) downloadVerifiedBundle(ctx context.Context, latest, bundleName string) ([]byte, error) {
	bundleURL, err := u.assetURL(latest, bundleName)
	if err != nil {
		return nil, err
	}
	checksumURL, err := u.assetURL(latest, bundleName+".sha256")
	if err != nil {
		return nil, err
	}

	bundle, err := u.download(ctx, bundleURL, maxBundleBytes)
	if err != nil {
		return nil, fmt.Errorf("скачать архив обновления: %w", err)
	}
	checksum, err := u.download(ctx, checksumURL, maxChecksumBytes)
	if err != nil {
		return nil, fmt.Errorf("скачать контрольную сумму: %w", err)
	}
	if err := verifyChecksum(bundle, checksum, bundleName); err != nil {
		return nil, err
	}
	return bundle, nil
}

func (u *Updater) latestTag(ctx context.Context) (string, error) {
	if u.LatestURL == "" {
		return "", errors.New("не задан адрес последнего релиза")
	}
	latest, err := url.Parse(u.LatestURL)
	if err != nil || latest.Scheme != "https" {
		return "", errors.New("адрес последнего релиза должен использовать HTTPS")
	}

	client := *u.client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, u.LatestURL, nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("User-Agent", u.userAgent())

	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode < 300 || response.StatusCode >= 400 {
		return "", fmt.Errorf("GitHub вернул HTTP %d", response.StatusCode)
	}
	location := response.Header.Get("Location")
	if location == "" {
		return "", errors.New("GitHub не указал адрес релиза")
	}
	target, err := latest.Parse(location)
	if err != nil {
		return "", fmt.Errorf("разобрать адрес релиза: %w", err)
	}
	if target.Scheme != "https" || target.Host != latest.Host {
		return "", errors.New("GitHub перенаправил на неожиданный адрес")
	}

	const marker = "/releases/tag/"
	index := strings.Index(target.Path, marker)
	if index < 0 {
		return "", errors.New("GitHub вернул неожиданный адрес релиза")
	}
	tag, err := url.PathUnescape(strings.Trim(target.Path[index+len(marker):], "/"))
	if err != nil {
		return "", fmt.Errorf("разобрать тег релиза: %w", err)
	}
	if _, err := parseVersion(tag); err != nil {
		return "", err
	}
	return tag, nil
}

func (u *Updater) assetURL(tag, name string) (string, error) {
	base, err := url.Parse(u.LatestURL)
	if err != nil || base.Scheme != "https" || base.Host == "" {
		return "", errors.New("адрес последнего релиза должен использовать HTTPS")
	}
	basePath := strings.TrimSuffix(strings.TrimSuffix(base.Path, "/"), "/latest")
	if basePath == strings.TrimSuffix(base.Path, "/") {
		return "", errors.New("адрес последнего релиза должен заканчиваться на /latest")
	}
	asset := *base
	asset.Path = path.Join(basePath, "download", tag, name)
	asset.RawPath = ""
	asset.RawQuery = ""
	asset.Fragment = ""
	return asset.String(), nil
}

func (u *Updater) download(ctx context.Context, address string, limit int64) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", u.userAgent())

	response, err := u.client().Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", response.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("ответ больше %d байт", limit)
	}
	return body, nil
}

func verifyChecksum(bundle, checksum []byte, filename string) error {
	fields := strings.Fields(string(checksum))
	if len(fields) == 0 {
		return errors.New("контрольная сумма пуста")
	}
	expected := strings.ToLower(fields[0])
	if len(expected) != sha256.Size*2 {
		return errors.New("неверный формат контрольной суммы")
	}
	if _, err := hex.DecodeString(expected); err != nil {
		return errors.New("неверный формат контрольной суммы")
	}
	if len(fields) > 1 && strings.TrimPrefix(fields[1], "*") != filename {
		return errors.New("контрольная сумма относится к другому файлу")
	}

	actual := sha256.Sum256(bundle)
	actualHex := hex.EncodeToString(actual[:])
	if subtle.ConstantTimeCompare([]byte(expected), []byte(actualHex)) != 1 {
		return errors.New("контрольная сумма не совпала")
	}
	return nil
}

var bundleFiles = map[string]bool{
	"myud":                true,
	"myud.service":        true,
	"myud-update.service": true,
	"myud-update.timer":   true,
}

func extractBundle(data []byte) (map[string][]byte, error) {
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("открыть архив обновления: %w", err)
	}
	defer func() { _ = reader.Close() }()

	files := make(map[string][]byte)
	archive := tar.NewReader(reader)
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("прочитать архив обновления: %w", err)
		}
		name := strings.TrimPrefix(header.Name, "./")
		if !bundleFiles[name] {
			continue
		}
		if header.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("файл %s в архиве не является обычным", name)
		}
		if header.Size < 0 || header.Size > maxExtractedFileBytes {
			return nil, fmt.Errorf("файл %s в архиве слишком большой", name)
		}
		content, err := io.ReadAll(io.LimitReader(archive, maxExtractedFileBytes+1))
		if err != nil {
			return nil, fmt.Errorf("прочитать файл %s из архива: %w", name, err)
		}
		if len(content) > maxExtractedFileBytes {
			return nil, fmt.Errorf("файл %s в архиве слишком большой", name)
		}
		files[name] = content
	}

	if len(files["myud"]) == 0 {
		return nil, errors.New("в архиве нет бинарника myud")
	}
	if len(files["myud.service"]) == 0 {
		return nil, errors.New("в архиве нет myud.service")
	}
	return files, nil
}

type fileInstall struct {
	path string
	mode os.FileMode
	data []byte
}

func (u *Updater) installFiles(files map[string][]byte) error {
	if u.BinaryPath == "" {
		u.BinaryPath = DefaultBinaryPath
	}
	if u.UnitDir == "" {
		u.UnitDir = DefaultUnitDir
	}

	install := []fileInstall{{path: u.BinaryPath, mode: 0o755, data: files["myud"]}}
	for _, name := range []string{"myud.service", "myud-update.service", "myud-update.timer"} {
		if content := files[name]; len(content) > 0 {
			install = append(install, fileInstall{
				path: filepath.Join(u.UnitDir, name),
				mode: 0o644,
				data: content,
			})
		}
	}
	return installAtomically(install)
}

type stagedFile struct {
	temporary string
	target    string
}

func installAtomically(files []fileInstall) error {
	staged := make([]stagedFile, 0, len(files))
	cleanup := func() {
		for _, file := range staged {
			_ = os.Remove(file.temporary)
		}
	}
	for _, file := range files {
		directory := filepath.Dir(file.path)
		if err := os.MkdirAll(directory, 0o755); err != nil {
			cleanup()
			return fmt.Errorf("создать каталог %s: %w", directory, err)
		}
		temporary, err := os.CreateTemp(directory, "."+filepath.Base(file.path)+".tmp-*")
		if err != nil {
			cleanup()
			return fmt.Errorf("создать временный файл для %s: %w", file.path, err)
		}
		temporaryName := temporary.Name()
		if _, err := temporary.Write(file.data); err != nil {
			_ = temporary.Close()
			_ = os.Remove(temporaryName)
			cleanup()
			return fmt.Errorf("записать %s: %w", file.path, err)
		}
		if err := temporary.Chmod(file.mode); err != nil {
			_ = temporary.Close()
			_ = os.Remove(temporaryName)
			cleanup()
			return fmt.Errorf("выставить права на %s: %w", file.path, err)
		}
		if err := temporary.Sync(); err != nil {
			_ = temporary.Close()
			_ = os.Remove(temporaryName)
			cleanup()
			return fmt.Errorf("сохранить %s: %w", file.path, err)
		}
		if err := temporary.Close(); err != nil {
			_ = os.Remove(temporaryName)
			cleanup()
			return fmt.Errorf("закрыть %s: %w", file.path, err)
		}
		staged = append(staged, stagedFile{temporary: temporaryName, target: file.path})
	}

	for index, file := range staged {
		if err := os.Rename(file.temporary, file.target); err != nil {
			for _, remaining := range staged[index:] {
				_ = os.Remove(remaining.temporary)
			}
			return fmt.Errorf("установить %s: %w", file.target, err)
		}
	}
	return nil
}

func runSystemctl(ctx context.Context, args ...string) error {
	command := exec.CommandContext(ctx, "systemctl", args...)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		return fmt.Errorf("systemctl %s: %s", strings.Join(args, " "), detail)
	}
	return nil
}

func parseVersion(value string) ([3]int, error) {
	var version [3]int
	normalized := strings.TrimPrefix(strings.TrimSpace(value), "v")
	parts := strings.Split(normalized, ".")
	if len(parts) != 3 {
		return version, fmt.Errorf("версия %q не в формате vX.Y.Z", value)
	}
	for index, part := range parts {
		if part == "" {
			return version, fmt.Errorf("версия %q не в формате vX.Y.Z", value)
		}
		for _, character := range part {
			if character < '0' || character > '9' {
				return version, fmt.Errorf("версия %q не в формате vX.Y.Z", value)
			}
		}
		number, err := strconv.Atoi(part)
		if err != nil {
			return version, fmt.Errorf("версия %q не в формате vX.Y.Z", value)
		}
		version[index] = number
	}
	return version, nil
}

func compareVersions(left, right [3]int) int {
	for index := range left {
		if left[index] < right[index] {
			return -1
		}
		if left[index] > right[index] {
			return 1
		}
	}
	return 0
}
