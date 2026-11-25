package clienthttp

import (
	"crypto/rand"
)

// NewSubmissionID creates an internal identity for one inbound submission.
// It is never read from a client header and never controls Job reuse.
func NewSubmissionID(prefix string) string {
	return prefix + rand.Text()
}
