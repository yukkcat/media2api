package jobcontrol

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io"
	"net"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactfetch"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/testkit"
)

type externalProjectionRepo struct {
	recordingRepository
	link string
}

func (r *externalProjectionRepo) ListProjectedArtifacts(ctx context.Context, client intake.AuthenticatedClient, protocol intake.ClientProtocolIdentity, jobID string, p Projection) ([]Artifact, Projection, error) {
	items, err := r.ListArtifacts(ctx, client, protocol, jobID)
	for i := range items {
		if items[i].External && p != ProjectionMetadata {
			items[i].URL = r.link
		}
	}
	return items, p, err
}

type projectionImageFetcher func(context.Context, string) (artifactfetch.Result, error)

func (f projectionImageFetcher) Open(ctx context.Context, link string) (artifactfetch.Result, error) {
	return f(ctx, link)
}

func TestExternalImageReadsOnlyForBase64AndHonorsBudget(t *testing.T) {
	var pngBytes bytes.Buffer
	if err := png.Encode(&pngBytes, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	size := int64(pngBytes.Len())
	managed := validArtifact([]byte("existing"))
	link := Artifact{External: true, Kind: "OUTPUT", ContentStatus: "EXTERNAL"}
	repo := &externalProjectionRepo{recordingRepository{artifacts: []Artifact{link, managed, link}}, "https://cdn.example.test/x?signature=opaque"}
	objects := &recordingObjects{values: map[string][]byte{managed.ObjectKey: []byte("existing")}}
	validator, err := artifact.NewImageValidator(artifact.ImageValidatorConfig{MaxPixels: 1000, MaxDimension: 100})
	if err != nil {
		t.Fatal(err)
	}
	body := pngBytes.Bytes()
	fetches := 0
	fetch := projectionImageFetcher(func(ctx context.Context, u string) (artifactfetch.Result, error) {
		if u != repo.link {
			t.Fatal("unexpected external image URL")
		}
		assertProjectionContextDeadline(t, ctx, artifactReadTimeout)
		fetches++
		return artifactfetch.Result{MediaType: "image/png", ContentLength: -1, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})
	total := size*2 + managed.SizeBytes
	m, err := NewModule(repo, objects, &testkit.SequenceIDs{}, fixedClock{}, Config{ExternalImages: fetch, ImageValidator: validator, MaxBase64ArtifactBytes: size + 50, MaxBase64TotalBytes: total, MaxBase64InFlightBytes: total})
	if err != nil {
		t.Fatal(err)
	}
	list := func(p Projection) (ArtifactProjectionResult, error) {
		return m.ListArtifacts(t.Context(), testClient(), testClientProtocol(), testJobID, p)
	}
	repo.artifacts = []Artifact{link}
	meta, err := list(ProjectionMetadata)
	if err != nil || len(meta.Artifacts) != 1 || meta.Artifacts[0].URL != "" || len(meta.Artifacts[0].Bytes) != 0 {
		t.Fatalf("unexpected metadata projection: %+v, %v", meta, err)
	}
	urls, err := list(ProjectionURL)
	if err != nil || len(urls.Artifacts) != 1 || urls.Artifacts[0].URL != repo.link || fetches != 0 || objects.opens != 0 {
		t.Fatalf("URL projection did not return the original link directly: %v, %d remote and %d object reads", err, fetches, objects.opens)
	}
	repo.artifacts = []Artifact{link, managed, link}
	result, err := list(ProjectionBase64)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Artifacts) != 3 || !bytes.Equal(result.Artifacts[2].Bytes, body) || !bytes.Equal(result.Artifacts[0].Bytes, body) || result.Artifacts[2].SizeBytes != size || result.Artifacts[2].Width != 2 || result.Artifacts[2].Height != 3 || result.Artifacts[2].URL != "" || fetches != 2 || objects.opens != 1 {
		t.Fatal("mixed Base64 projection did not preserve order, verified data, and read counts")
	}
	if _, err := list(ProjectionBase64); !errors.Is(err, ErrProjectionUnavailable) || fetches != 2 {
		t.Fatal("unreleased projection did not limit in-flight bytes")
	}
	result.Release()
	body = append(append([]byte(nil), body...), 0)
	if _, err := list(ProjectionBase64); !errors.Is(err, ErrProjectionTooLarge) {
		t.Fatalf("total limit for unknown lengths: %v", err)
	}
	body = []byte("not an image")
	if _, err := list(ProjectionBase64); !errors.Is(err, ErrProjectionUnavailable) {
		t.Fatalf("unverified image: %v", err)
	}
	body = pngBytes.Bytes()
	result, err = list(ProjectionBase64)
	if err != nil {
		t.Fatalf("failed read leaked capacity: %v", err)
	}
	result.Release()
}

type linkResolver struct{}

func (linkResolver) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) {
	return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
}

func TestBase64ExternalImageRevalidatesDNS(t *testing.T) {
	repo := &externalProjectionRepo{recordingRepository{artifacts: []Artifact{{External: true, ContentStatus: "EXTERNAL"}}}, "https://upstream.example.test/image?signature=secret"}
	fetcher, err := artifactfetch.New(artifactfetch.FetchPolicy{Resolver: linkResolver{}, DialContext: func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("contacted a private address")
		return nil, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	m := newTestModule(t, repo, &recordingObjects{})
	m.config.ExternalImages = fetcher
	m.config.ImageValidator, _ = artifact.NewImageValidator(artifact.ImageValidatorConfig{MaxPixels: 10, MaxDimension: 10})
	if _, err := m.ListArtifacts(t.Context(), testClient(), testClientProtocol(), testJobID, ProjectionBase64); !errors.Is(err, ErrProjectionUnavailable) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("unsafe target rejection = %v", err)
	}
}
