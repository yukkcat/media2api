package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

// The authorized Job's successful completion supplies the output IDs and their
// order (including earlier units in a multi-image job). Metadata reads never
// load bearer URLs, and unrelated or superseded attempts cannot contribute one.
func mergePublicImageLinks(ctx context.Context, tx pgx.Tx, row postgresdb.GetClientJobRow, managed []jobcontrol.Artifact, withURLs bool) ([]jobcontrol.Artifact, error) {
	if !bytes.Contains(row.AttemptCompletion, []byte(`"external"`)) {
		return managed, nil
	}
	var doc struct {
		Result struct {
			Artifacts []media.ArtifactResult `json:"artifacts"`
		} `json:"result"`
	}
	if err := json.Unmarshal(row.AttemptCompletion, &doc); err != nil {
		return nil, err
	}
	var ids []string
	for _, a := range doc.Result.Artifacts {
		if a.External {
			ids = append(ids, a.ArtifactID)
		}
	}
	if len(ids) == 0 {
		return managed, nil
	}
	var request struct {
		SynchronousOutput bool `json:"synchronous_output"`
	}
	if len(row.CanonicalRequest) > 0 {
		if err := json.Unmarshal(row.CanonicalRequest, &request); err != nil {
			return nil, err
		}
	}
	lookup := make(map[string]jobcontrol.Artifact, len(doc.Result.Artifacts))
	for _, a := range managed {
		lookup[a.ID] = a
	}
	urls := map[string]string{}
	rows, err := tx.Query(ctx, `SELECT id, CASE WHEN $4 THEN url ELSE '' END FROM public_image_links WHERE tenant_id=$1 AND job_id=$2 AND id=ANY($3::text[])`, row.TenantID, row.ID, ids, withURLs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, u string
		if err := rows.Scan(&id, &u); err != nil {
			return nil, err
		}
		urls[id] = u
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	tenantID, err := publicID(row.TenantID, idPrefixTenant)
	if err != nil {
		return nil, err
	}
	jobID, err := publicID(row.ID, idPrefixJob)
	if err != nil {
		return nil, err
	}
	result := make([]jobcontrol.Artifact, 0, len(doc.Result.Artifacts))
	for _, a := range doc.Result.Artifacts {
		id, err := publicID(a.ArtifactID, idPrefixArtifact)
		if err != nil {
			return nil, err
		}
		if !a.External {
			v, ok := lookup[id]
			if !ok {
				return nil, fmt.Errorf("managed output missing from completion")
			}
			result = append(result, v)
			continue
		}
		u, stored := urls[a.ArtifactID]
		if !stored && !request.SynchronousOutput {
			// Removed legacy links stay removed. Only the current synchronous
			// delivery path has source-free placeholders to fill from memory.
			continue
		}
		result = append(result, jobcontrol.Artifact{External: true, ID: id, TenantID: tenantID, JobID: jobID, Kind: "OUTPUT", ContentStatus: "EXTERNAL", MediaType: a.MediaType, URL: u, CreatedAt: row.CompletedAt.Time.UTC()})
	}
	return result, nil
}
