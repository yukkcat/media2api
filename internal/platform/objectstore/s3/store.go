// Package s3 provides an S3-compatible implementation of the Artifact object
// store. It is intentionally limited to the immutable operations required by
// the Artifact and Ingress modules.
package s3

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/minio/minio-go/v7/pkg/s3utils"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/egress"
)

const (
	checksumMetadataKey = "media2api-sha256"
	sizeMetadataKey     = "media2api-size"
	minimumURLTTL       = time.Second
	maximumURLTTL       = 7 * 24 * time.Hour
)

// Config describes an S3-compatible endpoint. Path-style addressing is
// recommended for MinIO, R2, and private/custom endpoints.
type Config struct {
	Endpoint string
	// PublicEndpoint is an optional endpoint used only when signing URLs for
	// external clients. Data-plane reads and writes continue to use Endpoint.
	// This is needed when the API reaches a private MinIO/S3 endpoint through
	// an internal hostname that is not resolvable by the caller.
	PublicEndpoint string
	Bucket         string
	AccessKey      string
	SecretKey      string
	SessionToken   string
	Region         string
	Secure         bool
	PathStyle      bool
	Egress         *egress.Factory `json:"-"`
}

// Store implements artifact.StagingStore against one bucket.
type Store struct {
	bucket  string
	backend backend
	signer  urlPresigner
}

// backend is deliberately smaller than minio.Client. Keeping this seam lets
// the immutable/idempotent logic be tested without requiring a live S3 server.
type backend interface {
	put(context.Context, string, io.Reader, int64, map[string]string, bool) error
	open(context.Context, string) (io.ReadCloser, error)
	stat(context.Context, string) (objectInfo, error)
	delete(context.Context, string) error
	copy(context.Context, string, string, map[string]string, bool) error
}

type urlPresigner interface {
	presignGet(context.Context, string, time.Duration) (artifact.SignedURL, error)
}

type objectListerBackend interface {
	list(context.Context, string, int) ([]artifact.ObjectInfo, error)
}

type multipartListerBackend interface {
	listIncompleteUploads(context.Context, string, int) ([]artifact.MultipartUpload, error)
}

type multipartAborterBackend interface {
	abortMultipart(context.Context, string, string) error
}

type objectInfo struct {
	size     int64
	checksum [32]byte
	hasHash  bool
}

// New creates an S3-compatible Store. It does not create the bucket or make a
// network request; bucket provisioning is intentionally handled by deployment
// (for example, the Compose minio-init service).
func New(config Config) (*Store, error) {
	endpoint, secure, err := normalizeEndpoint(config.Endpoint, config.Secure)
	if err != nil {
		return nil, err
	}
	bucket := strings.TrimSpace(config.Bucket)
	if err := s3utils.CheckValidBucketName(bucket); err != nil {
		return nil, fmt.Errorf("validate S3 bucket: %w", err)
	}
	accessKey := strings.TrimSpace(config.AccessKey)
	secretKey := strings.TrimSpace(config.SecretKey)
	if accessKey == "" || secretKey == "" {
		return nil, errors.New("S3 access key and secret key are required")
	}
	factory := config.Egress
	if factory == nil {
		factory = egress.NewFactory(egress.Selector{})
	}
	var transport = factory.Client(egress.ClientOptions{}).Transport
	options := &minio.Options{
		Creds:     credentials.NewStaticV4(accessKey, secretKey, config.SessionToken),
		Secure:    secure,
		Region:    strings.TrimSpace(config.Region),
		Transport: transport,
	}
	if config.PathStyle {
		options.BucketLookup = minio.BucketLookupPath
	}
	client, err := minio.New(endpoint, options)
	if err != nil {
		return nil, fmt.Errorf("create S3 client: %w", err)
	}
	core := &minio.Core{Client: client}
	store := &Store{
		bucket:  bucket,
		backend: &minioBackend{client: client, core: core, bucket: bucket},
	}
	publicEndpoint := strings.TrimSpace(config.PublicEndpoint)
	if publicEndpoint != "" {
		publicHost, publicSecure, publicErr := normalizeEndpoint(publicEndpoint, config.Secure)
		if publicErr != nil {
			return nil, fmt.Errorf("parse S3 public endpoint: %w", publicErr)
		}
		publicOptions := *options
		publicOptions.Secure = publicSecure
		publicClient, publicErr := minio.New(publicHost, &publicOptions)
		if publicErr != nil {
			return nil, fmt.Errorf("create S3 public signer: %w", publicErr)
		}
		store.signer = &minioBackend{client: publicClient, core: &minio.Core{Client: publicClient}, bucket: bucket}
	}
	return store, nil
}

// Put persists a bounded object under an immutable key. The body is spooled to
// a private temporary file first, so an oversized or canceled request never
// leaves a partial remote object.
func (store *Store) Put(ctx context.Context, request artifact.PutRequest) (artifact.StoredObject, error) {
	if err := request.Validate(); err != nil {
		return artifact.StoredObject{}, err
	}
	if err := ctx.Err(); err != nil {
		return artifact.StoredObject{}, err
	}
	temporary, size, checksum, err := spool(ctx, request.Body, request.MaxBytes)
	if err != nil {
		return artifact.StoredObject{}, err
	}
	temporaryName := temporary.Name()
	defer func() { _ = os.Remove(temporaryName) }()
	defer func() { _ = temporary.Close() }()
	expected := artifact.StoredObject{Key: request.Key, SizeBytes: size, ChecksumSHA256: checksum}

	if existing, statErr := store.inspect(ctx, request.Key); statErr == nil {
		if sameObject(existing, expected) {
			return expected, nil
		}
		return artifact.StoredObject{}, artifact.ErrObjectConflict
	} else if !isNotFound(statErr) {
		return artifact.StoredObject{}, statErr
	}

	if _, err := temporary.Seek(0, io.SeekStart); err != nil {
		return artifact.StoredObject{}, fmt.Errorf("rewind S3 temporary object: %w", err)
	}
	if err := store.backend.put(ctx, request.Key, temporary, size, metadataFor(expected), true); err != nil {
		if isPrecondition(err) {
			existing, inspectErr := store.inspect(ctx, request.Key)
			if inspectErr == nil && sameObject(existing, expected) {
				return expected, nil
			}
			if inspectErr != nil && !isNotFound(inspectErr) {
				return artifact.StoredObject{}, inspectErr
			}
			return artifact.StoredObject{}, artifact.ErrObjectConflict
		}
		return artifact.StoredObject{}, store.wrapError("put S3 object", request.Key, err)
	}
	return expected, nil
}

// Open returns a streaming reader for an existing object. Stat is performed
// first because minio's GetObject reports some missing-object errors lazily on
// the first Read.
func (store *Store) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	if err := artifact.ValidateObjectKey(key); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := store.backend.stat(ctx, key); err != nil {
		return nil, store.wrapError("stat S3 object", key, err)
	}
	reader, err := store.backend.open(ctx, key)
	if err != nil {
		return nil, store.wrapError("open S3 object", key, err)
	}
	return reader, nil
}

// Delete removes an object. Missing objects are treated as an idempotent
// success, matching the Local Object Store contract.
func (store *Store) Delete(ctx context.Context, key string) error {
	if err := artifact.ValidateObjectKey(key); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := store.backend.delete(ctx, key); err != nil && !isNotFound(err) {
		return store.wrapError("delete S3 object", key, err)
	}
	return nil
}

// TestConnection performs a bounded write/read/delete probe. It does not
// inspect public URL behavior and uses a unique temporary key.
func (store *Store) TestConnection(ctx context.Context) error {
	var suffix [12]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return fmt.Errorf("create S3 probe key: %w", err)
	}
	key := "media2api-probes/" + hex.EncodeToString(suffix[:])
	cleanupDone := false
	defer func() {
		if cleanupDone {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = store.Delete(cleanupCtx, key)
	}()
	body := []byte("media2api-storage-probe")
	stored, err := store.Put(ctx, artifact.PutRequest{Key: key, Body: bytes.NewReader(body), MaxBytes: int64(len(body))})
	if err != nil {
		return err
	}
	reader, err := store.Open(ctx, stored.Key)
	if err != nil {
		return err
	}
	readBody, readErr := io.ReadAll(io.LimitReader(reader, int64(len(body))+1))
	closeErr := reader.Close()
	if readErr != nil {
		return readErr
	}
	if closeErr != nil {
		return closeErr
	}
	if !bytes.Equal(readBody, body) {
		return errors.New("S3 probe object contents did not round-trip")
	}
	if err := store.Delete(ctx, key); err != nil {
		return err
	}
	cleanupDone = true
	return nil
}

// List returns a bounded advisory listing for cleanup discovery. The caller
// must perform a durable reference check before deleting any returned key.
func (store *Store) List(ctx context.Context, prefix string, limit int) ([]artifact.ObjectInfo, error) {
	if err := artifact.ValidateObjectPrefix(prefix); err != nil {
		return nil, err
	}
	if limit < 1 || limit > 10000 {
		return nil, fmt.Errorf("S3 Object Store listing limit must be between 1 and 10000")
	}
	lister, ok := store.backend.(objectListerBackend)
	if !ok {
		return nil, artifact.ErrObjectListingUnavailable
	}
	objects, err := lister.list(ctx, prefix, limit)
	if err != nil {
		return nil, store.wrapError("list S3 objects", prefix, err)
	}
	for index := range objects {
		if err := objects[index].Validate(); err != nil {
			return nil, fmt.Errorf("validate listed S3 object %d: %w", index, err)
		}
	}
	sort.Slice(objects, func(left, right int) bool { return objects[left].Key < objects[right].Key })
	return objects, nil
}

// ListIncompleteUploads returns a bounded listing of multipart uploads. It
// is optional because some S3-compatible gateways do not expose the API.
func (store *Store) ListIncompleteUploads(ctx context.Context, prefix string, limit int) ([]artifact.MultipartUpload, error) {
	if err := artifact.ValidateObjectPrefix(prefix); err != nil {
		return nil, err
	}
	if limit < 1 || limit > 10000 {
		return nil, fmt.Errorf("S3 multipart listing limit must be between 1 and 10000")
	}
	lister, ok := store.backend.(multipartListerBackend)
	if !ok {
		return nil, artifact.ErrMultipartListingUnavailable
	}
	uploads, err := lister.listIncompleteUploads(ctx, prefix, limit)
	if err != nil {
		return nil, store.wrapError("list S3 multipart uploads", prefix, err)
	}
	for index := range uploads {
		if err := uploads[index].Validate(); err != nil {
			return nil, fmt.Errorf("validate listed S3 multipart upload %d: %w", index, err)
		}
	}
	sort.Slice(uploads, func(left, right int) bool {
		if uploads[left].Key == uploads[right].Key {
			return uploads[left].UploadID < uploads[right].UploadID
		}
		return uploads[left].Key < uploads[right].Key
	})
	return uploads, nil
}

// AbortMultipart aborts one incomplete upload by its opaque upload ID.
func (store *Store) AbortMultipart(ctx context.Context, key, uploadID string) error {
	if err := artifact.ValidateObjectKey(key); err != nil {
		return err
	}
	if strings.TrimSpace(uploadID) == "" || len(uploadID) > 1024 || strings.ContainsAny(uploadID, "\x00\r\n") {
		return fmt.Errorf("S3 multipart upload ID is invalid")
	}
	aborter, ok := store.backend.(multipartAborterBackend)
	if !ok {
		return artifact.ErrMultipartAbortUnavailable
	}
	if err := aborter.abortMultipart(ctx, key, uploadID); err != nil {
		return store.wrapError("abort S3 multipart upload", key, err)
	}
	return nil
}

// PresignGet returns a short-lived URL for a private object. The method does
// not persist the URL and does not make the object public. S3-compatible
// providers limit SigV4 GET URLs to seven days, so the bound is enforced here
// instead of relying on provider-specific error text.
func (store *Store) PresignGet(ctx context.Context, key string, expires time.Duration) (artifact.SignedURL, error) {
	if err := artifact.ValidateObjectKey(key); err != nil {
		return artifact.SignedURL{}, err
	}
	if err := ctx.Err(); err != nil {
		return artifact.SignedURL{}, err
	}
	if expires < minimumURLTTL || expires > maximumURLTTL {
		return artifact.SignedURL{}, fmt.Errorf("S3 signed URL expiry must be between %s and %s", minimumURLTTL, maximumURLTTL)
	}
	presigner := store.signer
	if presigner == nil {
		var ok bool
		presigner, ok = store.backend.(urlPresigner)
		if !ok {
			return artifact.SignedURL{}, artifact.ErrURLSigningUnavailable
		}
	}
	projection, err := presigner.presignGet(ctx, key, expires)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return artifact.SignedURL{}, err
		}
		return artifact.SignedURL{}, store.wrapError("presign S3 object", key, err)
	}
	if err := projection.Validate(); err != nil {
		return artifact.SignedURL{}, fmt.Errorf("validate S3 signed URL for %q: %w", key, err)
	}
	return projection, nil
}

// Publish atomically promotes a verified staging object to an immutable
// destination key. A conditional destination copy prevents a concurrent
// publisher from replacing different bytes; replaying the same bytes is
// idempotent.
func (store *Store) Publish(ctx context.Context, staged artifact.StoredObject, destinationKey string) (artifact.StoredObject, error) {
	if err := staged.Validate(); err != nil {
		return artifact.StoredObject{}, fmt.Errorf("validate staged S3 object: %w", err)
	}
	if err := artifact.ValidateObjectKey(destinationKey); err != nil {
		return artifact.StoredObject{}, err
	}
	if staged.Key == destinationKey {
		return artifact.StoredObject{}, errors.New("staging and destination keys must differ")
	}
	if err := ctx.Err(); err != nil {
		return artifact.StoredObject{}, err
	}

	source, sourceErr := store.inspect(ctx, staged.Key)
	if sourceErr != nil {
		if !isNotFound(sourceErr) {
			return artifact.StoredObject{}, sourceErr
		}
		destination, destinationErr := store.inspect(ctx, destinationKey)
		if destinationErr == nil && sameObject(destination, staged) {
			return stagedWithKey(staged, destinationKey), nil
		}
		if destinationErr != nil && !isNotFound(destinationErr) {
			return artifact.StoredObject{}, destinationErr
		}
		if destinationErr == nil {
			return artifact.StoredObject{}, artifact.ErrObjectConflict
		}
		return artifact.StoredObject{}, artifact.ErrObjectNotFound
	}
	if !sameObject(source, staged) {
		return artifact.StoredObject{}, artifact.ErrObjectConflict
	}

	if err := store.backend.copy(ctx, staged.Key, destinationKey, metadataFor(staged), true); err != nil {
		if isPrecondition(err) {
			destination, inspectErr := store.inspect(ctx, destinationKey)
			if inspectErr == nil && sameObject(destination, staged) {
				return stagedWithKey(staged, destinationKey), nil
			}
			if inspectErr != nil && !isNotFound(inspectErr) {
				return artifact.StoredObject{}, inspectErr
			}
			return artifact.StoredObject{}, artifact.ErrObjectConflict
		}
		return artifact.StoredObject{}, store.wrapError("publish S3 object", destinationKey, err)
	}
	// Verify the destination after the server-side copy. This catches providers
	// that accept the request but do not retain user metadata reliably.
	destination, err := store.inspect(ctx, destinationKey)
	if err != nil {
		return artifact.StoredObject{}, err
	}
	if !sameObject(destination, staged) {
		return artifact.StoredObject{}, artifact.ErrObjectConflict
	}
	return stagedWithKey(staged, destinationKey), nil
}

func (store *Store) inspect(ctx context.Context, key string) (objectInfo, error) {
	if err := artifact.ValidateObjectKey(key); err != nil {
		return objectInfo{}, err
	}
	info, err := store.backend.stat(ctx, key)
	if err != nil {
		return objectInfo{}, store.wrapError("stat S3 object", key, err)
	}
	if info.hasHash {
		return info, nil
	}
	if info.size < 0 {
		return objectInfo{}, fmt.Errorf("S3 object %q reported a negative size", key)
	}
	reader, err := store.backend.open(ctx, key)
	if err != nil {
		return objectInfo{}, store.wrapError("open S3 object for checksum", key, err)
	}
	hash := sha256.New()
	readSize, readErr := io.Copy(hash, io.LimitReader(contextReader{ctx: ctx, reader: reader}, info.size+1))
	closeErr := reader.Close()
	if readErr != nil {
		return objectInfo{}, store.wrapError("hash S3 object", key, readErr)
	}
	if closeErr != nil {
		return objectInfo{}, store.wrapError("close S3 object", key, closeErr)
	}
	if readSize != info.size {
		return objectInfo{}, fmt.Errorf("S3 object %q size changed while reading", key)
	}
	var checksum [32]byte
	copy(checksum[:], hash.Sum(nil))
	info.checksum = checksum
	info.hasHash = true
	return info, nil
}

func spool(ctx context.Context, body io.Reader, maxBytes int64) (*os.File, int64, [32]byte, error) {
	temporary, err := os.CreateTemp("", ".media2api-s3-transfer-*")
	if err != nil {
		return nil, 0, [32]byte{}, fmt.Errorf("create S3 temporary object: %w", err)
	}
	if err := temporary.Chmod(0o600); err != nil {
		_ = temporary.Close()
		_ = os.Remove(temporary.Name())
		return nil, 0, [32]byte{}, fmt.Errorf("secure S3 temporary object: %w", err)
	}
	hash := sha256.New()
	limit := maxBytes
	if maxBytes < int64(^uint64(0)>>1) {
		limit++
	}
	limited := &io.LimitedReader{R: contextReader{ctx: ctx, reader: body}, N: limit}
	size, copyErr := io.Copy(io.MultiWriter(temporary, hash), limited)
	if copyErr != nil {
		_ = temporary.Close()
		_ = os.Remove(temporary.Name())
		return nil, 0, [32]byte{}, fmt.Errorf("stream S3 object: %w", copyErr)
	}
	if size > maxBytes {
		_ = temporary.Close()
		_ = os.Remove(temporary.Name())
		return nil, 0, [32]byte{}, artifact.ErrObjectTooLarge
	}
	var checksum [32]byte
	copy(checksum[:], hash.Sum(nil))
	return temporary, size, checksum, nil
}

func metadataFor(object artifact.StoredObject) map[string]string {
	return map[string]string{
		checksumMetadataKey: hex.EncodeToString(object.ChecksumSHA256[:]),
		sizeMetadataKey:     strconv.FormatInt(object.SizeBytes, 10),
	}
}

func sameObject(info objectInfo, expected artifact.StoredObject) bool {
	return info.size == expected.SizeBytes && info.hasHash && info.checksum == expected.ChecksumSHA256
}

func stagedWithKey(staged artifact.StoredObject, key string) artifact.StoredObject {
	staged.Key = key
	return staged
}

func normalizeEndpoint(raw string, secure bool) (string, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false, errors.New("S3 endpoint is required")
	}
	hasScheme := strings.Contains(raw, "://")
	if !hasScheme {
		scheme := "http"
		if secure {
			scheme = "https"
		}
		raw = scheme + "://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		if err == nil {
			err = errors.New("endpoint host is missing")
		}
		return "", false, fmt.Errorf("parse S3 endpoint: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", false, fmt.Errorf("S3 endpoint scheme %q must be http or https", parsed.Scheme)
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", false, errors.New("S3 endpoint must not contain credentials, query, or fragment")
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return "", false, errors.New("S3 endpoint must not contain a path")
	}
	parsed.Path = ""
	return strings.TrimRight(parsed.String(), "/"), parsed.Scheme == "https", nil
}

// ValidateEndpoint checks an endpoint using the same rules as Store.New
// without constructing a client or making a network request.
func ValidateEndpoint(raw string, secure bool) error {
	_, _, err := normalizeEndpoint(raw, secure)
	return err
}

func isNotFound(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, artifact.ErrObjectNotFound) {
		return true
	}
	var response minio.ErrorResponse
	if errors.As(err, &response) {
		return response.Code == minio.NoSuchKey || response.Code == minio.NoSuchBucket || response.StatusCode == 404
	}
	return false
}

func isPrecondition(err error) bool {
	if err == nil {
		return false
	}
	var response minio.ErrorResponse
	if errors.As(err, &response) {
		return response.Code == minio.PreconditionFailed || response.StatusCode == 412
	}
	return false
}

func (store *Store) wrapError(operation, key string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if isNotFound(err) {
		return fmt.Errorf("%s %q: %w", operation, key, errors.Join(artifact.ErrObjectNotFound, err))
	}
	return fmt.Errorf("%s %q: %w", operation, key, err)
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

type minioBackend struct {
	client *minio.Client
	core   *minio.Core
	bucket string
}

func (backend *minioBackend) presignGet(ctx context.Context, key string, expires time.Duration) (artifact.SignedURL, error) {
	issuedAt := time.Now().UTC()
	value, err := backend.client.PresignedGetObject(ctx, backend.bucket, key, expires, nil)
	if err != nil {
		return artifact.SignedURL{}, err
	}
	return artifact.SignedURL{
		URL:       value.String(),
		ExpiresAt: issuedAt.Add(expires),
	}, nil
}

func (backend *minioBackend) put(ctx context.Context, key string, body io.Reader, size int64, metadata map[string]string, ifNoneMatch bool) error {
	options := minio.PutObjectOptions{UserMetadata: metadata, DisableMultipart: true}
	if ifNoneMatch {
		options.SetMatchETagExcept("*")
	}
	_, err := backend.client.PutObject(ctx, backend.bucket, key, body, size, options)
	return err
}

func (backend *minioBackend) open(ctx context.Context, key string) (io.ReadCloser, error) {
	return backend.client.GetObject(ctx, backend.bucket, key, minio.GetObjectOptions{})
}

func (backend *minioBackend) stat(ctx context.Context, key string) (objectInfo, error) {
	info, err := backend.client.StatObject(ctx, backend.bucket, key, minio.StatObjectOptions{})
	if err != nil {
		return objectInfo{}, err
	}
	result := objectInfo{size: info.Size}
	if checksum, ok := metadataValue(info, checksumMetadataKey); ok {
		decoded, decodeErr := hex.DecodeString(checksum)
		if decodeErr == nil && len(decoded) == sha256.Size {
			copy(result.checksum[:], decoded)
			result.hasHash = true
		}
	}
	return result, nil
}

func (backend *minioBackend) delete(ctx context.Context, key string) error {
	return backend.client.RemoveObject(ctx, backend.bucket, key, minio.RemoveObjectOptions{})
}

func (backend *minioBackend) list(ctx context.Context, prefix string, limit int) ([]artifact.ObjectInfo, error) {
	listContext, cancel := context.WithCancel(ctx)
	defer cancel()
	objects := make([]artifact.ObjectInfo, 0, limit)
	for value := range backend.client.ListObjects(listContext, backend.bucket, minio.ListObjectsOptions{
		Prefix: prefix, Recursive: true,
	}) {
		if value.Err != nil {
			return nil, value.Err
		}
		objects = append(objects, artifact.ObjectInfo{Key: value.Key, SizeBytes: value.Size, LastModified: value.LastModified.UTC()})
		if len(objects) >= limit {
			cancel()
			break
		}
	}
	return objects, nil
}

func (backend *minioBackend) listIncompleteUploads(ctx context.Context, prefix string, limit int) ([]artifact.MultipartUpload, error) {
	listContext, cancel := context.WithCancel(ctx)
	defer cancel()
	uploads := make([]artifact.MultipartUpload, 0, limit)
	for value := range backend.client.ListIncompleteUploads(listContext, backend.bucket, prefix, true) {
		if value.Err != nil {
			return nil, value.Err
		}
		// Delimited listings can contain a common-prefix marker without an
		// upload ID. It is not an abortable upload and must be ignored.
		if value.UploadID == "" {
			continue
		}
		uploads = append(uploads, artifact.MultipartUpload{
			Key: value.Key, UploadID: value.UploadID, InitiatedAt: value.Initiated.UTC(),
		})
		if len(uploads) >= limit {
			cancel()
			break
		}
	}
	return uploads, nil
}

func (backend *minioBackend) abortMultipart(ctx context.Context, key, uploadID string) error {
	return backend.core.AbortMultipartUpload(ctx, backend.bucket, key, uploadID)
}

func (backend *minioBackend) copy(ctx context.Context, source, destination string, metadata map[string]string, ifNoneMatch bool) error {
	headers := make(map[string]string, len(metadata)+1)
	for key, value := range metadata {
		headers["x-amz-meta-"+key] = value
	}
	if ifNoneMatch {
		// Core.CopyObject exposes the destination request headers through its
		// metadata map; PutObjectOptions custom headers are not propagated by
		// minio-go's copy implementation.
		headers["If-None-Match"] = "*"
	}
	_, err := backend.core.CopyObject(ctx, backend.bucket, source, backend.bucket, destination, headers, minio.CopySrcOptions{}, minio.PutObjectOptions{})
	return err
}

func metadataValue(info minio.ObjectInfo, wanted string) (string, bool) {
	wanted = strings.ToLower(wanted)
	for key, value := range info.UserMetadata {
		if strings.ToLower(strings.TrimPrefix(strings.ToLower(key), "x-amz-meta-")) == wanted {
			return value, true
		}
	}
	for key, values := range info.Metadata {
		if strings.ToLower(strings.TrimPrefix(strings.ToLower(key), "x-amz-meta-")) == wanted && len(values) > 0 {
			return values[0], true
		}
	}
	return "", false
}

var _ artifact.ObjectStore = (*Store)(nil)
var _ artifact.StagingStore = (*Store)(nil)
var _ artifact.URLSigner = (*Store)(nil)
var _ artifact.ObjectLister = (*Store)(nil)
var _ artifact.MultipartLister = (*Store)(nil)
var _ artifact.MultipartAborter = (*Store)(nil)
