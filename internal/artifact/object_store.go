package artifact

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"strings"
	"time"
)

var (
	ErrObjectTooLarge              = errors.New("Object Store input exceeds the byte limit")
	ErrObjectConflict              = errors.New("Object Store key already contains different bytes")
	ErrObjectNotFound              = errors.New("Object Store object was not found")
	ErrObjectEvidenceChanged       = errors.New("Object Store object evidence changed")
	ErrURLSigningUnavailable       = errors.New("Object Store signed URL projection is unavailable")
	ErrObjectListingUnavailable    = errors.New("Object Store object listing is unavailable")
	ErrMultipartListingUnavailable = errors.New("Object Store multipart listing is unavailable")
	ErrMultipartAbortUnavailable   = errors.New("Object Store multipart abort is unavailable")
)

type PutRequest struct {
	Key      string
	Body     io.Reader
	MaxBytes int64
}

func (request PutRequest) Validate() error {
	if err := ValidateObjectKey(request.Key); err != nil {
		return err
	}
	if request.Body == nil || request.MaxBytes < 1 {
		return fmt.Errorf("Object Store body and positive byte limit are required")
	}
	return nil
}

type StoredObject struct {
	Key            string
	SizeBytes      int64
	ChecksumSHA256 [32]byte
}

// SignedURL is an ephemeral Artifact Projection. It is intentionally not
// persisted with the Artifact record; callers should treat it as a short-lived
// capability to read one private object.
type SignedURL struct {
	URL       string
	ExpiresAt time.Time
}

func (projection SignedURL) Validate() error {
	value := strings.TrimSpace(projection.URL)
	if value == "" || projection.ExpiresAt.IsZero() {
		return fmt.Errorf("signed URL and expiry are required")
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return fmt.Errorf("signed URL must be an absolute HTTP(S) URL")
	}
	return nil
}

func (object StoredObject) Validate() error {
	if err := ValidateObjectKey(object.Key); err != nil {
		return err
	}
	if object.SizeBytes < 1 || object.ChecksumSHA256 == ([32]byte{}) {
		return fmt.Errorf("stored Object requires positive size and checksum")
	}
	return nil
}

type ObjectStore interface {
	Put(context.Context, PutRequest) (StoredObject, error)
	Open(context.Context, string) (io.ReadCloser, error)
	Delete(context.Context, string) error
}

// ObjectInfo is the bounded metadata returned by an Object Store listing.
// Listings are advisory only: callers must re-check durable references before
// deleting an object.
type ObjectInfo struct {
	Key          string
	SizeBytes    int64
	LastModified time.Time
}

func (info ObjectInfo) Validate() error {
	if err := ValidateObjectKey(info.Key); err != nil {
		return err
	}
	if info.SizeBytes < 0 || info.LastModified.IsZero() {
		return fmt.Errorf("listed Object Store object metadata is invalid")
	}
	return nil
}

// MultipartUpload identifies an incomplete multipart upload. Upload IDs are
// opaque provider values and are never interpreted as object-store paths.
type MultipartUpload struct {
	Key         string
	UploadID    string
	InitiatedAt time.Time
}

func (upload MultipartUpload) Validate() error {
	if err := ValidateObjectKey(upload.Key); err != nil {
		return err
	}
	if strings.TrimSpace(upload.UploadID) == "" || len(upload.UploadID) > 1024 ||
		strings.ContainsAny(upload.UploadID, "\x00\r\n") || upload.InitiatedAt.IsZero() {
		return fmt.Errorf("listed multipart upload metadata is invalid")
	}
	return nil
}

// ObjectLister and MultipartLister are optional capabilities. A cleanup
// worker may use them to discover objects left behind between durable state
// transitions; the database remains the authority for deletion safety.
type ObjectLister interface {
	List(context.Context, string, int) ([]ObjectInfo, error)
}

type MultipartLister interface {
	ListIncompleteUploads(context.Context, string, int) ([]MultipartUpload, error)
}

type MultipartAborter interface {
	AbortMultipart(context.Context, string, string) error
}

// URLSigner is an optional seam implemented by stores that can issue
// short-lived read capabilities. ObjectStore deliberately does not require
// it, so local stores and other private implementations remain valid.
type URLSigner interface {
	PresignGet(context.Context, string, time.Duration) (SignedURL, error)
}

// StagingStore atomically publishes already-persisted and verified bytes from
// a private staging key to their durable Artifact key. Publish is idempotent
// when the destination already contains the same evidence and must never
// replace different bytes.
type StagingStore interface {
	ObjectStore
	Publish(context.Context, StoredObject, string) (StoredObject, error)
}

// StoreResolver resolves durable store names recorded with Artifact evidence.
// Readers must use that evidence rather than the current default for new writes.
type StoreResolver interface {
	ResolveStore(context.Context, string) (StagingStore, error)
}

type StoreOptions struct {
	UploadTimeout time.Duration
}

// StoreSelector applies a frozen output policy without mutating shared stores.
type StoreSelector interface {
	SelectStore(context.Context, string, StoreOptions) (StagingStore, error)
}

type StoreCatalog interface {
	StoreResolver
	StoreNames() []string
}

// ResolveObjectStore reads the exact location recorded with the Artifact.
func ResolveObjectStore(ctx context.Context, store ObjectStore, defaultName, recordedName string) (ObjectStore, error) {
	if resolver, ok := store.(StoreResolver); ok {
		return resolver.ResolveStore(ctx, recordedName)
	}
	if store == nil || recordedName == "" {
		return nil, fmt.Errorf("Object Store %q is unavailable", recordedName)
	}
	if recordedName != defaultName {
		return nil, fmt.Errorf("Artifact belongs to Object Store %q, configured Object Store is %q", recordedName, defaultName)
	}
	return store, nil
}

func ValidateObjectKey(key string) error {
	if key == "" || strings.ContainsRune(key, '\x00') || strings.Contains(key, "\\") ||
		strings.Contains(key, ":") || strings.HasPrefix(key, "/") || path.IsAbs(key) || path.Clean(key) != key {
		return fmt.Errorf("Object Store key is not a canonical relative path")
	}
	for _, segment := range strings.Split(key, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return fmt.Errorf("Object Store key contains an unsafe path segment")
		}
	}
	return nil
}

// ValidateObjectPrefix accepts the canonical relative prefixes used by
// discovery. An optional trailing slash is preserved and allowed.
func ValidateObjectPrefix(prefix string) error {
	if prefix == "" {
		return nil
	}
	if strings.ContainsRune(prefix, '\x00') || strings.Contains(prefix, "\\") ||
		strings.Contains(prefix, ":") || strings.HasPrefix(prefix, "/") || path.IsAbs(prefix) {
		return fmt.Errorf("Object Store prefix is not a canonical relative path")
	}
	trimmed := strings.TrimSuffix(prefix, "/")
	if trimmed == "" {
		return fmt.Errorf("Object Store prefix is invalid")
	}
	if err := ValidateObjectKey(trimmed); err != nil {
		return err
	}
	return nil
}
