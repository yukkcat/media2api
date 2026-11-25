package local

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/artifact"
)

type Store struct {
	root           string
	publicEndpoint string
	signingKey     []byte
}

// Config controls the local store and its optional externally readable URL
// projection. The signing key is process secret material; it is never exposed
// in a returned URL or Operator response.
type Config struct {
	Root           string
	PublicEndpoint string
	SigningKey     []byte
}

const (
	mediaPath       = "/v1/media"
	minimumURLTTL   = time.Second
	maximumURLTTL   = 7 * 24 * time.Hour
	signatureScheme = "media2api-local-v1"
)

func New(root string) (*Store, error) {
	return NewWithConfig(Config{Root: root})
}

// NewWithConfig creates a local store. A store without a public endpoint or
// signing key remains fully usable for internal reads and writes, but does
// not claim to support URL delivery.
func NewWithConfig(config Config) (*Store, error) {
	root := config.Root
	if root == "" {
		return nil, fmt.Errorf("Local Object Store root is required")
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve Local Object Store root: %w", err)
	}
	if err := os.MkdirAll(absolute, 0o700); err != nil {
		return nil, fmt.Errorf("create Local Object Store root: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return nil, fmt.Errorf("resolve Local Object Store root links: %w", err)
	}
	endpoint := strings.TrimRight(strings.TrimSpace(config.PublicEndpoint), "/")
	if endpoint != "" {
		parsed, err := url.Parse(endpoint)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return nil, fmt.Errorf("Local Object Store public endpoint must be an absolute HTTP(S) URL")
		}
	}
	return &Store{root: filepath.Clean(resolved), publicEndpoint: endpoint, signingKey: append([]byte(nil), config.SigningKey...)}, nil
}

// PresignGet produces a short-lived URL served by the Media2API API process.
// Local files are private on disk; the URL is an HMAC capability, not a file
// path that can be guessed or traversed.
func (store *Store) PresignGet(ctx context.Context, key string, expires time.Duration) (artifact.SignedURL, error) {
	if err := artifact.ValidateObjectKey(key); err != nil {
		return artifact.SignedURL{}, err
	}
	if err := ctx.Err(); err != nil {
		return artifact.SignedURL{}, err
	}
	if store.publicEndpoint == "" || len(store.signingKey) == 0 {
		return artifact.SignedURL{}, artifact.ErrURLSigningUnavailable
	}
	if expires < minimumURLTTL || expires > maximumURLTTL {
		return artifact.SignedURL{}, fmt.Errorf("Local signed URL expiry must be between %s and %s", minimumURLTTL, maximumURLTTL)
	}
	expiresAt := time.Now().UTC().Add(expires).Unix()
	signature := sign(store.signingKey, key, expiresAt)
	base, err := url.Parse(store.publicEndpoint + mediaPath)
	if err != nil {
		return artifact.SignedURL{}, fmt.Errorf("build Local signed URL: %w", err)
	}
	query := base.Query()
	query.Set("key", key)
	query.Set("expires", strconv.FormatInt(expiresAt, 10))
	query.Set("signature", signature)
	query.Set("scheme", signatureScheme)
	base.RawQuery = query.Encode()
	projection := artifact.SignedURL{URL: base.String(), ExpiresAt: time.Unix(expiresAt, 0).UTC()}
	if err := projection.Validate(); err != nil {
		return artifact.SignedURL{}, err
	}
	return projection, nil
}

// VerifySignedURL verifies the query values used by PresignGet. It is kept on
// the store so the serving endpoint and the signer share exactly one token
// format.
func (store *Store) VerifySignedURL(key string, expiresAt int64, signature string) bool {
	if store == nil || len(store.signingKey) == 0 || strings.TrimSpace(key) == "" || strings.TrimSpace(signature) == "" {
		return false
	}
	if artifact.ValidateObjectKey(key) != nil || expiresAt <= time.Now().UTC().Unix() {
		return false
	}
	want := sign(store.signingKey, key, expiresAt)
	return hmac.Equal([]byte(want), []byte(signature))
}

func sign(key []byte, objectKey string, expiresAt int64) string {
	mac := hmac.New(sha256.New, key)
	_, _ = io.WriteString(mac, signatureScheme+"\n"+objectKey+"\n"+strconv.FormatInt(expiresAt, 10))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (store *Store) Put(ctx context.Context, request artifact.PutRequest) (artifact.StoredObject, error) {
	if err := request.Validate(); err != nil {
		return artifact.StoredObject{}, err
	}
	target, parent, err := store.resolveForWrite(request.Key)
	if err != nil {
		return artifact.StoredObject{}, err
	}
	temporary, err := os.CreateTemp(parent, ".media2api-transfer-*")
	if err != nil {
		return artifact.StoredObject{}, fmt.Errorf("create Local Object Store temporary file: %w", err)
	}
	temporaryName := temporary.Name()
	defer func() { _ = os.Remove(temporaryName) }()
	if err := temporary.Chmod(0o600); err != nil {
		_ = temporary.Close()
		return artifact.StoredObject{}, fmt.Errorf("secure Local Object Store temporary file: %w", err)
	}
	hash := sha256.New()
	limited := &io.LimitedReader{R: contextReader{ctx: ctx, reader: request.Body}, N: request.MaxBytes + 1}
	size, copyErr := io.Copy(io.MultiWriter(temporary, hash), limited)
	if copyErr != nil {
		_ = temporary.Close()
		return artifact.StoredObject{}, fmt.Errorf("stream Local Object Store input: %w", copyErr)
	}
	if size > request.MaxBytes {
		_ = temporary.Close()
		return artifact.StoredObject{}, artifact.ErrObjectTooLarge
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return artifact.StoredObject{}, fmt.Errorf("sync Local Object Store temporary file: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return artifact.StoredObject{}, fmt.Errorf("close Local Object Store temporary file: %w", err)
	}
	var checksum [32]byte
	copy(checksum[:], hash.Sum(nil))
	stored := artifact.StoredObject{Key: request.Key, SizeBytes: size, ChecksumSHA256: checksum}

	if err := os.Link(temporaryName, target); err != nil {
		existing, compareErr := store.compareExisting(target, stored)
		if compareErr != nil {
			if errors.Is(compareErr, os.ErrNotExist) {
				return artifact.StoredObject{}, fmt.Errorf("publish Local Object Store object: %w", err)
			}
			return artifact.StoredObject{}, compareErr
		}
		return existing, nil
	}
	if err := syncDirectory(parent); err != nil {
		return artifact.StoredObject{}, fmt.Errorf("sync Local Object Store directory: %w", err)
	}
	return stored, nil
}

func (store *Store) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	target, err := store.resolveExisting(key)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(target)
	if err != nil {
		return nil, fmt.Errorf("open Local Object Store object: %w", err)
	}
	return file, nil
}

func (store *Store) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := store.resolveExisting(key)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("delete Local Object Store object: %w", err)
	}
	if err := syncDirectory(filepath.Dir(target)); err != nil {
		return fmt.Errorf("sync Local Object Store directory after delete: %w", err)
	}
	return nil
}

// List returns regular files below prefix. It is intentionally an advisory,
// bounded scan used by cleanup discovery; deletion safety is checked in
// PostgreSQL before a candidate is claimed.
func (store *Store) List(ctx context.Context, prefix string, limit int) ([]artifact.ObjectInfo, error) {
	if err := artifact.ValidateObjectPrefix(prefix); err != nil {
		return nil, err
	}
	if limit < 1 || limit > 10000 {
		return nil, fmt.Errorf("Local Object Store listing limit must be between 1 and 10000")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entries := make([]artifact.ObjectInfo, 0, minInt(limit, 64))
	walkErr := filepath.WalkDir(store.root, func(pathname string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
			return nil
		}
		relative, err := filepath.Rel(store.root, pathname)
		if err != nil {
			return err
		}
		key := filepath.ToSlash(relative)
		if prefix != "" && !strings.HasPrefix(key, prefix) {
			return nil
		}
		if err := artifact.ValidateObjectKey(key); err != nil {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		entries = append(entries, artifact.ObjectInfo{Key: key, SizeBytes: info.Size(), LastModified: info.ModTime().UTC()})
		if len(entries) >= limit {
			return errLocalListLimit
		}
		return nil
	})
	if errors.Is(walkErr, errLocalListLimit) {
		walkErr = nil
	}
	if walkErr != nil {
		return nil, fmt.Errorf("list Local Object Store objects: %w", walkErr)
	}
	sort.Slice(entries, func(left, right int) bool { return entries[left].Key < entries[right].Key })
	return entries, nil
}

var errLocalListLimit = errors.New("local object listing limit reached")

func minInt(left, right int) int {
	if left < right {
		return left
	}
	return right
}

func (store *Store) Publish(ctx context.Context, staged artifact.StoredObject, destinationKey string) (artifact.StoredObject, error) {
	if err := ctx.Err(); err != nil {
		return artifact.StoredObject{}, err
	}
	if err := staged.Validate(); err != nil {
		return artifact.StoredObject{}, fmt.Errorf("validate staged Local Object Store object: %w", err)
	}
	if err := artifact.ValidateObjectKey(destinationKey); err != nil {
		return artifact.StoredObject{}, err
	}
	if staged.Key == destinationKey {
		return artifact.StoredObject{}, fmt.Errorf("staging and destination keys must differ")
	}

	source, sourceErr := store.resolveExisting(staged.Key)
	destination, parent, err := store.resolveForWrite(destinationKey)
	if err != nil {
		return artifact.StoredObject{}, err
	}
	expectedDestination := artifact.StoredObject{
		Key:            destinationKey,
		SizeBytes:      staged.SizeBytes,
		ChecksumSHA256: staged.ChecksumSHA256,
	}
	return store.publishResolved(staged, expectedDestination, source, destination, parent, sourceErr)
}

// publishResolved publishes paths that passed the Store's key and containment
// checks. Staging cleanup may race with every read of the resolved source.
func (store *Store) publishResolved(staged, expectedDestination artifact.StoredObject, source, destination, parent string, sourceErr error) (artifact.StoredObject, error) {
	if sourceErr == nil {
		_, sourceErr = store.compareExisting(source, staged)
		if sourceErr != nil {
			sourceErr = fmt.Errorf("verify staged Local Object Store object: %w", sourceErr)
		}
	}
	if sourceErr != nil {
		if errors.Is(sourceErr, os.ErrNotExist) {
			existing, compareErr := store.compareExisting(destination, expectedDestination)
			if compareErr == nil {
				return existing, nil
			}
			if errors.Is(compareErr, os.ErrNotExist) {
				return artifact.StoredObject{}, artifact.ErrObjectNotFound
			}
			return artifact.StoredObject{}, compareErr
		}
		return artifact.StoredObject{}, sourceErr
	}
	if err := os.Link(source, destination); err != nil {
		existing, compareErr := store.compareExisting(destination, expectedDestination)
		if compareErr != nil {
			if errors.Is(compareErr, os.ErrNotExist) {
				return artifact.StoredObject{}, fmt.Errorf("publish Local Object Store object: %w", err)
			}
			return artifact.StoredObject{}, compareErr
		}
		return existing, nil
	}
	if err := syncDirectory(parent); err != nil {
		return artifact.StoredObject{}, fmt.Errorf("sync Local Object Store directory after publish: %w", err)
	}
	return expectedDestination, nil
}

func (store *Store) resolveForWrite(key string) (string, string, error) {
	if err := artifact.ValidateObjectKey(key); err != nil {
		return "", "", err
	}
	target := filepath.Join(store.root, filepath.FromSlash(key))
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", "", fmt.Errorf("create Local Object Store object directory: %w", err)
	}
	resolvedParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", "", fmt.Errorf("resolve Local Object Store object directory: %w", err)
	}
	if !store.contains(resolvedParent) {
		return "", "", fmt.Errorf("Local Object Store key escapes its root")
	}
	target = filepath.Join(resolvedParent, filepath.Base(target))
	if info, err := os.Lstat(target); err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
		return "", "", fmt.Errorf("Local Object Store target is not a regular file")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", "", fmt.Errorf("inspect Local Object Store target: %w", err)
	}
	return target, resolvedParent, nil
}

func (store *Store) resolveExisting(key string) (string, error) {
	if err := artifact.ValidateObjectKey(key); err != nil {
		return "", err
	}
	target := filepath.Join(store.root, filepath.FromSlash(key))
	info, err := os.Lstat(target)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", fmt.Errorf("Local Object Store target is not a regular file")
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", fmt.Errorf("resolve Local Object Store object: %w", err)
	}
	if !store.contains(resolved) {
		return "", fmt.Errorf("Local Object Store key escapes its root")
	}
	return resolved, nil
}

func (store *Store) contains(candidate string) bool {
	relative, err := filepath.Rel(store.root, candidate)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative)
}

func (store *Store) compareExisting(target string, expected artifact.StoredObject) (artifact.StoredObject, error) {
	info, err := os.Lstat(target)
	if err != nil {
		return artifact.StoredObject{}, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return artifact.StoredObject{}, fmt.Errorf("Local Object Store target is not a regular file")
	}
	file, err := os.Open(target)
	if err != nil {
		return artifact.StoredObject{}, fmt.Errorf("open existing Local Object Store object: %w", err)
	}
	hash := sha256.New()
	size, readErr := io.Copy(hash, file)
	closeErr := file.Close()
	if readErr != nil {
		return artifact.StoredObject{}, fmt.Errorf("hash existing Local Object Store object: %w", readErr)
	}
	if closeErr != nil {
		return artifact.StoredObject{}, fmt.Errorf("close existing Local Object Store object: %w", closeErr)
	}
	var checksum [32]byte
	copy(checksum[:], hash.Sum(nil))
	if size != expected.SizeBytes || checksum != expected.ChecksumSHA256 {
		return artifact.StoredObject{}, artifact.ErrObjectConflict
	}
	return artifact.StoredObject{Key: expected.Key, SizeBytes: size, ChecksumSHA256: checksum}, nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (reader contextReader) Read(buffer []byte) (int, error) {
	if err := reader.ctx.Err(); err != nil {
		return 0, err
	}
	return reader.reader.Read(buffer)
}

func syncDirectory(directory string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	handle, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer func() { _ = handle.Close() }()
	return handle.Sync()
}

var _ artifact.ObjectStore = (*Store)(nil)
var _ artifact.StagingStore = (*Store)(nil)
var _ artifact.ObjectLister = (*Store)(nil)
