package postgres

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactingress"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

const (
	ingressEventCreated   = "INGRESS_CREATED"
	ingressEventReceiving = "INGRESS_RECEIVING"
	ingressEventVerifying = "INGRESS_VERIFYING"
	ingressEventCompleted = "INGRESS_COMPLETED"
	ingressEventFailed    = "INGRESS_FAILED"
	ingressEventExpired   = "INGRESS_EXPIRED"
)

type ArtifactIngressRepositoryConfig struct {
	LockTimeout      time.Duration
	StatementTimeout time.Duration
}

type ArtifactIngressRepository struct {
	pool             *pgxpool.Pool
	queries          *postgresdb.Queries
	lockTimeout      time.Duration
	statementTimeout time.Duration
}

func NewArtifactIngressRepository(
	pool *pgxpool.Pool,
	config ArtifactIngressRepositoryConfig,
) (*ArtifactIngressRepository, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	if config.LockTimeout == 0 {
		config.LockTimeout = 2 * time.Second
	}
	if config.StatementTimeout == 0 {
		config.StatementTimeout = 5 * time.Second
	}
	if config.LockTimeout < 0 || config.StatementTimeout < 0 {
		return nil, fmt.Errorf("PostgreSQL Artifact Ingress timeouts cannot be negative")
	}
	if config.StatementTimeout > 0 && config.LockTimeout > config.StatementTimeout {
		return nil, fmt.Errorf("PostgreSQL Artifact Ingress lock timeout cannot exceed statement timeout")
	}
	return &ArtifactIngressRepository{
		pool:             pool,
		queries:          postgresdb.New(pool),
		lockTimeout:      config.LockTimeout,
		statementTimeout: config.StatementTimeout,
	}, nil
}

func (repository *ArtifactIngressRepository) CreateSession(
	ctx context.Context,
	request artifactingress.CreateRequest,
) (artifactingress.CreateResult, error) {
	if err := validateIngressCreateRequest(request); err != nil {
		return artifactingress.CreateResult{}, err
	}
	ids, err := encodeIngressIDs(request.Session, request.EventID)
	if err != nil {
		return artifactingress.CreateResult{}, err
	}
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return artifactingress.CreateResult{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	mediaType := request.Session.DeclaredMediaType
	if err := queries.InsertInputArtifact(ctx, postgresdb.InsertInputArtifactParams{
		ID: ids.artifactID, TenantID: ids.tenantID, Store: request.Session.Store,
		ObjectKey: request.Session.ObjectKey, MediaType: &mediaType,
		ExpiresAt: timestamptz(request.Session.ArtifactExpiresAt), CreatedAt: timestamptz(request.Session.CreatedAt),
		UpdatedAt: timestamptz(request.Session.UpdatedAt),
	}); err != nil {
		return artifactingress.CreateResult{}, translateIngressDatabaseError("reserve Input Artifact", err)
	}
	inserted, err := queries.InsertArtifactIngressSession(ctx, postgresdb.InsertArtifactIngressSessionParams{
		ID: ids.sessionID, TenantID: ids.tenantID, ClientKeyID: ids.clientKeyID, ArtifactID: ids.artifactID,
		IdempotencyScope: request.Session.IdempotencyScope, IdempotencyKey: request.Session.IdempotencyKey,
		FingerprintVersion: request.Session.FingerprintVersion, PayloadHash: request.Session.Fingerprint[:],
		Encoding: string(request.Session.Encoding), MediaKind: string(request.Session.MediaKind),
		DeclaredMediaType: request.Session.DeclaredMediaType, StagingObjectKey: request.Session.StagingObjectKey,
		MaxBytes: request.Session.MaxBytes, ExpiresAt: timestamptz(request.Session.ExpiresAt),
		CreatedAt: timestamptz(request.Session.CreatedAt), UpdatedAt: timestamptz(request.Session.UpdatedAt),
	})
	if err != nil {
		return artifactingress.CreateResult{}, translateIngressDatabaseError("create Artifact Ingress Session", err)
	}
	if inserted == 0 {
		if err := tx.Rollback(context.WithoutCancel(ctx)); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			return artifactingress.CreateResult{}, translateIngressDatabaseError("rollback replayed Artifact Ingress Session", err)
		}
		return repository.replaySession(ctx, request)
	}
	if inserted != 1 {
		return artifactingress.CreateResult{}, ingressStateConflict()
	}
	if err := insertIngressEvent(ctx, queries, ids, request.Session, request.EventID, ingressEventCreated,
		map[string]any{"status": request.Session.Status}); err != nil {
		return artifactingress.CreateResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return artifactingress.CreateResult{}, translateIngressDatabaseError("commit Artifact Ingress Session", err)
	}
	return artifactingress.CreateResult{Session: request.Session}, nil
}

func (repository *ArtifactIngressRepository) replaySession(
	ctx context.Context,
	request artifactingress.CreateRequest,
) (artifactingress.CreateResult, error) {
	tenantID, err := databaseID(request.Session.TenantID, idPrefixTenant)
	if err != nil {
		return artifactingress.CreateResult{}, err
	}
	clientKeyID, err := databaseID(request.Session.ClientKeyID, idPrefixClientKey)
	if err != nil {
		return artifactingress.CreateResult{}, err
	}
	row, err := repository.queries.GetArtifactIngressSessionByIdempotency(ctx,
		postgresdb.GetArtifactIngressSessionByIdempotencyParams{
			TenantID: tenantID, ClientKeyID: clientKeyID,
			IdempotencyScope: request.Session.IdempotencyScope, IdempotencyKey: request.Session.IdempotencyKey,
		})
	if err != nil {
		return artifactingress.CreateResult{}, translateIngressDatabaseError("load replayed Artifact Ingress Session", err)
	}
	session, err := decodeIngressRow(ingressRowFromIdempotency(row))
	if err != nil {
		return artifactingress.CreateResult{}, err
	}
	if session.FingerprintVersion != request.Session.FingerprintVersion ||
		!bytes.Equal(session.Fingerprint[:], request.Session.Fingerprint[:]) {
		return artifactingress.CreateResult{}, &artifactingress.Fault{
			Kind: artifactingress.FaultConflict, Code: "ingress_idempotency_conflict",
			Message: "Idempotency-Key was already used with a different Artifact Ingress request",
			Param:   "Idempotency-Key",
		}
	}
	return artifactingress.CreateResult{Session: session, Replayed: true}, nil
}

func (repository *ArtifactIngressRepository) GetSession(
	ctx context.Context,
	client intake.AuthenticatedClient,
	sessionID string,
) (artifactingress.Session, error) {
	tenantID, clientKeyID, rawSessionID, err := encodeIngressLookup(client, sessionID)
	if err != nil {
		return artifactingress.Session{}, err
	}
	row, err := repository.queries.GetArtifactIngressSession(ctx, postgresdb.GetArtifactIngressSessionParams{
		TenantID: tenantID, ClientKeyID: clientKeyID, SessionID: rawSessionID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return artifactingress.Session{}, artifactingress.ErrNotFound
	}
	if err != nil {
		return artifactingress.Session{}, translateIngressDatabaseError("load Artifact Ingress Session", err)
	}
	return decodeIngressRow(ingressRowFromGet(row))
}

func (repository *ArtifactIngressRepository) BeginTransfer(
	ctx context.Context,
	client intake.AuthenticatedClient,
	sessionID string,
	eventID string,
	now time.Time,
) (artifactingress.Session, error) {
	if now.IsZero() {
		return artifactingress.Session{}, fmt.Errorf("Artifact Ingress transfer time is required")
	}
	tenantID, clientKeyID, rawSessionID, err := encodeIngressLookup(client, sessionID)
	if err != nil {
		return artifactingress.Session{}, err
	}
	rawEventID, err := databaseID(eventID, idPrefixEvent)
	if err != nil {
		return artifactingress.Session{}, err
	}
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return artifactingress.Session{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	stored, ids, err := lockIngressSession(ctx, queries, tenantID, clientKeyID, rawSessionID)
	if err != nil {
		return artifactingress.Session{}, err
	}
	if stored.Status == artifactingress.StatusExpired {
		if err := tx.Commit(ctx); err != nil {
			return artifactingress.Session{}, translateIngressDatabaseError("commit expired Artifact Ingress read", err)
		}
		return artifactingress.Session{}, artifactingress.ErrExpired
	}
	if stored.Expired(now.UTC()) {
		updated, eventType, payload, expireErr := expireIngressLocked(ctx, queries, stored, ids, now.UTC())
		if expireErr != nil {
			return artifactingress.Session{}, expireErr
		}
		ids.eventID = rawEventID
		if err := insertIngressEvent(ctx, queries, ids, updated, eventID, eventType, payload); err != nil {
			return artifactingress.Session{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return artifactingress.Session{}, translateIngressDatabaseError("commit expired Artifact Ingress Session", err)
		}
		return artifactingress.Session{}, artifactingress.ErrExpired
	}
	switch stored.Status {
	case artifactingress.StatusCompleted, artifactingress.StatusReceiving, artifactingress.StatusVerifying:
		return commitIngressRead(ctx, tx, stored)
	case artifactingress.StatusFailed:
		return artifactingress.Session{}, &artifactingress.Fault{
			Kind: artifactingress.FaultConflict, Code: "ingress_session_failed",
			Message: "Artifact Ingress Session has already failed",
		}
	case artifactingress.StatusOpen:
	default:
		return artifactingress.Session{}, ingressStateConflict()
	}
	artifactRows, err := queries.StartInputArtifactTransfer(ctx, postgresdb.StartInputArtifactTransferParams{
		UpdatedAt: timestamptz(now), TenantID: ids.tenantID, ArtifactID: ids.artifactID,
		ExpectedVersion: int64(stored.ArtifactVersion),
	})
	if err != nil {
		return artifactingress.Session{}, translateIngressDatabaseError("start Input Artifact transfer", err)
	}
	sessionRows, err := queries.MarkArtifactIngressReceiving(ctx, postgresdb.MarkArtifactIngressReceivingParams{
		UpdatedAt: timestamptz(now), TenantID: ids.tenantID, SessionID: ids.sessionID,
		ExpectedVersion: int64(stored.Version),
	})
	if err != nil {
		return artifactingress.Session{}, translateIngressDatabaseError("start Artifact Ingress receive", err)
	}
	if artifactRows != 1 || sessionRows != 1 {
		return artifactingress.Session{}, ingressStateConflict()
	}
	stored.Status = artifactingress.StatusReceiving
	stored.ArtifactStatus = artifact.ContentTransferring
	stored.Version++
	stored.ArtifactVersion++
	stored.UpdatedAt = now.UTC()
	ids.eventID = rawEventID
	if err := insertIngressEvent(ctx, queries, ids, stored, eventID, ingressEventReceiving,
		map[string]any{"status": stored.Status}); err != nil {
		return artifactingress.Session{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return artifactingress.Session{}, translateIngressDatabaseError("commit Artifact Ingress receive", err)
	}
	return stored, nil
}

func (repository *ArtifactIngressRepository) MarkVerifying(
	ctx context.Context,
	request artifactingress.MarkVerifyingRequest,
) (artifactingress.Session, error) {
	if err := validateIngressTransition(request.TransitionRequest); err != nil {
		return artifactingress.Session{}, err
	}
	if err := request.Stored.Validate(); err != nil {
		return artifactingress.Session{}, fmt.Errorf("invalid staged Input Artifact: %w", err)
	}
	if request.Stored.Key != request.Session.StagingObjectKey || request.Stored.SizeBytes > request.Session.MaxBytes {
		return artifactingress.Session{}, fmt.Errorf("staged Input Artifact does not match its Ingress Session")
	}
	return repository.transition(ctx, request.TransitionRequest, func(
		queries *postgresdb.Queries,
		stored artifactingress.Session,
		ids ingressDatabaseIDs,
	) (artifactingress.Session, string, map[string]any, error) {
		if stored.Status == artifactingress.StatusVerifying || stored.Status == artifactingress.StatusCompleted {
			if stored.SizeBytes == request.Stored.SizeBytes && stored.ChecksumSHA256 == request.Stored.ChecksumSHA256 {
				return stored, "", nil, errIngressTransitionReplayed
			}
			return artifactingress.Session{}, "", nil, ingressStateConflict()
		}
		if !matchesIngressSnapshot(stored, request.Session) || stored.Status != artifactingress.StatusReceiving {
			return artifactingress.Session{}, "", nil, ingressStateConflict()
		}
		artifactRows, err := queries.MarkInputArtifactVerifying(ctx, postgresdb.MarkInputArtifactVerifyingParams{
			SizeBytes: &request.Stored.SizeBytes, ChecksumSha256: request.Stored.ChecksumSHA256[:],
			UpdatedAt: timestamptz(request.Now), TenantID: ids.tenantID, ArtifactID: ids.artifactID,
			ExpectedVersion: int64(stored.ArtifactVersion),
		})
		if err != nil {
			return artifactingress.Session{}, "", nil, translateIngressDatabaseError("mark Input Artifact verifying", err)
		}
		sessionRows, err := queries.MarkArtifactIngressVerifying(ctx, postgresdb.MarkArtifactIngressVerifyingParams{
			UpdatedAt: timestamptz(request.Now), TenantID: ids.tenantID, SessionID: ids.sessionID,
			ExpectedVersion: int64(stored.Version),
		})
		if err != nil {
			return artifactingress.Session{}, "", nil, translateIngressDatabaseError("mark Artifact Ingress verifying", err)
		}
		if artifactRows != 1 || sessionRows != 1 {
			return artifactingress.Session{}, "", nil, ingressStateConflict()
		}
		stored.Status = artifactingress.StatusVerifying
		stored.ArtifactStatus = artifact.ContentVerifying
		stored.SizeBytes = request.Stored.SizeBytes
		stored.ChecksumSHA256 = request.Stored.ChecksumSHA256
		stored.Version++
		stored.ArtifactVersion++
		stored.UpdatedAt = request.Now.UTC()
		return stored, ingressEventVerifying, map[string]any{
			"status": stored.Status, "size_bytes": stored.SizeBytes,
			"checksum_sha256": fmt.Sprintf("%x", stored.ChecksumSHA256),
		}, nil
	})
}

func (repository *ArtifactIngressRepository) MarkAvailable(
	ctx context.Context,
	request artifactingress.MarkAvailableRequest,
) (artifactingress.Session, error) {
	if err := validateIngressTransition(request.TransitionRequest); err != nil {
		return artifactingress.Session{}, err
	}
	if strings.HasPrefix(request.Metadata.MediaType, "image/") {
		if err := request.Metadata.Validate(request.Session.MediaKind); err != nil {
			return artifactingress.Session{}, fmt.Errorf("invalid verified Input Artifact metadata: %w", err)
		}
	} else if request.Metadata.MediaType == "" || request.Metadata.Width != 0 || request.Metadata.Height != 0 || request.Metadata.DurationMillis < 0 {
		return artifactingress.Session{}, fmt.Errorf("invalid verified multimodal Input Artifact metadata")
	}
	if request.Metadata.MediaType != request.Session.DeclaredMediaType ||
		request.Metadata.Width > math.MaxInt32 || request.Metadata.Height > math.MaxInt32 {
		return artifactingress.Session{}, fmt.Errorf("verified Input Artifact metadata does not match its Ingress Session")
	}
	return repository.transition(ctx, request.TransitionRequest, func(
		queries *postgresdb.Queries,
		stored artifactingress.Session,
		ids ingressDatabaseIDs,
	) (artifactingress.Session, string, map[string]any, error) {
		if stored.Status == artifactingress.StatusCompleted {
			if sameIngressMetadata(stored, request.Metadata) {
				return stored, "", nil, errIngressTransitionReplayed
			}
			return artifactingress.Session{}, "", nil, ingressStateConflict()
		}
		if !matchesIngressSnapshot(stored, request.Session) || stored.Status != artifactingress.StatusVerifying {
			return artifactingress.Session{}, "", nil, ingressStateConflict()
		}
		mediaType := request.Metadata.MediaType
		var widthPtr, heightPtr *int32
		if request.Metadata.Width > 0 && request.Metadata.Height > 0 {
			w, h := int32(request.Metadata.Width), int32(request.Metadata.Height)
			widthPtr, heightPtr = &w, &h
		}
		duration := request.Metadata.DurationMillis
		artifactRows, err := queries.MarkInputArtifactAvailable(ctx, postgresdb.MarkInputArtifactAvailableParams{
			MediaType: &mediaType, Width: widthPtr, Height: heightPtr, DurationMillis: &duration,
			UpdatedAt: timestamptz(request.Now), TenantID: ids.tenantID, ArtifactID: ids.artifactID,
			ExpectedVersion: int64(stored.ArtifactVersion),
		})
		if err != nil {
			return artifactingress.Session{}, "", nil, translateIngressDatabaseError("mark Input Artifact available", err)
		}
		sessionRows, err := queries.MarkArtifactIngressCompleted(ctx, postgresdb.MarkArtifactIngressCompletedParams{
			CompletedAt: timestamptz(request.Now), UpdatedAt: timestamptz(request.Now), TenantID: ids.tenantID,
			SessionID: ids.sessionID, ExpectedVersion: int64(stored.Version),
		})
		if err != nil {
			return artifactingress.Session{}, "", nil, translateIngressDatabaseError("complete Artifact Ingress Session", err)
		}
		if artifactRows != 1 || sessionRows != 1 {
			return artifactingress.Session{}, "", nil, ingressStateConflict()
		}
		stored.Status = artifactingress.StatusCompleted
		stored.ArtifactStatus = artifact.ContentAvailable
		stored.MediaType = request.Metadata.MediaType
		stored.Width = request.Metadata.Width
		stored.Height = request.Metadata.Height
		stored.DurationMillis = request.Metadata.DurationMillis
		stored.Version++
		stored.ArtifactVersion++
		stored.UpdatedAt = request.Now.UTC()
		stored.CompletedAt = request.Now.UTC()
		return stored, ingressEventCompleted, map[string]any{
			"status": stored.Status, "media_type": stored.MediaType,
			"width": stored.Width, "height": stored.Height,
		}, nil
	})
}

func (repository *ArtifactIngressRepository) MarkFailed(
	ctx context.Context,
	request artifactingress.MarkFailedRequest,
) (artifactingress.Session, error) {
	if err := validateIngressTransition(request.TransitionRequest); err != nil {
		return artifactingress.Session{}, err
	}
	if code := strings.TrimSpace(request.Code); code == "" || len(code) > 128 || code != request.Code {
		return artifactingress.Session{}, fmt.Errorf("Artifact Ingress failure code is invalid")
	}
	return repository.transition(ctx, request.TransitionRequest, func(
		queries *postgresdb.Queries,
		stored artifactingress.Session,
		ids ingressDatabaseIDs,
	) (artifactingress.Session, string, map[string]any, error) {
		if stored.Status == artifactingress.StatusFailed {
			if stored.ErrorCode == request.Code {
				return stored, "", nil, errIngressTransitionReplayed
			}
			return artifactingress.Session{}, "", nil, ingressStateConflict()
		}
		if !matchesIngressSnapshot(stored, request.Session) ||
			(stored.Status != artifactingress.StatusReceiving && stored.Status != artifactingress.StatusVerifying) {
			return artifactingress.Session{}, "", nil, ingressStateConflict()
		}
		artifactRows, err := queries.MarkInputArtifactFailed(ctx, postgresdb.MarkInputArtifactFailedParams{
			UpdatedAt: timestamptz(request.Now), TenantID: ids.tenantID, ArtifactID: ids.artifactID,
			ExpectedStatus: string(stored.ArtifactStatus), ExpectedVersion: int64(stored.ArtifactVersion),
		})
		if err != nil {
			return artifactingress.Session{}, "", nil, translateIngressDatabaseError("mark Input Artifact failed", err)
		}
		code := request.Code
		sessionRows, err := queries.MarkArtifactIngressFailed(ctx, postgresdb.MarkArtifactIngressFailedParams{
			ErrorCode: &code, UpdatedAt: timestamptz(request.Now), TenantID: ids.tenantID, SessionID: ids.sessionID,
			ExpectedStatus: string(stored.Status), ExpectedVersion: int64(stored.Version),
		})
		if err != nil {
			return artifactingress.Session{}, "", nil, translateIngressDatabaseError("fail Artifact Ingress Session", err)
		}
		if artifactRows != 1 || sessionRows != 1 {
			return artifactingress.Session{}, "", nil, ingressStateConflict()
		}
		stored.Status = artifactingress.StatusFailed
		stored.ArtifactStatus = artifact.ContentFailed
		stored.ErrorCode = request.Code
		stored.Version++
		stored.ArtifactVersion++
		stored.UpdatedAt = request.Now.UTC()
		return stored, ingressEventFailed, map[string]any{"status": stored.Status, "code": request.Code}, nil
	})
}

// MarkExpired durably transitions an active Ingress Session and its reserved
// Input Artifact to terminal failure after the transfer deadline. The caller
// must supply the previously observed Session snapshot; PostgreSQL row locks
// and versions make the transition safe under concurrent upload/completion.
func (repository *ArtifactIngressRepository) MarkExpired(
	ctx context.Context,
	request artifactingress.MarkExpiredRequest,
) (artifactingress.Session, error) {
	if err := validateIngressTransition(request.TransitionRequest); err != nil {
		return artifactingress.Session{}, err
	}
	return repository.transition(ctx, request.TransitionRequest, func(
		queries *postgresdb.Queries,
		stored artifactingress.Session,
		ids ingressDatabaseIDs,
	) (artifactingress.Session, string, map[string]any, error) {
		if stored.Status == artifactingress.StatusExpired || stored.Status == artifactingress.StatusCompleted || stored.Status == artifactingress.StatusFailed {
			return stored, "", nil, errIngressTransitionReplayed
		}
		if !matchesIngressSnapshot(stored, request.Session) || !stored.Expired(request.Now.UTC()) {
			return artifactingress.Session{}, "", nil, ingressStateConflict()
		}
		return expireIngressLocked(ctx, queries, stored, ids, request.Now.UTC())
	})
}

func expireIngressLocked(
	ctx context.Context,
	queries *postgresdb.Queries,
	stored artifactingress.Session,
	ids ingressDatabaseIDs,
	now time.Time,
) (artifactingress.Session, string, map[string]any, error) {
	code := "ingress_session_expired"
	artifactRows, err := queries.MarkInputArtifactExpired(ctx, postgresdb.MarkInputArtifactExpiredParams{
		UpdatedAt: timestamptz(now), TenantID: ids.tenantID, ArtifactID: ids.artifactID,
		ExpectedStatus: string(stored.ArtifactStatus), ExpectedVersion: int64(stored.ArtifactVersion),
	})
	if err != nil {
		return artifactingress.Session{}, "", nil, translateIngressDatabaseError("expire Input Artifact", err)
	}
	sessionRows, err := queries.MarkArtifactIngressExpired(ctx, postgresdb.MarkArtifactIngressExpiredParams{
		ErrorCode: &code, UpdatedAt: timestamptz(now), TenantID: ids.tenantID, SessionID: ids.sessionID,
		ExpectedStatus: string(stored.Status), ExpectedVersion: int64(stored.Version),
	})
	if err != nil {
		return artifactingress.Session{}, "", nil, translateIngressDatabaseError("expire Artifact Ingress Session", err)
	}
	if artifactRows != 1 || sessionRows != 1 {
		return artifactingress.Session{}, "", nil, ingressStateConflict()
	}
	stored.Status = artifactingress.StatusExpired
	stored.ArtifactStatus = artifact.ContentFailed
	stored.ErrorCode = code
	stored.Version++
	stored.ArtifactVersion++
	stored.UpdatedAt = now.UTC()
	return stored, ingressEventExpired, map[string]any{"status": stored.Status, "code": code}, nil
}

var errIngressTransitionReplayed = errors.New("Artifact Ingress transition was already committed")

type ingressTransition func(
	*postgresdb.Queries,
	artifactingress.Session,
	ingressDatabaseIDs,
) (artifactingress.Session, string, map[string]any, error)

func (repository *ArtifactIngressRepository) transition(
	ctx context.Context,
	request artifactingress.TransitionRequest,
	apply ingressTransition,
) (artifactingress.Session, error) {
	ids, err := encodeIngressIDs(request.Session, request.EventID)
	if err != nil {
		return artifactingress.Session{}, err
	}
	tx, queries, err := repository.begin(ctx)
	if err != nil {
		return artifactingress.Session{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	stored, lockedIDs, err := lockIngressSession(ctx, queries, ids.tenantID, ids.clientKeyID, ids.sessionID)
	if err != nil {
		return artifactingress.Session{}, err
	}
	if !sameIngressIdentity(stored, request.Session) {
		return artifactingress.Session{}, ingressStateConflict()
	}
	updated, eventType, payload, err := apply(queries, stored, lockedIDs)
	if errors.Is(err, errIngressTransitionReplayed) {
		return commitIngressRead(ctx, tx, updated)
	}
	if err != nil {
		return artifactingress.Session{}, err
	}
	if err := updated.Validate(); err != nil {
		return artifactingress.Session{}, fmt.Errorf("invalid transitioned Artifact Ingress Session: %w", err)
	}
	lockedIDs.eventID = ids.eventID
	if err := insertIngressEvent(ctx, queries, lockedIDs, updated, request.EventID, eventType, payload); err != nil {
		return artifactingress.Session{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return artifactingress.Session{}, translateIngressDatabaseError("commit Artifact Ingress transition", err)
	}
	return updated, nil
}

func (repository *ArtifactIngressRepository) begin(
	ctx context.Context,
) (pgx.Tx, *postgresdb.Queries, error) {
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadWrite})
	if err != nil {
		return nil, nil, translateIngressDatabaseError("begin Artifact Ingress transaction", err)
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true), set_config('statement_timeout', $2, true)`,
		postgresDuration(repository.lockTimeout), postgresDuration(repository.statementTimeout)); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return nil, nil, translateIngressDatabaseError("configure Artifact Ingress transaction", err)
	}
	return tx, repository.queries.WithTx(tx), nil
}

type ingressDatabaseIDs struct {
	tenantID, clientKeyID, sessionID, artifactID, eventID string
}

func encodeIngressIDs(session artifactingress.Session, eventID string) (ingressDatabaseIDs, error) {
	var ids ingressDatabaseIDs
	values := []struct {
		value, prefix string
		destination   *string
	}{
		{session.TenantID, idPrefixTenant, &ids.tenantID},
		{session.ClientKeyID, idPrefixClientKey, &ids.clientKeyID},
		{session.ID, idPrefixIngress, &ids.sessionID},
		{session.ArtifactID, idPrefixArtifact, &ids.artifactID},
		{eventID, idPrefixEvent, &ids.eventID},
	}
	for _, value := range values {
		decoded, err := databaseID(value.value, value.prefix)
		if err != nil {
			return ingressDatabaseIDs{}, err
		}
		*value.destination = decoded
	}
	return ids, nil
}

func encodeIngressLookup(client intake.AuthenticatedClient, sessionID string) (string, string, string, error) {
	tenantID, err := databaseID(client.TenantID, idPrefixTenant)
	if err != nil {
		return "", "", "", err
	}
	clientKeyID, err := databaseID(client.ClientKeyID, idPrefixClientKey)
	if err != nil {
		return "", "", "", err
	}
	rawSessionID, err := databaseID(sessionID, idPrefixIngress)
	if err != nil {
		return "", "", "", err
	}
	return tenantID, clientKeyID, rawSessionID, nil
}

func lockIngressSession(
	ctx context.Context,
	queries *postgresdb.Queries,
	tenantID, clientKeyID, sessionID string,
) (artifactingress.Session, ingressDatabaseIDs, error) {
	row, err := queries.LockArtifactIngressSession(ctx, postgresdb.LockArtifactIngressSessionParams{
		TenantID: tenantID, ClientKeyID: clientKeyID, SessionID: sessionID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return artifactingress.Session{}, ingressDatabaseIDs{}, artifactingress.ErrNotFound
	}
	if err != nil {
		return artifactingress.Session{}, ingressDatabaseIDs{}, translateIngressDatabaseError("lock Artifact Ingress Session", err)
	}
	session, err := decodeIngressRow(ingressRowFromLock(row))
	if err != nil {
		return artifactingress.Session{}, ingressDatabaseIDs{}, err
	}
	return session, ingressDatabaseIDs{
		tenantID: row.TenantID, clientKeyID: row.ClientKeyID, sessionID: row.ID, artifactID: row.ArtifactID,
	}, nil
}

func insertIngressEvent(
	ctx context.Context,
	queries *postgresdb.Queries,
	ids ingressDatabaseIDs,
	session artifactingress.Session,
	eventID, eventType string,
	payload any,
) error {
	if ids.eventID == "" {
		var err error
		ids.eventID, err = databaseID(eventID, idPrefixEvent)
		if err != nil {
			return err
		}
	}
	encodedPayload, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode Artifact Ingress event: %w", err)
	}
	if err := queries.InsertArtifactIngressEvent(ctx, postgresdb.InsertArtifactIngressEventParams{
		ID: ids.eventID, TenantID: ids.tenantID, SessionID: ids.sessionID, ArtifactID: ids.artifactID,
		SessionVersion: int64(session.Version), ArtifactVersion: int64(session.ArtifactVersion),
		Type: eventType, Payload: encodedPayload, OccurredAt: timestamptz(session.UpdatedAt),
	}); err != nil {
		return translateIngressDatabaseError("insert Artifact Ingress event", err)
	}
	return nil
}

func commitIngressRead(ctx context.Context, tx pgx.Tx, session artifactingress.Session) (artifactingress.Session, error) {
	if err := tx.Commit(ctx); err != nil {
		return artifactingress.Session{}, translateIngressDatabaseError("commit Artifact Ingress read", err)
	}
	return session, nil
}

func validateIngressCreateRequest(request artifactingress.CreateRequest) error {
	if err := request.Session.Validate(); err != nil {
		return fmt.Errorf("invalid Artifact Ingress Session creation: %w", err)
	}
	if request.Session.Status != artifactingress.StatusOpen || request.Session.ArtifactStatus != artifact.ContentReserved ||
		request.Session.Version != 1 || request.Session.ArtifactVersion != 1 || request.Now.IsZero() {
		return fmt.Errorf("new Artifact Ingress Session must be an open version-one reservation")
	}
	if _, err := databaseID(request.EventID, idPrefixEvent); err != nil {
		return err
	}
	return nil
}

func validateIngressTransition(request artifactingress.TransitionRequest) error {
	if err := request.Session.Validate(); err != nil {
		return fmt.Errorf("invalid Artifact Ingress transition Session: %w", err)
	}
	if request.Now.IsZero() || request.Now.Before(request.Session.CreatedAt) {
		return fmt.Errorf("Artifact Ingress transition time is invalid")
	}
	if _, err := databaseID(request.EventID, idPrefixEvent); err != nil {
		return err
	}
	return nil
}

func sameIngressIdentity(stored, expected artifactingress.Session) bool {
	return stored.ID == expected.ID && stored.TenantID == expected.TenantID &&
		stored.ClientKeyID == expected.ClientKeyID && stored.ArtifactID == expected.ArtifactID &&
		stored.IdempotencyScope == expected.IdempotencyScope && stored.IdempotencyKey == expected.IdempotencyKey &&
		stored.FingerprintVersion == expected.FingerprintVersion && stored.Fingerprint == expected.Fingerprint &&
		stored.Encoding == expected.Encoding && stored.MediaKind == expected.MediaKind &&
		stored.DeclaredMediaType == expected.DeclaredMediaType && stored.Store == expected.Store &&
		stored.StagingObjectKey == expected.StagingObjectKey && stored.ObjectKey == expected.ObjectKey &&
		stored.MaxBytes == expected.MaxBytes
}

func matchesIngressSnapshot(stored, expected artifactingress.Session) bool {
	return sameIngressIdentity(stored, expected) && stored.Status == expected.Status &&
		stored.ArtifactStatus == expected.ArtifactStatus && stored.Version == expected.Version &&
		stored.ArtifactVersion == expected.ArtifactVersion
}

func sameIngressMetadata(session artifactingress.Session, metadata artifact.VerifiedMetadata) bool {
	return session.MediaType == metadata.MediaType && session.Width == metadata.Width &&
		session.Height == metadata.Height && session.DurationMillis == metadata.DurationMillis
}

func ingressStateConflict() error {
	return artifactingress.ErrStateConflict
}

func translateIngressDatabaseError(operation string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return &artifactingress.Fault{
		Kind: artifactingress.FaultUnavailable, Code: "ingress_temporarily_unavailable",
		Message: "Artifact Ingress is temporarily unavailable", Cause: fmt.Errorf("%s: %w", operation, err),
	}
}

type ingressRow struct {
	id, tenantID, clientKeyID, artifactID                string
	idempotencyScope, idempotencyKey, fingerprintVersion string
	payloadHash                                          []byte
	status, encoding, mediaKind, declaredMediaType       string
	stagingObjectKey                                     string
	maxBytes, version                                    int64
	errorCode                                            *string
	expiresAt, completedAt, createdAt, updatedAt         pgtype.Timestamptz
	artifactStatus                                       string
	artifactVersion                                      int64
	store, objectKey                                     string
	mediaType                                            *string
	sizeBytes                                            *int64
	checksumSHA256                                       []byte
	width, height                                        *int32
	durationMillis                                       *int64
	artifactExpiresAt                                    pgtype.Timestamptz
}

func ingressRowFromGet(row postgresdb.GetArtifactIngressSessionRow) ingressRow {
	return newIngressRow(row.ID, row.TenantID, row.ClientKeyID, row.ArtifactID, row.IdempotencyScope,
		row.IdempotencyKey, row.FingerprintVersion, row.PayloadHash, row.Status, row.Encoding, row.MediaKind,
		row.DeclaredMediaType, row.StagingObjectKey, row.MaxBytes, row.Version, row.ErrorCode, row.ExpiresAt,
		row.CompletedAt, row.CreatedAt, row.UpdatedAt, row.ArtifactStatus, row.ArtifactVersion, row.Store,
		row.ObjectKey, row.MediaType, row.SizeBytes, row.ChecksumSha256, row.Width, row.Height,
		row.DurationMillis, row.ArtifactExpiresAt)
}

func ingressRowFromIdempotency(row postgresdb.GetArtifactIngressSessionByIdempotencyRow) ingressRow {
	return newIngressRow(row.ID, row.TenantID, row.ClientKeyID, row.ArtifactID, row.IdempotencyScope,
		row.IdempotencyKey, row.FingerprintVersion, row.PayloadHash, row.Status, row.Encoding, row.MediaKind,
		row.DeclaredMediaType, row.StagingObjectKey, row.MaxBytes, row.Version, row.ErrorCode, row.ExpiresAt,
		row.CompletedAt, row.CreatedAt, row.UpdatedAt, row.ArtifactStatus, row.ArtifactVersion, row.Store,
		row.ObjectKey, row.MediaType, row.SizeBytes, row.ChecksumSha256, row.Width, row.Height,
		row.DurationMillis, row.ArtifactExpiresAt)
}

func ingressRowFromLock(row postgresdb.LockArtifactIngressSessionRow) ingressRow {
	return newIngressRow(row.ID, row.TenantID, row.ClientKeyID, row.ArtifactID, row.IdempotencyScope,
		row.IdempotencyKey, row.FingerprintVersion, row.PayloadHash, row.Status, row.Encoding, row.MediaKind,
		row.DeclaredMediaType, row.StagingObjectKey, row.MaxBytes, row.Version, row.ErrorCode, row.ExpiresAt,
		row.CompletedAt, row.CreatedAt, row.UpdatedAt, row.ArtifactStatus, row.ArtifactVersion, row.Store,
		row.ObjectKey, row.MediaType, row.SizeBytes, row.ChecksumSha256, row.Width, row.Height,
		row.DurationMillis, row.ArtifactExpiresAt)
}

func newIngressRow(
	id, tenantID, clientKeyID, artifactID, idempotencyScope, idempotencyKey, fingerprintVersion string,
	payloadHash []byte, status, encoding, mediaKind, declaredMediaType, stagingObjectKey string,
	maxBytes, version int64, errorCode *string,
	expiresAt, completedAt, createdAt, updatedAt pgtype.Timestamptz,
	artifactStatus string, artifactVersion int64, store, objectKey string,
	mediaType *string, sizeBytes *int64, checksumSHA256 []byte, width, height *int32,
	durationMillis *int64, artifactExpiresAt pgtype.Timestamptz,
) ingressRow {
	return ingressRow{
		id: id, tenantID: tenantID, clientKeyID: clientKeyID, artifactID: artifactID,
		idempotencyScope: idempotencyScope, idempotencyKey: idempotencyKey,
		fingerprintVersion: fingerprintVersion, payloadHash: payloadHash, status: status, encoding: encoding,
		mediaKind: mediaKind, declaredMediaType: declaredMediaType, stagingObjectKey: stagingObjectKey,
		maxBytes: maxBytes, version: version, errorCode: errorCode, expiresAt: expiresAt,
		completedAt: completedAt, createdAt: createdAt, updatedAt: updatedAt,
		artifactStatus: artifactStatus, artifactVersion: artifactVersion, store: store, objectKey: objectKey,
		mediaType: mediaType, sizeBytes: sizeBytes, checksumSHA256: checksumSHA256, width: width,
		height: height, durationMillis: durationMillis, artifactExpiresAt: artifactExpiresAt,
	}
}

func decodeIngressRow(row ingressRow) (artifactingress.Session, error) {
	if len(row.payloadHash) != sha256.Size || (len(row.checksumSHA256) != 0 && len(row.checksumSHA256) != sha256.Size) ||
		row.version < 1 || row.artifactVersion < 1 || !row.expiresAt.Valid || !row.createdAt.Valid ||
		!row.updatedAt.Valid || !row.artifactExpiresAt.Valid {
		return artifactingress.Session{}, fmt.Errorf("stored Artifact Ingress Session scalar values are invalid")
	}
	sessionID, err := publicID(row.id, idPrefixIngress)
	if err != nil {
		return artifactingress.Session{}, err
	}
	tenantID, err := publicID(row.tenantID, idPrefixTenant)
	if err != nil {
		return artifactingress.Session{}, err
	}
	clientKeyID, err := publicID(row.clientKeyID, idPrefixClientKey)
	if err != nil {
		return artifactingress.Session{}, err
	}
	artifactID, err := publicID(row.artifactID, idPrefixArtifact)
	if err != nil {
		return artifactingress.Session{}, err
	}
	session := artifactingress.Session{
		ID: sessionID, TenantID: tenantID, ClientKeyID: clientKeyID, ArtifactID: artifactID,
		IdempotencyScope: row.idempotencyScope, IdempotencyKey: row.idempotencyKey,
		FingerprintVersion: row.fingerprintVersion, Status: artifactingress.Status(row.status),
		Encoding: artifactingress.Encoding(row.encoding), MediaKind: media.Kind(row.mediaKind),
		DeclaredMediaType: row.declaredMediaType, Store: row.store, StagingObjectKey: row.stagingObjectKey,
		ObjectKey: row.objectKey, MaxBytes: row.maxBytes, ArtifactStatus: artifact.ContentStatus(row.artifactStatus),
		Version: uint64(row.version), ArtifactVersion: uint64(row.artifactVersion),
		SizeBytes: int64Value(row.sizeBytes), MediaType: stringValue(row.mediaType), Width: int32Value(row.width),
		Height: int32Value(row.height), DurationMillis: int64Value(row.durationMillis),
		ErrorCode: stringValue(row.errorCode), ExpiresAt: row.expiresAt.Time.UTC(),
		ArtifactExpiresAt: row.artifactExpiresAt.Time.UTC(), CreatedAt: row.createdAt.Time.UTC(),
		UpdatedAt: row.updatedAt.Time.UTC(), CompletedAt: timeValue(row.completedAt),
	}
	copy(session.Fingerprint[:], row.payloadHash)
	copy(session.ChecksumSHA256[:], row.checksumSHA256)
	if err := session.Validate(); err != nil {
		return artifactingress.Session{}, fmt.Errorf("stored Artifact Ingress Session is invalid: %w", err)
	}
	return session, nil
}

var _ artifactingress.Repository = (*ArtifactIngressRepository)(nil)
