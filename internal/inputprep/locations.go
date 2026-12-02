package inputprep

import "fmt"

// DestinationKey addresses a verified input. It is deliberately in a separate
// namespace from temporary downloads, which may be deleted after publication.
func DestinationKey(tenantID, artifactID string) string {
	return fmt.Sprintf("tenants/%s/input-artifacts/%s", tenantID, artifactID)
}

func StagingKey(tenantID, jobID, artifactID string) string {
	return fmt.Sprintf("tenants/%s/input-preparation-staging/%s/%s", tenantID, jobID, artifactID)
}
