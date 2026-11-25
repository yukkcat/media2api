package postgres

import (
	"context"
	"crypto/sha256"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/media"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/testkit"
)

type inputURLSigner struct {
	now   time.Time
	key   string
	ttl   time.Duration
	calls int
}

func (s *inputURLSigner) PresignGet(_ context.Context, key string, ttl time.Duration) (artifact.SignedURL, error) {
	s.key, s.ttl = key, ttl
	s.calls++
	return artifact.SignedURL{URL: "https://stored.example/" + key, ExpiresAt: s.now.Add(ttl)}, nil
}

func TestInputArtifactURLRequiresBindingIntegrityAndRetention(t *testing.T) {
	content := []byte("image-content")
	sum := sha256.Sum256(content)
	mt := "image/png"
	size := int64(len(content))
	now := time.Now().UTC()
	snapshot := resolverSnapshot("OPENAI")
	base := postgresdb.ResolveProviderInputArtifactRow{ID: "01ARZ3NDEKTSV4RRFFQ69G5FB0", TenantID: snapshot.TenantID, Kind: "INPUT", ContentStatus: "AVAILABLE", RetentionStatus: "RETAINED", Store: "local", ObjectKey: "inputs/art/content", MediaType: &mt, SizeBytes: &size, ChecksumSha256: sum[:], ExpiresAt: pgtype.Timestamptz{Time: now.Add(5 * time.Minute), Valid: true}}
	for _, name := range []string{"valid", "unbound", "tenant", "checksum", "expired", "no signer"} {
		t.Run(name, func(t *testing.T) {
			query := &providerInputQueryStub{row: base}
			store := &resolverObjectStore{objects: map[string][]byte{base.ObjectKey: content}}
			signer := &inputURLSigner{now: now}
			config := InputArtifactResolverConfig{Store: store, URLSigner: signer, Clock: testkit.NewManualClock(now)}
			switch name {
			case "unbound":
				query.err = pgx.ErrNoRows
			case "tenant":
				query.row.TenantID = "other"
			case "checksum":
				store.objects[base.ObjectKey] = []byte("wrong-content")
			case "expired":
				query.row.ExpiresAt.Time = now
			case "no signer":
				config.URLSigner = nil
			}
			r, err := newInputArtifactResolver(query, config)
			if err != nil {
				t.Fatal(err)
			}
			url, err := r.URL(t.Context(), snapshot, media.ArtifactReference{ArtifactID: "art_" + base.ID})
			if name != "valid" {
				if err == nil || url != "" || signer.calls != 0 {
					t.Fatal("invalid input was signed")
				}
				return
			}
			if err != nil || url != "https://stored.example/"+base.ObjectKey || signer.key != base.ObjectKey || signer.ttl != 5*time.Minute {
				t.Fatal("bound input or retention limit lost")
			}
			if query.called.TenantID != snapshot.TenantID || query.called.JobID != snapshot.JobID {
				t.Fatal("missing authorization scope")
			}
		})
	}
}
