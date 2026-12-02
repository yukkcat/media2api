package postgres

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/inputprep"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

type IntakeRepositoryConfig struct {
	LockTimeout               time.Duration
	StatementTimeout          time.Duration
	InputPreparationStoreName string
	InputPreparationRetention time.Duration
}

type IntakeRepository struct {
	pool                      *pgxpool.Pool
	queries                   *postgresdb.Queries
	lockTimeout               time.Duration
	statementTimeout          time.Duration
	inputPreparationStoreName string
	inputPreparationRetention time.Duration
}

func NewIntakeRepository(pool *pgxpool.Pool, config IntakeRepositoryConfig) (*IntakeRepository, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	if config.LockTimeout == 0 {
		config.LockTimeout = 2 * time.Second
	}
	if config.StatementTimeout == 0 {
		config.StatementTimeout = 5 * time.Second
	}
	if config.InputPreparationStoreName == "" {
		config.InputPreparationStoreName = "local"
	}
	if config.InputPreparationRetention == 0 {
		config.InputPreparationRetention = 24 * time.Hour
	}
	if config.LockTimeout < 0 || config.StatementTimeout < 0 {
		return nil, fmt.Errorf("PostgreSQL Intake timeouts cannot be negative")
	}
	if config.InputPreparationRetention < time.Minute {
		return nil, fmt.Errorf("PostgreSQL Input preparation retention must be at least one minute")
	}
	if config.StatementTimeout > 0 && config.LockTimeout > config.StatementTimeout {
		return nil, fmt.Errorf("PostgreSQL lock timeout cannot exceed statement timeout")
	}
	return &IntakeRepository{
		pool:                      pool,
		queries:                   postgresdb.New(pool),
		lockTimeout:               config.LockTimeout,
		statementTimeout:          config.StatementTimeout,
		inputPreparationStoreName: config.InputPreparationStoreName,
		inputPreparationRetention: config.InputPreparationRetention,
	}, nil
}

func (r *IntakeRepository) ResolveModelRevision(ctx context.Context, client intake.AuthenticatedClient, publicModelID string) (intake.ModelRevision, error) {
	tenantID, clientKeyID, err := encodeClient(client)
	if err != nil {
		return intake.ModelRevision{}, err
	}
	row, err := r.queries.ResolveActiveModelRevision(ctx, postgresdb.ResolveActiveModelRevisionParams{
		TenantID:    tenantID,
		PublicID:    publicModelID,
		ClientKeyID: clientKeyID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return intake.ModelRevision{}, publicModelUnavailable()
	}
	if err != nil {
		return intake.ModelRevision{}, translateDatabaseError("resolve Model Revision", err)
	}
	capabilities, err := decodeCapabilities(row.Capabilities)
	if err != nil {
		return intake.ModelRevision{}, err
	}
	revisionID, err := publicID(row.ID, idPrefixModelRevision)
	if err != nil {
		return intake.ModelRevision{}, err
	}
	return intake.ModelRevision{
		ID:                  revisionID,
		TenantID:            client.TenantID,
		PublicModelID:       row.PublicID,
		SchedulingDomainID:  row.SchedulingDomainID,
		Capabilities:        capabilities,
		PartialOutputPolicy: media.PartialOutputPolicy(row.PartialOutputPolicy),
	}, nil
}

func (r *IntakeRepository) ResolveInputArtifacts(ctx context.Context, client intake.AuthenticatedClient, inputs []media.ArtifactReference, mask *media.ArtifactReference) (intake.InputResolution, error) {
	tenantID, _, err := encodeClient(client)
	if err != nil {
		return intake.InputResolution{}, err
	}
	artifactIDs, err := encodeArtifactReferences(inputs, mask)
	if err != nil {
		return intake.InputResolution{}, err
	}
	if len(artifactIDs) == 0 {
		return intake.InputResolution{}, nil
	}
	rows, err := r.queries.ResolveInputArtifacts(ctx, postgresdb.ResolveInputArtifactsParams{
		TenantID:    tenantID,
		ArtifactIds: artifactIDs,
	})
	if err != nil {
		return intake.InputResolution{}, translateDatabaseError("resolve Input Artifacts", err)
	}
	states := make([]artifactState, 0, len(rows))
	for _, row := range rows {
		states = append(states, artifactState{ID: row.ID, Content: row.ContentStatus, Retention: row.RetentionStatus, MediaType: row.MediaType})
	}
	return resolveArtifactStates(artifactIDs, states)
}

func (r *IntakeRepository) CommitAcceptance(ctx context.Context, acceptance intake.Acceptance) (intake.CommitResult, error) {
	if err := acceptance.Validate(); err != nil {
		return intake.CommitResult{}, fmt.Errorf("invalid Intake acceptance: %w", err)
	}
	encoded, err := encodeAcceptance(acceptance)
	if err != nil {
		return intake.CommitResult{}, fmt.Errorf("encode Intake acceptance: %w", err)
	}

	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadWrite})
	if err != nil {
		return intake.CommitResult{}, translateDatabaseError("begin Intake transaction", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := r.setTransactionTimeouts(ctx, tx); err != nil {
		return intake.CommitResult{}, translateDatabaseError("configure Intake transaction", err)
	}
	queries := r.queries.WithTx(tx)

	if err := authorizeIntakeProtocol(ctx, queries, encoded.tenantID, encoded.clientKeyID, acceptance.Job.ClientProtocol); err != nil {
		return intake.CommitResult{}, err
	}

	model, err := queries.LockAcceptedModelRevision(ctx, postgresdb.LockAcceptedModelRevisionParams{
		TenantID:        encoded.tenantID,
		PublicID:        acceptance.Job.CanonicalRequest.PublicModelID,
		ModelRevisionID: encoded.modelRevisionID,
		ClientKeyID:     encoded.clientKeyID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return intake.CommitResult{}, publicModelUnavailable()
	}
	if err != nil {
		return intake.CommitResult{}, translateDatabaseError("lock Model Revision", err)
	}
	if err := verifyFrozenModel(acceptance, model); err != nil {
		return intake.CommitResult{}, err
	}

	if artifactIDs := uniqueExistingLinkArtifactIDs(encoded.inputLinks, encoded.inputPreparations); len(artifactIDs) != 0 {
		rows, err := queries.LockInputArtifacts(ctx, postgresdb.LockInputArtifactsParams{
			TenantID:    encoded.tenantID,
			ArtifactIds: artifactIDs,
		})
		if err != nil {
			return intake.CommitResult{}, translateDatabaseError("lock Input Artifacts", err)
		}
		states := make([]artifactState, 0, len(rows))
		for _, row := range rows {
			states = append(states, artifactState{ID: row.ID, Content: row.ContentStatus, Retention: row.RetentionStatus})
		}
		resolution, err := resolveArtifactStates(artifactIDs, states)
		if err != nil {
			return intake.CommitResult{}, err
		}
		wantPreparing := resolution.PreparationNeeded || len(encoded.inputPreparations) != 0
		if wantPreparing != (acceptance.Job.Status == job.StatusPreparingInputs) {
			return intake.CommitResult{}, intake.NewFault(
				intake.FaultUnprocessable,
				"input_artifact_state_changed",
				"Input Artifact readiness changed before Job acceptance",
				"input.artifacts",
			)
		}
	} else if len(encoded.inputPreparations) == 0 && acceptance.Job.Status == job.StatusPreparingInputs {
		return intake.CommitResult{}, intake.NewFault(
			intake.FaultUnprocessable,
			"input_artifact_state_changed",
			"Input Artifact readiness changed before Job acceptance",
			"input.artifacts",
		)
	}

	if err := r.insertAcceptance(ctx, queries, acceptance, encoded, model.PublicModelID); err != nil {
		return intake.CommitResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return intake.CommitResult{}, translateDatabaseError("commit Intake transaction", err)
	}
	return intake.CommitResult{Job: acceptance.Job}, nil
}

func authorizeIntakeProtocol(ctx context.Context, queries *postgresdb.Queries, tenantID, clientKeyID string, identity intake.ClientProtocolIdentity) error {
	row, err := queries.LockClientKey(ctx, postgresdb.LockClientKeyParams{TenantID: tenantID, ClientKeyID: clientKeyID})
	if errors.Is(err, pgx.ErrNoRows) {
		return intake.NewFault(intake.FaultUnauthorized, "invalid_client_key", "Client Key is invalid or disabled", "")
	}
	if err != nil {
		return translateDatabaseError("lock Client Key", err)
	}
	if !(intake.AuthenticatedClient{ProtocolMode: row.ProtocolMode, AllowedProtocols: row.AllowedProtocols}).ProtocolIdentityAllowed(identity) {
		return intake.NewFault(intake.FaultUnauthorized, "client_protocol_forbidden", "This Client Key does not allow the requested protocol", "")
	}
	return nil
}

func (r *IntakeRepository) insertAcceptance(ctx context.Context, queries *postgresdb.Queries, acceptance intake.Acceptance, encoded encodedAcceptance, publicModelID string) error {
	createdAt := timestamptz(acceptance.Job.CreatedAt)
	clientProtocol, clientAdapterRevision, clientTemplateRevision, err := encodeClientProtocolIdentity(acceptance.Job.ClientProtocol)
	if err != nil {
		return err
	}
	if err := queries.InsertJob(ctx, postgresdb.InsertJobParams{
		ID:                     encoded.jobID,
		TenantID:               encoded.tenantID,
		ClientKeyID:            encoded.clientKeyID,
		ClientProtocol:         clientProtocol,
		ClientAdapterRevision:  clientAdapterRevision,
		ClientTemplateRevision: clientTemplateRevision,

		PublicModelID:      publicModelID,
		ModelRevisionID:    encoded.modelRevisionID,
		SchedulingDomainID: acceptance.Job.SchedulingDomainID,
		RequestID:          encoded.requestID,
		CanonicalRequest:   encoded.request,
		Delivery:           string(acceptance.Job.Delivery),
		Webhook:            encoded.webhook,
		Metadata:           encoded.metadata,
		Status:             string(acceptance.Job.Status),
		Version:            int64(acceptance.Job.Version),

		PartialOutputPolicy: string(acceptance.Job.PartialOutputPolicy),
		ExpectedOutputs:     int32(acceptance.Job.CanonicalRequest.Output.Count),

		NextActionAt: timestamptz(acceptance.Outbox.AvailableAt),
		CreatedAt:    createdAt,
		UpdatedAt:    timestamptz(acceptance.Job.UpdatedAt),
	}); err != nil {
		return translateDatabaseError("insert Job", err)
	}
	for _, preparation := range encoded.inputPreparations {
		artifactExpiresAt := acceptance.Job.CreatedAt.Add(r.inputPreparationRetention)
		var mediaType *string
		if preparation.declaredMediaType != "" {
			value := preparation.declaredMediaType
			mediaType = &value
		}
		jobID := encoded.jobID
		if err := queries.InsertPreparedInputArtifact(ctx, postgresdb.InsertPreparedInputArtifactParams{
			ID:        preparation.artifactID,
			TenantID:  encoded.tenantID,
			JobID:     &jobID,
			Store:     r.inputPreparationStoreName,
			ObjectKey: inputprep.DestinationKey(encoded.tenantID, preparation.artifactID),
			MediaType: mediaType,
			ExpiresAt: timestamptz(artifactExpiresAt),
			CreatedAt: createdAt,
			UpdatedAt: createdAt,
		}); err != nil {
			return translateDatabaseError("insert prepared Input Artifact", err)
		}
		if err := queries.InsertInputArtifactPreparation(ctx, postgresdb.InsertInputArtifactPreparationParams{
			TenantID:          encoded.tenantID,
			JobID:             encoded.jobID,
			ArtifactID:        preparation.artifactID,
			Role:              preparation.role,
			Position:          preparation.position,
			SourceUrl:         preparation.sourceURL,
			DeclaredMediaType: preparation.declaredMediaType,
			NextAttemptAt:     createdAt,
			CreatedAt:         createdAt,
			UpdatedAt:         createdAt,
		}); err != nil {
			return translateDatabaseError("insert Input Artifact preparation", err)
		}
	}
	for _, link := range encoded.inputLinks {
		if err := queries.InsertJobInputArtifact(ctx, postgresdb.InsertJobInputArtifactParams{
			TenantID:   encoded.tenantID,
			JobID:      encoded.jobID,
			ArtifactID: link.artifactID,
			Role:       link.role,
			Position:   link.position,
			CreatedAt:  createdAt,
		}); err != nil {
			return translateDatabaseError("link Input Artifact", err)
		}
	}
	if err := queries.InsertJobEvent(ctx, postgresdb.InsertJobEventParams{
		ID:         encoded.eventID,
		TenantID:   encoded.tenantID,
		JobID:      encoded.jobID,
		JobVersion: int64(acceptance.Event.JobVersion),
		Type:       acceptance.Event.Type,
		OccurredAt: timestamptz(acceptance.Event.OccurredAt),
	}); err != nil {
		return translateDatabaseError("insert Job event", err)
	}
	if err := queries.InsertOutboxEvent(ctx, postgresdb.InsertOutboxEventParams{
		ID:                 encoded.outboxID,
		TenantID:           encoded.tenantID,
		AggregateID:        encoded.jobID,
		AggregateVersion:   int64(acceptance.Outbox.JobVersion),
		SchedulingDomainID: acceptance.Outbox.SchedulingDomainID,
		Action:             string(acceptance.Outbox.Action),
		Payload:            encoded.outboxPayload,
		AvailableAt:        timestamptz(acceptance.Outbox.AvailableAt),
		NextAttemptAt:      timestamptz(acceptance.Outbox.AvailableAt),
		CreatedAt:          createdAt,
		UpdatedAt:          createdAt,
	}); err != nil {
		return translateDatabaseError("insert Outbox event", err)
	}
	return nil
}

func (r *IntakeRepository) setTransactionTimeouts(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true), set_config('statement_timeout', $2, true)`,
		postgresDuration(r.lockTimeout), postgresDuration(r.statementTimeout))
	return err
}

func postgresDuration(duration time.Duration) string {
	if duration <= 0 {
		return "0"
	}
	return strconv.FormatInt(duration.Milliseconds(), 10) + "ms"
}

func encodeClient(client intake.AuthenticatedClient) (tenantID, clientKeyID string, err error) {
	tenantID, err = databaseID(client.TenantID, idPrefixTenant)
	if err != nil {
		return "", "", err
	}
	clientKeyID, err = databaseID(client.ClientKeyID, idPrefixClientKey)
	return tenantID, clientKeyID, err
}

func encodeArtifactReferences(inputs []media.ArtifactReference, mask *media.ArtifactReference) ([]string, error) {
	seen := make(map[string]struct{}, len(inputs)+1)
	ids := make([]string, 0, len(inputs)+1)
	add := func(reference media.ArtifactReference) error {
		raw, err := databaseID(reference.ArtifactID, idPrefixArtifact)
		if err != nil {
			return intake.NewFault(intake.FaultUnprocessable, "input_artifact_unavailable", "Input Artifact is absent or not visible to this Client Key", "input.artifacts")
		}
		if _, exists := seen[raw]; !exists {
			seen[raw] = struct{}{}
			ids = append(ids, raw)
		}
		return nil
	}
	for _, input := range inputs {
		if err := add(input); err != nil {
			return nil, err
		}
	}
	if mask != nil {
		if err := add(*mask); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

func uniqueExistingLinkArtifactIDs(links []inputLink, preparations []encodedInputPreparation) []string {
	prepared := make(map[string]struct{}, len(preparations))
	for _, preparation := range preparations {
		prepared[preparation.artifactID] = struct{}{}
	}
	seen := make(map[string]struct{}, len(links))
	ids := make([]string, 0, len(links))
	for _, link := range links {
		if _, isPrepared := prepared[link.artifactID]; isPrepared {
			continue
		}
		if _, exists := seen[link.artifactID]; exists {
			continue
		}
		seen[link.artifactID] = struct{}{}
		ids = append(ids, link.artifactID)
	}
	return ids
}

type artifactState struct {
	ID        string
	Content   string
	Retention string
	MediaType string
}

func resolveArtifactStates(expected []string, states []artifactState) (intake.InputResolution, error) {
	found := make(map[string]artifactState, len(states))
	for _, state := range states {
		found[state.ID] = state
	}
	resolution := intake.InputResolution{}
	for _, id := range expected {
		state, exists := found[id]
		if !exists || state.Retention != "RETAINED" {
			return intake.InputResolution{}, inputArtifactUnavailable()
		}
		switch state.Content {
		case "AVAILABLE":
		case "RESERVED", "TRANSFERRING", "VERIFYING":
			resolution.PreparationNeeded = true
		case "FAILED", "QUARANTINED":
			return intake.InputResolution{}, inputArtifactUnavailable()
		default:
			return intake.InputResolution{}, fmt.Errorf("Artifact %q has unknown content status %q", id, state.Content)
		}
		resolution.Artifacts = append(resolution.Artifacts, intake.ResolvedInputArtifact{ArtifactID: id, MediaType: state.MediaType})
	}
	return resolution, nil
}

func verifyFrozenModel(acceptance intake.Acceptance, model postgresdb.LockAcceptedModelRevisionRow) error {
	if model.PublicID != acceptance.Job.CanonicalRequest.PublicModelID ||
		model.SchedulingDomainID != acceptance.Job.SchedulingDomainID ||
		media.PartialOutputPolicy(model.PartialOutputPolicy) != acceptance.Job.PartialOutputPolicy {
		return fmt.Errorf("Model Revision changed before acceptance")
	}
	return nil
}

func publicModelUnavailable() error {
	return intake.NewFault(intake.FaultUnprocessable, "public_model_unavailable", "Public Model is unavailable or this Client Key is not authorized to use it", "model")
}

func inputArtifactUnavailable() error {
	return intake.NewFault(intake.FaultUnprocessable, "input_artifact_unavailable", "Input Artifact is absent or not visible to this Client Key", "input.artifacts")
}

func translateDatabaseError(operation string, err error) error {
	if err == nil {
		return nil
	}
	var postgresError *pgconn.PgError
	if errors.As(err, &postgresError) {
		switch postgresError.Code {
		case "40001", "40P01", "53300", "55P03", "57014", "57P03":
			fault := intake.NewFault(intake.FaultUnavailable, "intake_temporarily_unavailable", "Job intake is temporarily unavailable", "")
			fault.RetryAfter = time.Second
			fault.Cause = err
			return fault
		}
	}
	return fmt.Errorf("%s: %w", operation, err)
}

var _ intake.Repository = (*IntakeRepository)(nil)
