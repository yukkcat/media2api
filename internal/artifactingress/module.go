package artifactingress

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/inputsource"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
)

const FingerprintVersion = "artifact-ingress-v1"

var (
	idempotencyKeyPattern   = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)
	idempotencyScopePattern = regexp.MustCompile(`^/[A-Za-z0-9._~:/#-]+$`)
)

type Config struct {
	StoreName          string
	RawMaxBytes        int64
	Base64MaxBytes     int64
	SessionTTL         time.Duration
	ArtifactRetention  time.Duration
	PersistenceTimeout time.Duration
}

type Module struct {
	repository Repository
	store      artifact.StagingStore
	validator  artifact.Validator
	ids        idgen.Generator
	clock      clock.Clock
	config     Config
}

func NewModule(
	repository Repository,
	store artifact.StagingStore,
	validator artifact.Validator,
	ids idgen.Generator,
	source clock.Clock,
	config Config,
) (*Module, error) {
	if repository == nil || store == nil || validator == nil || ids == nil || source == nil {
		return nil, fmt.Errorf("Artifact Ingress Repository, Staging Store, Validator, ID generator, and clock are required")
	}
	if strings.TrimSpace(config.StoreName) == "" || config.RawMaxBytes < 1 || config.Base64MaxBytes < 1 ||
		config.Base64MaxBytes > config.RawMaxBytes || config.SessionTTL < time.Second ||
		config.ArtifactRetention < config.SessionTTL || config.PersistenceTimeout < time.Millisecond {
		return nil, fmt.Errorf("Artifact Ingress configuration is invalid")
	}
	return &Module{repository: repository, store: store, validator: validator, ids: ids, clock: source, config: config}, nil
}

func (module *Module) CreateSession(
	ctx context.Context,
	client intake.AuthenticatedClient,
	command CreateCommand,
) (CreateResult, error) {
	if err := ctx.Err(); err != nil {
		return CreateResult{}, err
	}
	if err := client.Validate(); err != nil {
		return CreateResult{}, &Fault{Kind: FaultBadRequest, Code: "invalid_client_key", Message: "Client Key is invalid", Cause: err}
	}
	if err := validateScope(command.IdempotencyScope); err != nil {
		return CreateResult{}, &Fault{Kind: FaultBadRequest, Code: "invalid_idempotency_scope", Message: err.Error(), Param: "scope", Cause: err}
	}
	// Public HTTP creation leaves the key empty and receives a fresh internal
	// identity. Internal materialization passes a stable service-generated key
	// so an interrupted input upload can be resumed without duplicating it.
	if strings.TrimSpace(command.IdempotencyKey) == "" {
		internalKey, err := module.ids.New("ing")
		if err != nil {
			return CreateResult{}, fmt.Errorf("generate Artifact Ingress identity: %w", err)
		}
		command.IdempotencyKey = strings.Replace(internalKey, "_", "-", 1)
	} else if err := validateKey(command.IdempotencyKey); err != nil {
		return CreateResult{}, &Fault{Kind: FaultBadRequest, Code: "invalid_idempotency_key", Message: err.Error(), Param: "Idempotency-Key", Cause: err}
	}
	if command.MediaKind != media.KindImage {
		return CreateResult{}, &Fault{Kind: FaultUnprocessable, Code: "unsupported_media_kind", Message: "Only image Input Artifact ingress is enabled", Param: "media_kind"}
	}
	if !command.Encoding.Valid() {
		return CreateResult{}, &Fault{Kind: FaultBadRequest, Code: "invalid_ingress_encoding", Message: "Ingress encoding must be raw or base64", Param: "encoding"}
	}
	var mediaType string
	var err error
	if command.AllowMultimodal {
		mediaType, err = inputsource.CanonicalMultimodalInputMediaType(command.MediaType)
	} else {
		mediaType, err = artifact.CanonicalImageMediaType(command.MediaType)
	}
	if err != nil {
		return CreateResult{}, &Fault{Kind: FaultUnprocessable, Code: "unsupported_media_type", Message: "Input media type is unsupported", Param: "media_type", Cause: err}
	}
	command.MediaType = mediaType
	fingerprint, err := fingerprint(command)
	if err != nil {
		return CreateResult{}, err
	}
	identities, err := module.newIdentities()
	if err != nil {
		return CreateResult{}, err
	}
	now := module.clock.Now().UTC()
	maxBytes := module.config.RawMaxBytes
	if command.Encoding == EncodingBase64 {
		maxBytes = module.config.Base64MaxBytes
	}
	session := Session{
		ID: identities.session, TenantID: client.TenantID, ClientKeyID: client.ClientKeyID,
		ArtifactID: identities.artifact, IdempotencyScope: command.IdempotencyScope,
		IdempotencyKey: command.IdempotencyKey, Fingerprint: fingerprint,
		FingerprintVersion: FingerprintVersion, Status: StatusOpen, Encoding: command.Encoding,
		MediaKind: command.MediaKind, DeclaredMediaType: mediaType, Store: module.config.StoreName,
		StagingObjectKey: fmt.Sprintf("tenants/%s/input-staging/%s", client.TenantID, identities.session),
		ObjectKey:        fmt.Sprintf("tenants/%s/inputs/%s/content", client.TenantID, identities.artifact),
		MaxBytes:         maxBytes, ArtifactStatus: artifact.ContentReserved, Version: 1, ArtifactVersion: 1,
		ExpiresAt: now.Add(module.config.SessionTTL), ArtifactExpiresAt: now.Add(module.config.ArtifactRetention),
		CreatedAt: now, UpdatedAt: now,
	}
	if err := session.Validate(); err != nil {
		return CreateResult{}, fmt.Errorf("build Artifact Ingress Session: %w", err)
	}
	request := CreateRequest{Session: session, EventID: identities.event, Now: now}
	result, err := module.repository.CreateSession(ctx, request)
	if err != nil {
		return CreateResult{}, err
	}
	if err := result.Session.Validate(); err != nil {
		return CreateResult{}, fmt.Errorf("Artifact Ingress Repository returned an invalid Session: %w", err)
	}
	return result, nil
}

func (module *Module) GetSession(ctx context.Context, client intake.AuthenticatedClient, sessionID string) (Session, error) {
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	session, err := module.repository.GetSession(ctx, client, sessionID)
	if err != nil {
		return Session{}, err
	}
	if session.Expired(module.clock.Now().UTC()) {
		return Session{}, module.persistExpiration(ctx, client, session)
	}
	if session.Status == StatusExpired {
		return Session{}, ErrExpired
	}
	return session, nil
}

func (module *Module) Upload(
	ctx context.Context,
	client intake.AuthenticatedClient,
	command UploadCommand,
) (Session, error) {
	if command.SessionID == "" || command.Body == nil {
		return Session{}, &Fault{Kind: FaultBadRequest, Code: "invalid_upload", Message: "Ingress Session ID and request body are required"}
	}
	eventID, err := module.ids.New("evt")
	if err != nil {
		return Session{}, fmt.Errorf("generate Artifact Ingress event identity: %w", err)
	}
	session, err := module.repository.BeginTransfer(ctx, client, command.SessionID, eventID, module.clock.Now().UTC())
	if err != nil {
		return Session{}, err
	}
	if session.Status == StatusCompleted {
		return module.verifyReceivedReplay(ctx, session, command.Body)
	}
	if session.Expired(module.clock.Now().UTC()) {
		return Session{}, module.persistExpiration(ctx, client, session)
	}
	if session.Status == StatusVerifying {
		// These bytes were received by an earlier caller. Verify this caller's
		// body too before resuming publication; otherwise a changed upload can
		// silently reuse the original input while its commit is in progress.
		if _, err := module.verifyReceivedReplay(ctx, session, command.Body); err != nil {
			return Session{}, err
		}
	}
	if session.Status == StatusReceiving {
		session, err = module.receive(ctx, client, session, command.Body)
		if err != nil {
			return Session{}, err
		}
		if session.Status == StatusCompleted {
			// A concurrent caller won publication after this body was staged.
			// receive has matched its size and checksum to the durable result;
			// the body is consumed and must not be read or published again.
			return session, nil
		}
	}
	if session.Status != StatusVerifying {
		return Session{}, fmt.Errorf("Artifact Ingress Session cannot upload from %s", session.Status)
	}
	return module.verifyAndPublish(ctx, session)
}

// persistExpiration uses a detached, bounded context so a caller disconnect
// cannot leave an expired Session in an active state. A concurrent completion
// wins; in that case the caller still receives the appropriate current result.
func (module *Module) persistExpiration(ctx context.Context, client intake.AuthenticatedClient, session Session) error {
	eventID, err := module.ids.New("evt")
	if err != nil {
		return fmt.Errorf("generate Artifact Ingress expiration event identity: %w", err)
	}
	request := MarkExpiredRequest{
		TransitionRequest: TransitionRequest{Session: session, EventID: eventID, Now: module.clock.Now().UTC()},
	}
	persist, cancel := module.persistenceContext(ctx)
	_, expireErr := module.repository.MarkExpired(persist, request)
	cancel()
	if expireErr == nil {
		return ErrExpired
	}
	if errors.Is(expireErr, ErrStateConflict) {
		current, loadErr := module.repository.GetSession(ctx, client, session.ID)
		if loadErr == nil {
			if current.Status == StatusExpired {
				return ErrExpired
			}
			if current.Status == StatusCompleted {
				return ErrExpired
			}
		}
	}
	return expireErr
}

func (module *Module) verifyReceivedReplay(ctx context.Context, session Session, body io.Reader) (Session, error) {
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	reader := decodedUploadReader(session.Encoding, body)
	limited := &io.LimitedReader{R: reader, N: session.MaxBytes + 1}
	digest := sha256.New()
	sizeBytes, err := io.Copy(digest, limited)
	if err != nil {
		if ctx.Err() != nil {
			return Session{}, ctx.Err()
		}
		var corrupt base64.CorruptInputError
		if session.Encoding == EncodingBase64 && (errors.As(err, &corrupt) || errors.Is(err, io.ErrUnexpectedEOF)) {
			return Session{}, &Fault{Kind: FaultBadRequest, Code: "invalid_base64", Message: "Input Artifact body is not valid Base64", Param: "body", Cause: err}
		}
		return Session{}, &Fault{Kind: FaultBadRequest, Code: "invalid_upload_body", Message: "Input Artifact body could not be read", Param: "body", Cause: err}
	}
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	if sizeBytes > session.MaxBytes {
		return Session{}, &Fault{
			Kind: FaultTooLarge, Code: "input_too_large", Message: "Input Artifact exceeds the Session byte limit", Param: "body", Cause: artifact.ErrObjectTooLarge,
		}
	}
	var checksum [sha256.Size]byte
	copy(checksum[:], digest.Sum(nil))
	if sizeBytes != session.SizeBytes || checksum != session.ChecksumSHA256 {
		return Session{}, &Fault{
			Kind: FaultConflict, Code: "ingress_content_conflict", Message: "Ingress Session already received different bytes",
		}
	}
	return session, nil
}

func (module *Module) receive(
	ctx context.Context,
	client intake.AuthenticatedClient,
	session Session,
	body io.Reader,
) (Session, error) {
	reader := decodedUploadReader(session.Encoding, body)
	storageContext, storageCancel := module.persistenceContext(ctx)
	stored, err := module.store.Put(storageContext, artifact.PutRequest{
		Key: session.StagingObjectKey, Body: reader, MaxBytes: session.MaxBytes,
	})
	storageCancel()
	if err != nil {
		if ctx.Err() != nil {
			return Session{}, ctx.Err()
		}
		if errors.Is(err, artifact.ErrObjectTooLarge) {
			return Session{}, module.fail(ctx, session, "input_too_large", &Fault{
				Kind: FaultTooLarge, Code: "input_too_large", Message: "Input Artifact exceeds the Session byte limit", Param: "body", Cause: err,
			})
		}
		var corrupt base64.CorruptInputError
		if session.Encoding == EncodingBase64 && (errors.As(err, &corrupt) || errors.Is(err, io.ErrUnexpectedEOF)) {
			return Session{}, module.fail(ctx, session, "invalid_base64", &Fault{
				Kind: FaultBadRequest, Code: "invalid_base64", Message: "Input Artifact body is not valid Base64", Param: "body", Cause: err,
			})
		}
		if errors.Is(err, artifact.ErrObjectConflict) {
			return Session{}, &Fault{Kind: FaultConflict, Code: "ingress_content_conflict", Message: "Ingress Session already received different bytes", Cause: err}
		}
		return Session{}, &Fault{Kind: FaultUnavailable, Code: "artifact_store_unavailable", Message: "Input Artifact storage is temporarily unavailable", Cause: err}
	}
	// A caller cancellation is a transport outcome, not evidence that the
	// bytes are permanently invalid. Keep the Session retryable in RECEIVING.
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	if err := stored.Validate(); err != nil {
		return Session{}, module.fail(ctx, session, "empty_input", &Fault{
			Kind: FaultUnprocessable, Code: "invalid_image", Message: "Input Artifact is empty or invalid", Param: "body", Cause: err,
		})
	}
	eventID, err := module.ids.New("evt")
	if err != nil {
		return Session{}, err
	}
	request := MarkVerifyingRequest{
		TransitionRequest: TransitionRequest{Session: session, EventID: eventID, Now: module.clock.Now().UTC()},
		Stored:            stored,
	}
	persist, cancel := module.persistenceContext(ctx)
	verifying, err := module.repository.MarkVerifying(persist, request)
	cancel()
	if errors.Is(err, ErrStateConflict) {
		current, loadErr := module.repository.GetSession(ctx, client, session.ID)
		if loadErr == nil && (current.Status == StatusVerifying || current.Status == StatusCompleted) &&
			current.SizeBytes == stored.SizeBytes && current.ChecksumSHA256 == stored.ChecksumSHA256 {
			return current, nil
		}
	}
	return verifying, err
}

func decodedUploadReader(encoding Encoding, body io.Reader) io.Reader {
	if encoding == EncodingBase64 {
		return base64.NewDecoder(base64.StdEncoding.Strict(), body)
	}
	return body
}

func (module *Module) verifyAndPublish(ctx context.Context, session Session) (Session, error) {
	stored := artifact.StoredObject{Key: session.StagingObjectKey, SizeBytes: session.SizeBytes, ChecksumSHA256: session.ChecksumSHA256}
	reader, err := module.store.Open(ctx, session.StagingObjectKey)
	stagingAvailable := err == nil
	if err != nil {
		if ctx.Err() != nil {
			return Session{}, ctx.Err()
		}
		storageContext, storageCancel := module.persistenceContext(ctx)
		published, publishErr := module.store.Publish(storageContext, stored, session.ObjectKey)
		storageCancel()
		if publishErr != nil {
			if ctx.Err() != nil {
				return Session{}, ctx.Err()
			}
			return Session{}, &Fault{Kind: FaultUnavailable, Code: "artifact_store_unavailable", Message: "Input Artifact staging evidence is temporarily unavailable", Cause: errors.Join(err, publishErr)}
		}
		reader, err = module.store.Open(ctx, published.Key)
		if err != nil {
			return Session{}, &Fault{Kind: FaultUnavailable, Code: "artifact_store_unavailable", Message: "Published Input Artifact is temporarily unavailable", Cause: err}
		}
	}
	var metadata artifact.VerifiedMetadata
	var validationErr error
	if strings.HasPrefix(session.DeclaredMediaType, "image/") {
		metadata, validationErr = module.validator.Validate(ctx, session.MediaKind, session.DeclaredMediaType, reader, session.SizeBytes)
	} else {
		metadata, validationErr = validateMultimodalStream(ctx, session.DeclaredMediaType, reader, session.SizeBytes)
	}
	closeErr := reader.Close()
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	if validationErr != nil || closeErr != nil {
		cause := errors.Join(validationErr, closeErr)
		return Session{}, module.fail(ctx, session, "invalid_image", &Fault{
			Kind: FaultUnprocessable, Code: "invalid_image", Message: validationFaultMessage(validationErr), Param: "body", Cause: cause,
		})
	}
	if stagingAvailable {
		storageContext, storageCancel := module.persistenceContext(ctx)
		_, publishErr := module.store.Publish(storageContext, stored, session.ObjectKey)
		storageCancel()
		if publishErr != nil {
			if errors.Is(publishErr, artifact.ErrObjectConflict) {
				return Session{}, module.fail(ctx, session, "artifact_publish_conflict", &Fault{
					Kind: FaultConflict, Code: "artifact_publish_conflict", Message: "Input Artifact destination contains different bytes", Cause: publishErr,
				})
			}
			return Session{}, &Fault{Kind: FaultUnavailable, Code: "artifact_store_unavailable", Message: "Input Artifact publish is temporarily unavailable", Cause: publishErr}
		}
	}
	eventID, err := module.ids.New("evt")
	if err != nil {
		return Session{}, err
	}
	request := MarkAvailableRequest{
		TransitionRequest: TransitionRequest{Session: session, EventID: eventID, Now: module.clock.Now().UTC()},
		Metadata:          metadata,
	}
	persist, cancel := module.persistenceContext(ctx)
	completed, err := module.repository.MarkAvailable(persist, request)
	cancel()
	if err != nil {
		return Session{}, err
	}
	_ = module.store.Delete(context.WithoutCancel(ctx), session.StagingObjectKey)
	return completed, nil
}

func (module *Module) fail(ctx context.Context, session Session, code string, cause error) error {
	eventID, err := module.ids.New("evt")
	if err != nil {
		return errors.Join(cause, err)
	}
	request := MarkFailedRequest{
		TransitionRequest: TransitionRequest{Session: session, EventID: eventID, Now: module.clock.Now().UTC()}, Code: code,
	}
	persist, cancel := module.persistenceContext(ctx)
	_, persistErr := module.repository.MarkFailed(persist, request)
	cancel()
	_ = module.store.Delete(context.WithoutCancel(ctx), session.StagingObjectKey)
	return errors.Join(cause, persistErr)
}

func (module *Module) persistenceContext(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(parent), module.config.PersistenceTimeout)
}

func (module *Module) newIdentities() (struct{ session, artifact, event string }, error) {
	identities := struct{ session, artifact, event string }{}
	var err error
	if identities.session, err = module.ids.New("ing"); err != nil {
		return identities, fmt.Errorf("generate Ingress Session identity: %w", err)
	}
	if identities.artifact, err = module.ids.New("art"); err != nil {
		return identities, fmt.Errorf("generate Input Artifact identity: %w", err)
	}
	if identities.event, err = module.ids.New("evt"); err != nil {
		return identities, fmt.Errorf("generate Artifact Ingress event identity: %w", err)
	}
	return identities, nil
}

func fingerprint(command CreateCommand) ([sha256.Size]byte, error) {
	payload, err := json.Marshal(struct {
		Encoding  Encoding   `json:"encoding"`
		MediaKind media.Kind `json:"media_kind"`
		MediaType string     `json:"media_type"`
	}{command.Encoding, command.MediaKind, command.MediaType})
	if err != nil {
		return [sha256.Size]byte{}, fmt.Errorf("encode Artifact Ingress fingerprint: %w", err)
	}
	return sha256.Sum256(payload), nil
}

func validateScope(scope string) error {
	if len(scope) < 1 || len(scope) > 128 || !idempotencyScopePattern.MatchString(scope) {
		return fmt.Errorf("idempotency scope is invalid")
	}
	return nil
}

func validateKey(key string) error {
	if len(key) < 8 || len(key) > 128 || !idempotencyKeyPattern.MatchString(key) {
		return fmt.Errorf("Idempotency-Key must contain 8 to 128 supported characters")
	}
	return nil
}

func validateMultimodalStream(ctx context.Context, declaredMediaType string, reader io.Reader, sizeBytes int64) (artifact.VerifiedMetadata, error) {
	if err := ctx.Err(); err != nil {
		return artifact.VerifiedMetadata{}, err
	}
	if reader == nil || sizeBytes < 1 {
		return artifact.VerifiedMetadata{}, fmt.Errorf("multimodal input bytes and positive size are required")
	}
	prefix := make([]byte, min(sizeBytes, 512))
	n, readErr := io.ReadFull(reader, prefix)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		return artifact.VerifiedMetadata{}, readErr
	}
	detected, err := inputsource.DetectMultimodalInputMediaType(prefix[:n], declaredMediaType)
	if err != nil {
		return artifact.VerifiedMetadata{}, err
	}
	drained, drainErr := io.Copy(io.Discard, io.LimitReader(reader, max(0, sizeBytes-int64(n))+1))
	if drainErr != nil {
		return artifact.VerifiedMetadata{}, drainErr
	}
	if int64(n)+drained != sizeBytes {
		return artifact.VerifiedMetadata{}, fmt.Errorf("multimodal input byte count changed during verification")
	}
	return artifact.VerifiedMetadata{MediaType: detected}, nil
}

func validationFaultMessage(validationErr error) string {
	if validationErr == nil {
		return "输入图片校验未通过，请检查图片数据是否有效且完整"
	}
	text := validationErr.Error()
	switch {
	case strings.Contains(text, "exceed policy"):
		return "输入图片尺寸或总像素超出限制（单边最大 16384px，总像素不超过 1 亿）"
	case strings.Contains(text, "does not match detected"):
		return "输入图片声明的 MIME 类型与图片实际格式不一致"
	case strings.Contains(text, "is not supported"):
		return "输入图片格式不受支持，请上传 PNG、JPEG、WebP 或 GIF 图片"
	case strings.Contains(text, "decode image metadata"):
		return "输入图片数据已损坏或截断，无法解析有效图片"
	default:
		return "输入图片校验未通过，请检查图片格式是否有效且完整"
	}
}

var _ Manager = (*Module)(nil)
