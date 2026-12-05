package postgres

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/media"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/provider"
)

const defaultInputArtifactMaxBytes = 64 << 20

var (
	// ErrInputArtifactUnavailable is deliberately opaque: callers must not
	// learn whether an Artifact was absent, unbound to the Job, expired, or
	// stored in a disabled backend.
	ErrInputArtifactUnavailable = errors.New("provider Input Artifact is unavailable")
	ErrInputArtifactIntegrity   = errors.New("provider Input Artifact failed integrity checks")
)

// InputArtifactResolverConfig resolves recorded stores when Store implements
// artifact.StoreResolver; StoreName is used for a single-store deployment.
type InputArtifactResolverConfig struct {
	URLSigner artifact.URLSigner
	StoreName string
	Store     artifact.ObjectStore
	MaxBytes  int64
	Clock     clock.Clock
}

type InputArtifactResolver struct {
	urlSigner artifact.URLSigner
	queries   providerInputArtifactQueries
	store     artifact.ObjectStore
	storeName string
	maxBytes  int64
	clock     clock.Clock
}

type providerInputArtifactQueries interface {
	ResolveProviderInputArtifact(context.Context, postgresdb.ResolveProviderInputArtifactParams) (postgresdb.ResolveProviderInputArtifactRow, error)
}

// NewInputArtifactResolver creates a resolver backed by PostgreSQL and the
// configured Object Store. It never returns a raw database row to a provider
// adapter and never accepts an Artifact ID without a Job binding.
func NewInputArtifactResolver(pool *pgxpool.Pool, config InputArtifactResolverConfig) (*InputArtifactResolver, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	return newInputArtifactResolver(postgresdb.New(pool), config)
}

func newInputArtifactResolver(queries providerInputArtifactQueries, config InputArtifactResolverConfig) (*InputArtifactResolver, error) {
	if queries == nil {
		return nil, fmt.Errorf("provider Input Artifact queries are required")
	}
	if config.Store == nil {
		return nil, fmt.Errorf("provider Input Artifact Object Store is required")
	}
	if strings.TrimSpace(config.StoreName) == "" {
		config.StoreName = "local"
	}
	if config.MaxBytes == 0 {
		config.MaxBytes = defaultInputArtifactMaxBytes
	}
	if config.MaxBytes < 1 {
		return nil, fmt.Errorf("provider Input Artifact byte limit must be positive")
	}
	if config.Clock == nil {
		config.Clock = clock.System{}
	}
	if config.URLSigner == nil {
		config.URLSigner, _ = config.Store.(artifact.URLSigner)
	}
	return &InputArtifactResolver{
		urlSigner: config.URLSigner,
		queries:   queries, store: config.Store, storeName: strings.TrimSpace(config.StoreName), maxBytes: config.MaxBytes, clock: config.Clock,
	}, nil
}

// Open implements provider.InputResolver. Authorization is tied to the
// immutable internal Tenant/Job IDs in the ExecutionSnapshot and the
// job_input_artifacts relation; an Artifact merely existing in the tenant is
// insufficient.
func (resolver *InputArtifactResolver) Open(ctx context.Context, snapshot provider.ExecutionSnapshot, reference media.ArtifactReference) (provider.Input, error) {
	if resolver == nil || resolver.queries == nil || resolver.store == nil || ctx == nil {
		return provider.Input{}, ErrInputArtifactUnavailable
	}
	if err := ctx.Err(); err != nil {
		return provider.Input{}, err
	}
	if err := snapshot.Validate(); err != nil {
		return provider.Input{}, ErrInputArtifactUnavailable
	}
	artifactID, err := databaseID(reference.ArtifactID, idPrefixArtifact)
	if err != nil {
		return provider.Input{}, ErrInputArtifactUnavailable
	}
	row, err := resolver.queries.ResolveProviderInputArtifact(ctx, postgresdb.ResolveProviderInputArtifactParams{
		TenantID: snapshot.TenantID, JobID: snapshot.JobID, ArtifactID: artifactID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return provider.Input{}, ErrInputArtifactUnavailable
	}
	if err != nil {
		return provider.Input{}, ErrInputArtifactUnavailable
	}
	store, err := artifact.ResolveObjectStore(ctx, resolver.store, resolver.storeName, row.Store)
	if err != nil {
		return provider.Input{}, ErrInputArtifactUnavailable
	}
	if err := validateProviderInputArtifactRowAt(row, snapshot, artifactID, row.Store, resolver.maxBytes, resolver.clock.Now().UTC()); err != nil {
		return provider.Input{}, ErrInputArtifactUnavailable
	}
	reader, err := store.Open(ctx, row.ObjectKey)
	if err != nil {
		if ctx.Err() != nil {
			return provider.Input{}, ctx.Err()
		}
		return provider.Input{}, ErrInputArtifactUnavailable
	}
	mediaType := strings.TrimSpace(*row.MediaType)
	return provider.Input{
		Reader:    newBoundedInputReader(ctx, reader, *row.SizeBytes, row.ChecksumSha256),
		MediaType: mediaType,
		Filename:  inputFilename(row.ObjectKey, mediaType),
		SizeBytes: *row.SizeBytes,
	}, nil
}

// URL uses the same bound Artifact and checksum checks as byte-based adapters.
// It never signs an arbitrary object key or reuses a caller-supplied remote URL.
func (resolver *InputArtifactResolver) URL(ctx context.Context, snapshot provider.ExecutionSnapshot, reference media.ArtifactReference) (string, error) {
	if resolver == nil {
		return "", ErrInputArtifactUnavailable
	}
	input, err := resolver.Open(ctx, snapshot, reference)
	if err != nil {
		return "", err
	}
	_, readErr := io.Copy(io.Discard, input.Reader)
	closeErr := input.Reader.Close()
	if readErr != nil || closeErr != nil {
		return "", ErrInputArtifactIntegrity
	}
	id, err := databaseID(reference.ArtifactID, idPrefixArtifact)
	if err != nil {
		return "", ErrInputArtifactUnavailable
	}
	row, err := resolver.queries.ResolveProviderInputArtifact(ctx, postgresdb.ResolveProviderInputArtifactParams{TenantID: snapshot.TenantID, JobID: snapshot.JobID, ArtifactID: id})
	if err != nil {
		return "", ErrInputArtifactUnavailable
	}
	now := resolver.clock.Now().UTC()
	store, err := artifact.ResolveObjectStore(ctx, resolver.store, resolver.storeName, row.Store)
	if err != nil || validateProviderInputArtifactRowAt(row, snapshot, id, row.Store, resolver.maxBytes, now) != nil {
		return "", ErrInputArtifactUnavailable
	}
	signer := resolver.urlSigner
	if _, dynamic := resolver.store.(artifact.StoreResolver); dynamic {
		signer, _ = store.(artifact.URLSigner)
	}
	if signer == nil {
		return "", ErrInputArtifactUnavailable
	}
	ttl := time.Hour
	if row.ExpiresAt.Valid && row.ExpiresAt.Time.Sub(now) < ttl {
		ttl = row.ExpiresAt.Time.Sub(now)
	}
	if ttl < time.Second {
		return "", ErrInputArtifactUnavailable
	}
	result, err := signer.PresignGet(ctx, row.ObjectKey, ttl)
	if err != nil || result.Validate() != nil || !result.ExpiresAt.After(now) {
		return "", ErrInputArtifactUnavailable
	}
	return result.URL, nil
}

func validateProviderInputArtifactRowAt(
	row postgresdb.ResolveProviderInputArtifactRow,
	snapshot provider.ExecutionSnapshot,
	artifactID, storeName string,
	maxBytes int64,
	now time.Time,
) error {
	if row.ID != artifactID || row.TenantID != snapshot.TenantID || row.Kind != "INPUT" ||
		row.ContentStatus != string(artifact.ContentAvailable) || row.RetentionStatus != "RETAINED" ||
		row.Store != storeName || row.ObjectKey == "" || row.MediaType == nil || row.SizeBytes == nil {
		return ErrInputArtifactUnavailable
	}
	if err := artifact.ValidateObjectKey(row.ObjectKey); err != nil {
		return ErrInputArtifactUnavailable
	}
	if row.ExpiresAt.Valid && !row.ExpiresAt.Time.After(now) {
		return ErrInputArtifactUnavailable
	}
	if *row.SizeBytes < 1 || *row.SizeBytes > maxBytes || len(row.ChecksumSha256) != 32 {
		return ErrInputArtifactUnavailable
	}
	mediaType := strings.ToLower(strings.TrimSpace(*row.MediaType))
	if !strings.HasPrefix(mediaType, "image/") && mediaType != "application/pdf" && !strings.HasPrefix(mediaType, "video/") {
		return ErrInputArtifactUnavailable
	}
	return nil
}

func inputFilename(objectKey, mediaType string) string {
	base := objectKey[strings.LastIndex(objectKey, "/")+1:]
	if base == "" || strings.ContainsAny(base, "\\\x00\r\n") {
		base = "input"
	}
	extension := imageFilenameExtension(mediaType)
	if extension == "" {
		if path.Ext(base) != "" {
			return base
		}
		return base + ".bin"
	}
	if strings.EqualFold(path.Ext(base), extension) {
		return base
	}
	if currentExtension := path.Ext(base); currentExtension != "" && currentExtension != "." {
		base = strings.TrimSuffix(base, currentExtension)
	}
	return base + extension
}

func imageFilenameExtension(mediaType string) string {
	mediaType = strings.ToLower(strings.TrimSpace(strings.SplitN(mediaType, ";", 2)[0]))
	switch mediaType {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "image/avif":
		return ".avif"
	case "image/bmp":
		return ".bmp"
	case "image/tiff":
		return ".tif"
	case "image/heic":
		return ".heic"
	case "image/heif":
		return ".heif"
	case "image/svg+xml":
		return ".svg"
	case "application/pdf":
		return ".pdf"
	case "video/mp4":
		return ".mp4"
	case "video/webm":
		return ".webm"
	case "video/quicktime", "video/mov":
		return ".mov"
	case "video/mpeg", "video/mpg":
		return ".mpeg"
	case "video/3gpp":
		return ".3gp"
	case "video/x-flv":
		return ".flv"
	case "video/wmv", "video/x-ms-wmv":
		return ".wmv"
	case "video/avi", "video/x-msvideo":
		return ".avi"
	default:
		return ""
	}
}

type boundedInputReader struct {
	ctx           context.Context
	source        io.ReadCloser
	remaining     int64
	expectedHash  [sha256.Size]byte
	digest        hash.Hash
	finished      bool
	terminalError error
}

func newBoundedInputReader(ctx context.Context, source io.ReadCloser, size int64, checksum []byte) io.ReadCloser {
	var expected [sha256.Size]byte
	copy(expected[:], checksum)
	return &boundedInputReader{
		ctx: ctx, source: source, remaining: size, expectedHash: expected, digest: sha256.New(),
	}
}

func (reader *boundedInputReader) Read(buffer []byte) (int, error) {
	if reader == nil || reader.source == nil {
		return 0, ErrInputArtifactIntegrity
	}
	if reader.finished {
		if reader.terminalError != nil {
			return 0, reader.terminalError
		}
		return 0, io.EOF
	}
	if err := reader.ctx.Err(); err != nil {
		return 0, err
	}
	if len(buffer) == 0 {
		return 0, nil
	}
	if reader.remaining == 0 {
		// Probe one byte so an object that grew after verification cannot be
		// silently truncated and sent to the Provider.
		var probe [1]byte
		count, err := reader.source.Read(probe[:])
		if count > 0 {
			return 0, reader.finish(ErrInputArtifactIntegrity)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if verifyErr := reader.verifyDigest(); verifyErr != nil {
					return 0, reader.finish(verifyErr)
				}
				_ = reader.finish(nil)
				return 0, io.EOF
			}
			return 0, reader.finish(err)
		}
		return 0, nil
	}
	if int64(len(buffer)) > reader.remaining {
		buffer = buffer[:reader.remaining]
	}
	count, err := reader.source.Read(buffer)
	if count < 0 || count > len(buffer) || int64(count) > reader.remaining {
		return 0, reader.finish(ErrInputArtifactIntegrity)
	}
	if count > 0 {
		_, _ = reader.digest.Write(buffer[:count])
	}
	reader.remaining -= int64(count)
	if err != nil {
		if errors.Is(err, io.EOF) {
			if reader.remaining != 0 {
				return count, reader.finish(ErrInputArtifactIntegrity)
			}
			if verifyErr := reader.verifyDigest(); verifyErr != nil {
				return count, reader.finish(verifyErr)
			}
			_ = reader.finish(nil)
			return count, io.EOF
		}
		return count, reader.finish(err)
	}
	return count, nil
}

func (reader *boundedInputReader) verifyDigest() error {
	if reader.remaining != 0 || reader.digest == nil {
		return ErrInputArtifactIntegrity
	}
	var actual [sha256.Size]byte
	copy(actual[:], reader.digest.Sum(nil))
	if actual != reader.expectedHash {
		return ErrInputArtifactIntegrity
	}
	return nil
}

func (reader *boundedInputReader) finish(err error) error {
	reader.finished = true
	reader.terminalError = err
	return err
}

func (reader *boundedInputReader) Close() error {
	if reader == nil || reader.source == nil {
		return nil
	}
	err := reader.source.Close()
	reader.source = nil
	return err
}

var _ provider.InputResolver = (*InputArtifactResolver)(nil)
